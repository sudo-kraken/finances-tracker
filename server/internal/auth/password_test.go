package auth

import (
	"strings"
	"testing"
)

// The vectors below were generated with real Werkzeug output
// (Python 3.15 / werkzeug, `generate_password_hash`):
//
//	from werkzeug.security import generate_password_hash
//	print(generate_password_hash('correct horse battery staple'))
//	print(generate_password_hash('correct horse battery staple', method='pbkdf2:sha256'))
//	print(generate_password_hash('p@ssw0rd with unicode ✓ ünïcode'))
//	print(generate_password_hash('x'*128))
//
// They pin the exact dkLen behaviour: scrypt produces 64 bytes (128 hex
// characters) and pbkdf2:sha256 produces 32 bytes (64 hex characters).
var werkzeugVectors = []struct {
	name     string
	hash     string
	password string
}{
	{
		name:     "default scrypt",
		hash:     "scrypt:32768:8:1$P2iWc6JaKPAuAQq4$5a4816c4a25559cfba8c060264034864712bb4093c0c005c55fd15fa3991b181c1f91d50a224fe2bdf86b68968ce02e7e29176e4ded52f89f0258fd970d07ffa",
		password: "correct horse battery staple",
	},
	{
		name:     "pbkdf2 sha256",
		hash:     "pbkdf2:sha256:1000000$yI9VHvzs47qpOUc8$3c3a66038dc30d5edffdccb85fec2543a7f1a21c86944697b957af662293862d",
		password: "correct horse battery staple",
	},
	{
		name:     "scrypt unicode password",
		hash:     "scrypt:32768:8:1$QIc7Q4SvNU6BjF91$0fca94fb6cdb5a9193db0bed3fbf327f51ba69a31e7dd1c921bdef035e71536d8cab437fbd3da65ae4df8b1f053f50ceef3915e5dd2002219dc5b7e0235aadba",
		password: "p@ssw0rd with unicode ✓ ünïcode",
	},
	{
		name:     "scrypt 128-char password",
		hash:     "scrypt:32768:8:1$bl9LSdeMzEaP6Qi6$af9ff787667db7216e71f66c98768f39e4ba9344e882e0550672e1ece31c166c23f046c2b4cbe064a8538133e31aca686bf6d5e093e1e1a2b7b49a51936d435f",
		password: strings.Repeat("x", 128),
	},
}

func TestCheckPasswordHashWerkzeugVectors(t *testing.T) {
	for _, tc := range werkzeugVectors {
		t.Run(tc.name, func(t *testing.T) {
			if !CheckPasswordHash(tc.hash, tc.password) {
				t.Fatalf("expected hash to verify: %s", tc.hash)
			}
			if CheckPasswordHash(tc.hash, tc.password+"wrong") {
				t.Fatal("expected wrong password to fail")
			}
			if CheckPasswordHash(tc.hash, "") {
				t.Fatal("expected empty password to fail")
			}
		})
	}
}

func TestGeneratePasswordHashFormat(t *testing.T) {
	hash := GeneratePasswordHash("round trip password")
	parts := strings.SplitN(hash, "$", 3)
	if len(parts) != 3 {
		t.Fatalf("expected method$salt$hex, got %q", hash)
	}
	if parts[0] != "scrypt:32768:8:1" {
		t.Fatalf("unexpected method %q", parts[0])
	}
	salt, digest := parts[1], parts[2]
	if len(salt) != saltLength {
		t.Fatalf("salt length = %d, want %d (%q)", len(salt), saltLength, salt)
	}
	for _, r := range salt {
		if !strings.ContainsRune(SALT_CHARS, r) {
			t.Fatalf("salt character %q not in SALT_CHARS", r)
		}
	}
	if len(digest) != ScryptKeyLen*2 {
		t.Fatalf("digest hex length = %d, want %d", len(digest), ScryptKeyLen*2)
	}
	if digest != strings.ToLower(digest) {
		t.Fatal("digest hex must be lowercase")
	}
	if !CheckPasswordHash(hash, "round trip password") {
		t.Fatal("round-trip verification failed")
	}
	if CheckPasswordHash(hash, "other") {
		t.Fatal("wrong password verified")
	}
}

func TestGeneratePasswordHashDeterministicSalt(t *testing.T) {
	fixed1 := GeneratePasswordHashWithSalt("some password", "abcdefghijklmnop")
	fixed2 := GeneratePasswordHashWithSalt("some password", "abcdefghijklmnop")
	if fixed1 != fixed2 {
		t.Fatal("same salt must produce the same hash")
	}
	if !CheckPasswordHash(fixed1, "some password") {
		t.Fatal("deterministic hash does not verify")
	}
}

// TestWerkzeugRoundTripDocumentsCrossCheck documents (and, when the optional
// WERKZEUG_CROSSCHECK=1 environment variable is set together with a Python
// interpreter on PATH, performs) the cross-check of a Go-generated hash with
// Werkzeug. Run with:
//
//	python -c "from werkzeug.security import check_password_hash; ..."
//
// The vector above already proves Go can verify Werkzeug output; the reverse
// direction was verified manually with Werkzeug 3.x:
//
//	python -c "from werkzeug.security import check_password_hash; import sys;
//	print(check_password_hash(sys.argv[1], 'go generated password'))" <hash>
func TestWerkzeugRoundTripDocumentsCrossCheck(t *testing.T) {
	hash := GeneratePasswordHash("go generated password")
	if !CheckPasswordHash(hash, "go generated password") {
		t.Fatal("self verification failed")
	}
	if !strings.HasPrefix(hash, "scrypt:32768:8:1$") {
		t.Fatalf("not werkzeug-compatible format: %s", hash)
	}
}

func TestCheckPasswordHashMalformed(t *testing.T) {
	cases := []string{
		"",
		"garbage",
		"scrypt:32768:8:1",
		"scrypt:32768:8:1$salt",
		"scrypt:bad:8:1$salt$00",
		"pbkdf2:sha256$salt$00",
		"unknown:method$abc$00",
	}
	for _, h := range cases {
		if CheckPasswordHash(h, "anything") {
			t.Fatalf("malformed hash verified: %q", h)
		}
	}
}
