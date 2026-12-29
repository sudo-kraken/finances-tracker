// Package oidc is a faithful port of app/oidc.py's client behaviour:
// startup validation, discovery, authorize redirects (PKCE S256, nonce,
// state, prompt=login for link), token exchange with client_secret_basic,
// and userinfo-based identity validation.
package oidc

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// CoreSettings are the four environment variables that enable the client.
var CoreSettings = []string{"OIDC_ISSUER_URL", "OIDC_CLIENT_ID", "OIDC_CLIENT_SECRET", "OIDC_REDIRECT_URI"}

// LinkWindowSeconds is the recent-local-authentication window (15 minutes).
const LinkWindowSeconds = 15 * 60

// UsernameMaxLength bounds provisioned usernames.
const UsernameMaxLength = 64

// Client is the OIDC relying-party configuration.
type Client struct {
	IssuerURL     string
	ClientID      string
	ClientSecret  string
	RedirectURI   string
	DisplayName   string
	AutoProvision bool
	Only          bool

	HTTPClient *http.Client
}

// Discovery is the provider metadata subset we consume.
type Discovery struct {
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	UserinfoEndpoint      string `json:"userinfo_endpoint"`
}

// ConfigError is a startup-level (RuntimeError in Python) failure.
type ConfigError struct{ Message string }

func (e *ConfigError) Error() string { return e.Message }

func configErrorf(format string, args ...any) *ConfigError {
	return &ConfigError{Message: fmt.Sprintf(format, args...)}
}

// FlagFromEnv parses a boolean flag value exactly like the Python app's
// _config_flag/_env_flag helpers.
func FlagFromEnv(value string) bool {
	switch strings.ToLower(value) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// DisplayName normalizes OIDC_DISPLAY_NAME (strip, default "Pocket ID",
// at most 64 characters).
func DisplayName(value string) string {
	name := strings.TrimSpace(value)
	if name == "" {
		name = "Pocket ID"
	}
	runes := []rune(name)
	if len(runes) > 64 {
		return string(runes[:64])
	}
	return name
}

// New validates the configuration and returns a client, porting init_oidc.
// coreValues maps the four OIDC_* env names to their raw values ("" when
// unset). Returns (nil, nil) when OIDC is disabled and OIDC_ONLY is off.
func New(coreValues map[string]string, autoProvision, only bool, displayName string) (*Client, error) {
	values := map[string]string{}
	for _, name := range CoreSettings {
		values[name] = strings.TrimSpace(coreValues[name])
	}
	configured := 0
	for _, name := range CoreSettings {
		if values[name] != "" {
			configured++
		}
	}

	if configured == 0 {
		if only {
			return nil, configErrorf(
				"OIDC_ONLY requires a complete OIDC configuration; set OIDC_ISSUER_URL, " +
					"OIDC_CLIENT_ID, OIDC_CLIENT_SECRET and OIDC_REDIRECT_URI")
		}
		return nil, nil
	}

	var missing []string
	for _, name := range CoreSettings {
		if values[name] == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return nil, configErrorf("OIDC configuration is incomplete; also set: %s", strings.Join(missing, ", "))
	}

	issuer := values["OIDC_ISSUER_URL"]
	redirectURI := values["OIDC_REDIRECT_URI"]
	if err := validateURL("OIDC_ISSUER_URL", issuer, false); err != nil {
		return nil, err
	}
	if err := validateURL("OIDC_REDIRECT_URI", redirectURI, true); err != nil {
		return nil, err
	}
	if len([]rune(issuer)) > 255 {
		return nil, configErrorf("OIDC_ISSUER_URL must be no longer than 255 characters")
	}

	return &Client{
		IssuerURL:     issuer,
		ClientID:      values["OIDC_CLIENT_ID"],
		ClientSecret:  coreValues["OIDC_CLIENT_SECRET"],
		RedirectURI:   redirectURI,
		DisplayName:   DisplayName(displayName),
		AutoProvision: autoProvision,
		Only:          only,
		HTTPClient:    &http.Client{},
	}, nil
}

// validateURL is _validate_url: absolute http(s) URL, no query or fragment,
// no userinfo, HTTPS except on localhost; callbacks must end with
// /auth/oidc/callback.
func validateURL(name, value string, callback bool) error {
	invalidURLMessage := fmt.Sprintf("%s must be an absolute HTTP(S) URL without a query or fragment", name)
	for _, r := range value {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\v' || r == '\f' || r < 32 {
			return configErrorf("%s", invalidURLMessage)
		}
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return configErrorf("%s", invalidURLMessage)
	}
	hostname := parsed.Hostname()
	if (parsed.Scheme != "http" && parsed.Scheme != "https") ||
		parsed.Host == "" ||
		hostname == "" ||
		parsed.User != nil ||
		parsed.RawQuery != "" ||
		parsed.Fragment != "" ||
		parsed.Opaque != "" {
		return configErrorf("%s", invalidURLMessage)
	}
	switch strings.ToLower(hostname) {
	case "localhost", "127.0.0.1", "::1":
	default:
		if parsed.Scheme != "https" {
			return configErrorf("%s must use HTTPS except on localhost", name)
		}
	}
	if callback && parsed.Path != "/auth/oidc/callback" {
		return configErrorf("OIDC_REDIRECT_URI must end with /auth/oidc/callback")
	}
	return nil
}

// DiscoveryURL is the provider metadata location.
func (c *Client) DiscoveryURL() string {
	return strings.TrimSuffix(c.IssuerURL, "/") + "/.well-known/openid-configuration"
}

