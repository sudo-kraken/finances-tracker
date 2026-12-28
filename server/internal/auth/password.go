// Package auth provides Werkzeug-compatible password hashing so existing
// Flask-era hashes keep verifying and new hashes remain readable by a
// rolled-back Python deployment.
package auth

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"hash"
	"strconv"
	"strings"

	"golang.org/x/crypto/scrypt"
)

const (
	// Werkzeug's default scrypt parameters (werkzeug.security DEFAULT_HASH_METHOD).
	ScryptN = 32768
	ScryptR = 8
	ScryptP = 1
	// Werkzeug passes dklen=64 for scrypt.
	ScryptKeyLen = 64

	saltLength = 16
	// SALT_CHARS is werkzeug.security.SALT_CHARS.
	SALT_CHARS = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
)

// GeneratePasswordHash hashes a password in Werkzeug's default format:
// "scrypt:32768:8:1$<salt>$<hex>" with a 16-character alphanumeric salt.
func GeneratePasswordHash(password string) string {
	salt, err := genSalt(saltLength)
	if err != nil {
		// crypto/rand failing is unrecoverable; panic like werkzeug would
		// fail its secrets call.
		panic("auth: cannot generate salt: " + err.Error())
	}
	return GeneratePasswordHashWithSalt(password, salt)
}

// GeneratePasswordHashWithSalt is GeneratePasswordHash with a caller-supplied
// salt (used by tests). Salt must be non-empty.
func GeneratePasswordHashWithSalt(password, salt string) string {
	key := scryptKey([]byte(password), []byte(salt), ScryptN, ScryptR, ScryptP, ScryptKeyLen)
	return fmt.Sprintf("scrypt:%d:%d:%d$%s$%s", ScryptN, ScryptR, ScryptP, salt, hex.EncodeToString(key))
}

func genSalt(length int) (string, error) {
	buf := make([]byte, length)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	out := make([]byte, length)
	for i, b := range buf {
		out[i] = SALT_CHARS[int(b)%len(SALT_CHARS)]
	}
	return string(out), nil
}

func scryptKey(password, salt []byte, n, r, p, keyLen int) []byte {
	key, err := scrypt.Key(password, salt, n, r, p, keyLen)
	if err != nil {
		panic("auth: scrypt failed: " + err.Error())
	}
	return key
}

// CheckPasswordHash verifies a Werkzeug-format hash. Supported methods:
//
//	scrypt:N:r:p$<salt>$<hex>          (dklen 64)
//	pbkdf2:<digest>[:<iterations>]$<salt>$<hex>  (dklen = digest size)
//	plain$<password>
//
// Malformed hashes simply fail verification (werkzeug raises ValueError,
// which check_password_hash turns into False).
func CheckPasswordHash(hashedPassword, password string) bool {
	outer := strings.SplitN(hashedPassword, "$", 3)
	if len(outer) != 3 {
		return false
	}
	method, salt, expected := outer[0], outer[1], outer[2]
	if method == "plain" {
		return hmac.Equal([]byte(password), []byte(expected))
	}
	if salt == "" || expected == "" {
		return false
	}

	parts := strings.Split(method, ":")
	if len(parts) == 0 {
		return false
	}
	switch parts[0] {
	case "scrypt":
		if len(parts) != 4 {
			return false
		}
		n, err1 := strconv.Atoi(parts[1])
		r, err2 := strconv.Atoi(parts[2])
		p, err3 := strconv.Atoi(parts[3])
		if err1 != nil || err2 != nil || err3 != nil {
			return false
		}
		key := scryptKey([]byte(password), []byte(salt), n, r, p, ScryptKeyLen)
		return constantTimeHexEqual(key, expected)
	case "pbkdf2":
		if len(parts) < 2 || len(parts) > 3 {
			return false
		}
		digest := strings.ToLower(parts[1])
		iterations := 600000 // werkzeug's current default for pbkdf2:sha256
		if len(parts) == 3 {
			parsed, err := strconv.Atoi(parts[2])
			if err != nil {
				return false
			}
			iterations = parsed
		}
		keyLen, ok := pbkdf2DigestSize(digest)
		if !ok {
			return false
		}
		key, err := pbkdf2Key([]byte(password), []byte(salt), iterations, keyLen, digest)
		if err != nil {
			return false
		}
		return constantTimeHexEqual(key, expected)
	default:
		return false
	}
}

// pbkdf2Key computes PBKDF2-HMAC with the named digest (Go 1.24 stdlib).
func pbkdf2Key(password, salt []byte, iterations, keyLen int, digest string) ([]byte, error) {
	switch digest {
	case "sha1", "sha-1":
		return pbkdf2.Key(sha1.New, string(password), salt, iterations, keyLen)
	case "sha224", "sha-224":
		return pbkdf2.Key(sha256.New224, string(password), salt, iterations, keyLen)
	case "sha256", "sha-256":
		return pbkdf2.Key(sha256.New, string(password), salt, iterations, keyLen)
	case "sha384", "sha-384":
		return pbkdf2.Key(sha512.New384, string(password), salt, iterations, keyLen)
	case "sha512", "sha-512":
		return pbkdf2.Key(sha512.New, string(password), salt, iterations, keyLen)
	default:
		return nil, fmt.Errorf("auth: unsupported pbkdf2 digest %q", digest)
	}
}

var _ hash.Hash // keep the hash import when constructors change

// pbkdf2DigestSize maps a werkzeug digest name to its output byte length.
func pbkdf2DigestSize(digest string) (int, bool) {
	switch digest {
	case "sha1", "sha-1":
		return 20, true
	case "sha224", "sha-224":
		return 28, true
	case "sha256", "sha-256":
		return 32, true
	case "sha384", "sha-384":
		return 48, true
	case "sha512", "sha-512":
		return 64, true
	default:
		return 0, false
	}
}

func constantTimeHexEqual(computed []byte, expectedHex string) bool {
	expected := []byte(strings.ToLower(expectedHex))
	actual := []byte(hex.EncodeToString(computed))
	return len(actual) == len(expected) && subtle.ConstantTimeCompare(actual, expected) == 1
}
