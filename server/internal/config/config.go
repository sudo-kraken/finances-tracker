// Package config parses the environment variables shared with the Flask
// application (see REWRITE_SPEC.md section 4). Unknown environment variables
// are ignored.
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Config carries every application setting. Field names mirror the Python
// app's Config class.
type Config struct {
	SecretKey string

	Port int

	// DatabaseFolder is the default location for the bundled SQLite file.
	DatabaseFolder string
	// DatabaseURI is the SQLAlchemy-style DSN (e.g. sqlite:////path/db.sqlite).
	DatabaseURI string

	AllowRegistration bool

	OIDCIssuerURL     string
	OIDCClientID      string
	OIDCClientSecret  string
	OIDCRedirectURI   string
	OIDCDisplayName   string
	OIDCAutoProvision bool
	OIDCOnly          bool

	SessionCookieSecure bool
}

func envFlag(name string, def bool) bool {
	value, ok := os.LookupEnv(name)
	if !ok {
		return def
	}
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// Load reads the environment. It does not fail on a missing SECRET_KEY;
// callers (the OIDC validator and main) enforce that so the error message
// matches the Python app.
func Load() *Config {
	cfg := &Config{
		SecretKey: os.Getenv("SECRET_KEY"),

		DatabaseFolder: envDefault("DATABASE_FOLDER", "/app/app/db"),
		DatabaseURI:    os.Getenv("SQLALCHEMY_DATABASE_URI"),

		OIDCIssuerURL:     os.Getenv("OIDC_ISSUER_URL"),
		OIDCClientID:      os.Getenv("OIDC_CLIENT_ID"),
		OIDCClientSecret:  os.Getenv("OIDC_CLIENT_SECRET"),
		OIDCRedirectURI:   os.Getenv("OIDC_REDIRECT_URI"),
		OIDCDisplayName:   envDefault("OIDC_DISPLAY_NAME", "Pocket ID"),
		OIDCAutoProvision: envFlag("OIDC_AUTO_PROVISION", false),
		OIDCOnly:          envFlag("OIDC_ONLY", false),

		SessionCookieSecure: envFlag("SESSION_COOKIE_SECURE", false),

		AllowRegistration: envFlag("ALLOW_REGISTRATION", false),
	}

	cfg.Port = 7070
	if raw := os.Getenv("PORT"); raw != "" {
		if parsed, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && parsed > 0 {
			cfg.Port = parsed
		}
	}

	// Only the bundled SQLite database needs a local directory. External
	// database URIs must not create an unused folder (same as the Python app).
	if cfg.DatabaseURI == "" {
		_ = os.MkdirAll(cfg.DatabaseFolder, 0o755)
	}

	return cfg
}

func envDefault(name, def string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return def
}

// SecretKeyValid reports whether a secret key was configured.
func (c *Config) SecretKeyValid() bool {
	return c.SecretKey != ""
}

// ListenAddr returns the 0.0.0.0:PORT bind address.
func (c *Config) ListenAddr() string {
	return fmt.Sprintf("0.0.0.0:%d", c.Port)
}