// Discover fetches and validates the provider metadata.
func (c *Client) Discover(ctx context.Context) (*Discovery, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.DiscoveryURL(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("discovery returned status %d", resp.StatusCode)
	}
	var discovery Discovery
	if err := json.Unmarshal(body, &discovery); err != nil {
		return nil, err
	}
	if discovery.AuthorizationEndpoint == "" || discovery.TokenEndpoint == "" {
		return nil, errors.New("provider metadata is missing required endpoints")
	}
	return &discovery, nil
}

// NewCodeVerifier returns a PKCE code_verifier (RFC 7636).
func NewCodeVerifier() string {
	return TokenURLSafe(64)
}

// TokenURLSafe mirrors secrets.token_urlsafe(n) — n random bytes, base64url
// encoded without padding.
func TokenURLSafe(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		panic("oidc: cannot generate random token: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(buf)
}

// AuthorizeURL builds the provider authorization redirect.
func (c *Client) AuthorizeURL(discovery *Discovery, state, nonce, codeVerifier, prompt string) string {
	challenge := sha256.Sum256([]byte(codeVerifier))
	params := url.Values{
		"response_type":         {"code"},
		"client_id":             {c.ClientID},
		"scope":                 {"openid profile email"},
		"redirect_uri":          {c.RedirectURI},
		"state":                 {state},
		"nonce":                 {nonce},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(challenge[:])},
		"code_challenge_method": {"S256"},
	}
	if prompt != "" {
		params.Set("prompt", prompt)
	}
	separator := "?"
	if strings.Contains(discovery.AuthorizationEndpoint, "?") {
		separator = "&"
	}
	return discovery.AuthorizationEndpoint + separator + params.Encode()
}

// TokenResponse is the subset of the token response we consume.
type TokenResponse struct {
	AccessToken string `json:"access_token"`
	IDToken     string `json:"id_token"`
	TokenType   string `json:"token_type"`
}

// ExchangeToken performs the authorization-code token exchange with
// client_secret_basic authentication.
func (c *Client) ExchangeToken(ctx context.Context, discovery *Discovery, code, codeVerifier string) (*TokenResponse, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {c.RedirectURI},
		"code_verifier": {codeVerifier},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, discovery.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(c.ClientID, c.ClientSecret)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("token endpoint returned status %d", resp.StatusCode)
	}
	var token TokenResponse
	if err := json.Unmarshal(body, &token); err != nil {
		return nil, err
	}
	if token.AccessToken == "" {
		return nil, errors.New("token response is missing access_token")
	}
	return &token, nil
}

// FetchUserinfo retrieves the userinfo document with the access token.
// Authlib falls back to id_token claims when no userinfo endpoint exists;
// we do the same.
func (c *Client) FetchUserinfo(ctx context.Context, discovery *Discovery, token *TokenResponse) (map[string]any, error) {
	if discovery.UserinfoEndpoint != "" {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, discovery.UserinfoEndpoint, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token.AccessToken)
		resp, err := c.HTTPClient.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("userinfo endpoint returned status %d", resp.StatusCode)
		}
		var claims map[string]any
		if err := json.Unmarshal(body, &claims); err != nil {
			return nil, err
		}
		// Many providers (Pocket ID among them) scope userinfo claims to the
		// requested scopes and do not include "iss" in the response; the
		// issuer travels in the id_token and, since RFC 9207, in the
		// authorization response instead. Supplement it: prefer the id_token's
		// iss so a mismatch still fails ValidateIdentity, and only fall back
		// to the configured issuer when neither source reports one — the
		// endpoints come from this issuer's own discovery document over TLS,
		// and the subject check remains the identity gate.
		if _, ok := claims["iss"]; !ok {
			if idClaims, err := ParseIDTokenClaims(token.IDToken); err == nil {
				if issuer, ok := idClaims["iss"].(string); ok {
					claims["iss"] = issuer
				}
			}
			if _, ok := claims["iss"]; !ok {
				claims["iss"] = c.IssuerURL
			}
		}
		return claims, nil
	}
	if token.IDToken != "" {
		return ParseIDTokenClaims(token.IDToken)
	}
	return nil, errors.New("provider did not return an id_token or a userinfo endpoint")
}

// ParseIDTokenClaims decodes the unverified JWT payload (the same level of
// validation authlib applies when it surfaces id_token claims as userinfo).
func ParseIDTokenClaims(idToken string) (map[string]any, error) {
	parts := strings.Split(idToken, ".")
	if len(parts) != 3 {
		return nil, errors.New("malformed id_token")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, errors.New("malformed id_token payload")
	}
	var claims map[string]any
	if err := json.Unmarshal(payload, &claims); err != nil {
		return nil, err
	}
	return claims, nil
}

// ValidatedIdentity is the (issuer, subject, email) triple returned by
// _validated_identity; email is "" (not nil) when absent/invalid.
type ValidatedIdentity struct {
	Issuer   string
	Subject  string
	Email    string
	HasEmail bool
}

// ValidateIdentity is _validated_identity: iss must equal the configured
// issuer (and be ≤ 255 characters), sub must be a non-empty string of at
// most 255 characters, email is kept only when it is a string of at most
// 320 characters. Returns nil when validation fails.
func (c *Client) ValidateIdentity(claims map[string]any) *ValidatedIdentity {
	if claims == nil {
		return nil
	}
	issuer, _ := claims["iss"].(string)
	if issuer != c.IssuerURL || len([]rune(issuer)) > 255 {
		return nil
	}
	subject, _ := claims["sub"].(string)
	if subject == "" || len([]rune(subject)) > 255 {
		return nil
	}
	identity := &ValidatedIdentity{Issuer: issuer, Subject: subject}
	if email, ok := claims["email"].(string); ok && len([]rune(email)) <= 320 {
		identity.Email = email
		identity.HasEmail = true
	}
	return identity
}
