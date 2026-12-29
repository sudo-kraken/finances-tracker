package api

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sudo-kraken/finances-tracker/server/internal/config"
	"github.com/sudo-kraken/finances-tracker/server/internal/db"
	"github.com/sudo-kraken/finances-tracker/server/internal/oidc"
	"github.com/sudo-kraken/finances-tracker/server/internal/session"
)

// mockProvider is a minimal OpenID Connect provider: discovery, token
// exchange (client_secret_basic) and userinfo.
type mockProvider struct {
	challenge string
	t         *testing.T
	server    *httptest.Server
	issuer    string

	mu              sync.Mutex
	tokens          map[string]map[string]any // access token → userinfo claims
	codes           map[string]string         // authorization code → access token
	failToken       bool
	failUserInfo    bool
	omitUserinfoIss bool // userinfo response without "iss" (Pocket ID shape)
	idToken         string
	clientID        string
	clientSecret    string
}

func newMockProvider(t *testing.T, claims map[string]any) *mockProvider {
	t.Helper()
	p := &mockProvider{
		t:            t,
		tokens:       map[string]map[string]any{},
		codes:        map[string]string{},
		clientID:     "test-client",
		clientSecret: "test-secret",
	}
	p.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.handle(w, r, claims)
	}))
	p.issuer = p.server.URL
	t.Cleanup(p.server.Close)
	// Seed one authorization code.
	p.codes["test-code"] = "test-access-token"
	p.tokens["test-access-token"] = claims
	return p
}

func (p *mockProvider) handle(w http.ResponseWriter, r *http.Request, claims map[string]any) {
	switch {
	case r.URL.Path == "/authorize":
		p.mu.Lock()
		p.challenge = r.URL.Query().Get("code_challenge")
		p.mu.Unlock()
		http.Error(w, "authorize is driven by the browser", http.StatusNotImplemented)
	case r.URL.Path == "/.well-known/openid-configuration":
		writeJSON(w, http.StatusOK, map[string]any{
			"issuer":                 p.issuer,
			"authorization_endpoint": p.issuer + "/authorize",
			"token_endpoint":         p.issuer + "/token",
			"userinfo_endpoint":      p.issuer + "/userinfo",
		})
	case r.URL.Path == "/token":
		p.handleToken(w, r)
	case r.URL.Path == "/userinfo":
		p.handleUserinfo(w, r, claims)
	default:
		http.NotFound(w, r)
	}
}

func (p *mockProvider) handleToken(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.failToken {
		http.Error(w, "token endpoint failure", http.StatusInternalServerError)
		return
	}
	username, password, ok := r.BasicAuth()
	if !ok || username != p.clientID || password != p.clientSecret {
		http.Error(w, "invalid client", http.StatusUnauthorized)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	if r.Form.Get("grant_type") != "authorization_code" || r.Form.Get("code") != "test-code" {
		http.Error(w, "invalid grant", http.StatusBadRequest)
		return
	}
	verifier := r.Form.Get("code_verifier")
	if verifier == "" {
		http.Error(w, "missing code_verifier", http.StatusBadRequest)
		return
	}
	// S256: BASE64URL(SHA256(ASCII(verifier))) without padding, exactly as
	// RFC 7636 defines it; a wrong computation fails here like a real
	// provider would.
	digest := sha256.Sum256([]byte(verifier))
	if base64.RawURLEncoding.EncodeToString(digest[:]) != p.challenge {
		http.Error(w, "PKCE verification failed", http.StatusBadRequest)
		return
	}
	response := map[string]any{
		"access_token": "test-access-token",
		"token_type":   "Bearer",
	}
	if p.idToken != "" {
		response["id_token"] = p.idToken
	}
	writeJSON(w, http.StatusOK, response)
}

func (p *mockProvider) handleUserinfo(w http.ResponseWriter, r *http.Request, claims map[string]any) {
	p.mu.Lock()
	fail := p.failUserInfo
	p.mu.Unlock()
	if fail {
		http.Error(w, "userinfo failure", http.StatusInternalServerError)
		return
	}
	if r.Header.Get("Authorization") != "Bearer test-access-token" {
		http.Error(w, "invalid token", http.StatusUnauthorized)
		return
	}
	// Patch the issuer claim to the real issuer URL when the test used the
	// "issuer" placeholder.
	effective := claims
	if iss, _ := claims["iss"].(string); iss == "issuer" {
		effective = map[string]any{}
		for key, value := range claims {
			effective[key] = value
		}
		effective["iss"] = p.issuer
	}
	if p.omitUserinfoIss {
		// Mirror providers whose scoped userinfo response carries no "iss".
		delete(effective, "iss")
	}
	writeJSON(w, http.StatusOK, effective)
}

func oidcConfig(cfg *config.Config, provider *mockProvider, mutate func(*config.Config)) {
	cfg.OIDCIssuerURL = provider.issuer
	cfg.OIDCClientID = "test-client"
	cfg.OIDCClientSecret = "test-secret"
	cfg.OIDCRedirectURI = "http://127.0.0.1:1/auth/oidc/callback" // arbitrary absolute callback
	if mutate != nil {
		mutate(cfg)
	}
}

// startOIDC builds a test server with the mock provider wired in.
func startOIDC(t *testing.T, claims map[string]any, mutate func(*config.Config)) (*mockProvider, *httptest.Server, *client) {
	t.Helper()
	provider := newMockProvider(t, claims)

	// The redirect URI must be a valid absolute URL ending in
	// /auth/oidc/callback; any host works because the SPA (or tests) drive
	// the browser. Use a loopback URL with a throwaway port.
	var server *httptest.Server
	var handler http.Handler
	handlerOnce := false

	dir := t.TempDir()
	cfg := config.Load()
	cfg.SecretKey = "test-secret"
	cfg.DatabaseFolder = dir
	oidcConfig(cfg, provider, mutate)

	database, dialect, err := db.Connect(cfg.DatabaseFolder, cfg.DatabaseURI)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	if err := db.UpgradeSchema(context.Background(), database, dialect); err != nil {
		t.Fatal(err)
	}

	// Replace the throwaway redirect URI with the real test server's
	// callback URL after the server exists.
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !handlerOnce {
			// Set the redirect URI to this server's callback and rebuild
			// the client on first use.
			handlerOnce = true
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)

	// Fix the redirect URI now that we know the server URL.
	cfg.OIDCRedirectURI = server.URL + "/auth/oidc/callback"
	clientOIDC, err := oidc.New(map[string]string{
		"OIDC_ISSUER_URL":    cfg.OIDCIssuerURL,
		"OIDC_CLIENT_ID":     cfg.OIDCClientID,
		"OIDC_CLIENT_SECRET": cfg.OIDCClientSecret,
		"OIDC_REDIRECT_URI":  cfg.OIDCRedirectURI,
	}, cfg.OIDCAutoProvision, cfg.OIDCOnly, cfg.OIDCDisplayName)
	if err != nil {
		t.Fatal(err)
	}
	apiServer := New(cfg, database, dialect, clientOIDC, loggerFor(t))
	handler = apiServer.Handler()

	return provider, server, newClient(t, server.URL)
}

// startAuthorization begins an OIDC flow and returns (authorizeURL, state).
func startAuthorization(t *testing.T, c *client, path string) (*url.URL, string) {
	t.Helper()
	resp, _ := c.postJSON(path, nil)
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("POST %s status = %d, want 302", path, resp.StatusCode)
	}
	location := resp.Header.Get("Location")
	if !strings.HasPrefix(location, "http") {
		t.Fatalf("unexpected location %q", location)
	}
	parsed, err := url.Parse(location)
	if err != nil {
		t.Fatal(err)
	}
	// Visit the provider authorize endpoint like a browser would, so the mock
	// captures the code_challenge and verifies PKCE at token exchange.
	if respAuthorize, err := c.http.Get(parsed.String()); err != nil {
		t.Fatal(err)
	} else {
		respAuthorize.Body.Close()
	}
	return parsed, parsed.Query().Get("state")
}

func runCallback(t *testing.T, c *client, state string) (*http.Response, []byte) {
	t.Helper()
	resp, data := c.do("GET", fmt.Sprintf("/auth/oidc/callback?code=test-code&state=%s", url.QueryEscape(state)), nil, nil)
	return resp, data
}

// fakeIDToken builds an unsigned JWT shaped like a real id_token for the
// ParseIDTokenClaims decoder.
func fakeIDToken(iss string) string {
	encode := func(value any) string {
		raw, _ := json.Marshal(value)
		return base64.RawURLEncoding.EncodeToString(raw)
	}
	return encode(map[string]any{"alg": "none", "typ": "JWT"}) + "." +
		encode(map[string]any{"iss": iss, "sub": "id-token-sub"}) + ".signature"
}

// TestOIDCUserinfoWithoutIssuerClaim: a provider whose scoped userinfo
// response carries no "iss" (Pocket ID's shape) must still complete sign-in,
// with the issuer cross-checked against the id_token.
func TestOIDCUserinfoWithoutIssuerClaim(t *testing.T) {
	claims := map[string]any{
		"iss":                "issuer",
		"sub":                "subject-noiss",
		"email":              "noiss@example.com",
		"preferred_username": "No Iss",
	}
	provider, _, c := startOIDC(t, claims, func(cfg *config.Config) { cfg.OIDCAutoProvision = true })
	provider.omitUserinfoIss = true
	provider.idToken = fakeIDToken(provider.issuer)

	authorizeURL, state := startAuthorization(t, c, "/auth/oidc/login")
	if authorizeURL.Query().Get("iss") != "" {
		t.Fatal("unexpected iss in the authorize URL")
	}
	resp, data := runCallback(t, c, state)
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/months" {
		t.Fatalf("callback: %d %s → %q", resp.StatusCode, data, resp.Header.Get("Location"))
	}
	if me := c.me(); me["authenticated"] != true {
		t.Fatalf("me after login = %v", me)
	}
}

// TestOIDCIDTokenIssuerMismatch: when neither the userinfo response nor the
// id_token confirms the configured issuer, sign-in must fail.
func TestOIDCIDTokenIssuerMismatch(t *testing.T) {
	claims := map[string]any{
		"iss":                "issuer",
		"sub":                "subject-mismatch",
		"email":              "mismatch@example.com",
		"preferred_username": "Mismatch",
	}
	provider, _, c := startOIDC(t, claims, func(cfg *config.Config) { cfg.OIDCAutoProvision = true })
	provider.omitUserinfoIss = true
	provider.idToken = fakeIDToken("https://evil.example.com")

	_, state := startAuthorization(t, c, "/auth/oidc/login")
	resp, data := runCallback(t, c, state)
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/login" {
		t.Fatalf("callback: %d %s → %q", resp.StatusCode, data, resp.Header.Get("Location"))
	}
	me := c.me() // consumes the flash
	if me["authenticated"] != false {
		t.Fatalf("me after failed login = %v", me)
	}
	flash, _ := me["flash"].(map[string]any)
	if msg, _ := flash["message"].(string); msg != "Identity provider sign-in failed. Please try again." {
		t.Fatalf("flash = %v", me["flash"])
	}
}

func TestOIDCLoginAutoProvision(t *testing.T) {
	claims := map[string]any{
		"iss":                "issuer",
		"sub":                "subject-1",
		"email":              "user@example.com",
		"preferred_username": "Alice Doe",
	}
	_, _, c := startOIDC(t, claims, func(cfg *config.Config) { cfg.OIDCAutoProvision = true })

	authorizeURL, state := startAuthorization(t, c, "/auth/oidc/login")
	if q := authorizeURL.Query(); q.Get("client_id") != "test-client" ||
		q.Get("response_type") != "code" ||
		q.Get("scope") != "openid profile email" ||
		q.Get("code_challenge_method") != "S256" ||
		q.Get("code_challenge") == "" ||
		q.Get("nonce") == "" ||
		q.Get("prompt") != "" {
		t.Fatalf("authorize params wrong: %v", q)
	}
	// Login flows must NOT include prompt=login.
	if authorizeURL.Query().Get("prompt") == "login" {
		t.Fatal("login flow must not send prompt=login")
	}

	resp, data := runCallback(t, c, state)
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/months" {
		t.Fatalf("callback: %d %s → %q", resp.StatusCode, data, resp.Header.Get("Location"))
	}

	me := c.me()
	if me["authenticated"] != true {
		t.Fatalf("me after provisioning = %v", me)
	}
	username, _ := me["username"].(string)
	if !strings.HasPrefix(username, "Alice-Doe-") || len(username) != len("Alice-Doe-")+12 {
		t.Fatalf("provisioned username = %q", username)
	}
}

func TestOIDCLinkFlow(t *testing.T) {
	claims := map[string]any{
		"iss":   "issuer",
		"sub":   "subject-1",
		"email": "user@example.com",
	}
	provider, _, c := startOIDC(t, claims, nil)

	c.registerAndLogin("alice", "correct horse battery staple")

	authorizeURL, state := startAuthorization(t, c, "/auth/oidc/link")
	if authorizeURL.Query().Get("prompt") != "login" {
		t.Fatal("link flow must send prompt=login")
	}

	resp, data := runCallback(t, c, state)
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/auth/oidc/settings" {
		t.Fatalf("callback: %d %s → %q", resp.StatusCode, data, resp.Header.Get("Location"))
	}

	// The settings API reports the connection.
	resp, data = c.do("GET", "/api/oidc/settings", nil, nil)
	requireStatus(t, resp, http.StatusOK, data)
	var settings map[string]any
	if err := json.Unmarshal(data, &settings); err != nil {
		t.Fatal(err)
	}
	if settings["connected"] != true {
		t.Fatalf("settings = %v", settings)
	}
	identity, _ := settings["identity"].(map[string]any)
	if identity["email"] != "user@example.com" || identity["issuer"] != provider.issuer {
		t.Fatalf("identity = %v", identity)
	}

	// Disconnect (recent local auth still in window).
	resp, _ = c.postJSON("/auth/oidc/disconnect", map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("disconnect: %d %s", resp.StatusCode, data)
	}
	resp, data = c.do("GET", "/api/oidc/settings", nil, nil)
	requireStatus(t, resp, http.StatusOK, data)
	if err := json.Unmarshal(data, &settings); err != nil {
		t.Fatal(err)
	}
	if settings["connected"] != false {
		t.Fatalf("settings after disconnect = %v", settings)
	}
}

func TestOIDCLinkRequiresRecentLocalAuth(t *testing.T) {
	claims := map[string]any{"iss": "issuer", "sub": "subject-1"}
	_, server, c := startOIDC(t, claims, nil)
	c.registerAndLogin("alice", "correct horse battery staple")

	// Forge an expired local-authentication window (19 minutes ago) into a
	// properly signed session cookie.
	cookie := forgeSessionCookie(t, "test-secret", map[string]any{
		"user_id":                1,
		"auth_method":            "password",
		"local_authenticated_at": time.Now().Unix() - 19*60,
	}, server.URL)
	resp, data := c.do("POST", "/auth/oidc/link", nil, map[string]string{
		"Cookie": "session=" + cookie,
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("link with expired window: %d %s", resp.StatusCode, data)
	}

	// An unauthenticated client cannot link at all.
	other := newClient(t, server.URL)
	resp, _ = other.postJSON("/auth/oidc/link", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated link: %d %s", resp.StatusCode, data)
	}
}

// forgeSessionCookie signs a session payload the same way the server does.
func forgeSessionCookie(t *testing.T, secret string, payload map[string]any, base string) string {
	t.Helper()
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	store := session.NewStore(secret, false)
	_ = base
	return store.EncodeValue(data)
}

func TestOIDCNoLinkedAccountMessage(t *testing.T) {
	claims := map[string]any{"iss": "issuer", "sub": "subject-1"}
	_, _, c := startOIDC(t, claims, nil) // auto-provision OFF

	_, state := startAuthorization(t, c, "/auth/oidc/login")
	resp, _ := runCallback(t, c, state)
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/login" {
		t.Fatalf("callback redirect = %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	me := c.me()
	flash, _ := me["flash"].(map[string]any)
	if flash == nil || flash["message"] !=
		"No linked account was found. Sign in with your password, then connect the identity provider from Account." {
		t.Fatalf("flash = %v", me["flash"])
	}
}

func TestOIDCCallbackExpiredState(t *testing.T) {
	claims := map[string]any{"iss": "issuer", "sub": "subject-1"}
	_, _, c := startOIDC(t, claims, nil)

	resp, data := c.do("GET", "/auth/oidc/callback?code=test-code&state=bogus", nil, nil)
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/login" {
		t.Fatalf("callback redirect = %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	_ = data
	me := c.me()
	flash, _ := me["flash"].(map[string]any)
	if flash == nil || flash["message"] != "The sign-in request expired. Please try again." {
		t.Fatalf("flash = %v (data %s)", me["flash"], data)
	}
}

func TestOIDCCallbackWithoutFlow(t *testing.T) {
	claims := map[string]any{"iss": "issuer", "sub": "subject-1"}
	_, _, c := startOIDC(t, claims, nil)

	resp, _ := c.do("GET", "/auth/oidc/callback?code=test-code", nil, nil)
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/login" {
		t.Fatalf("callback redirect = %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	me := c.me()
	flash, _ := me["flash"].(map[string]any)
	if flash == nil || flash["message"] != "The sign-in request expired. Please try again." {
		t.Fatalf("flash = %v", me["flash"])
	}
}

func TestOIDCProviderFailureMessage(t *testing.T) {
	claims := map[string]any{"iss": "issuer", "sub": "subject-1"}
	provider, _, c := startOIDC(t, claims, func(cfg *config.Config) { cfg.OIDCAutoProvision = true })
	provider.mu.Lock()
	provider.failToken = true
	provider.mu.Unlock()

	_, state := startAuthorization(t, c, "/auth/oidc/login")
	resp, _ := runCallback(t, c, state)
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/login" {
		t.Fatalf("callback redirect = %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	me := c.me()
	flash, _ := me["flash"].(map[string]any)
	if flash == nil || flash["message"] != "Identity provider sign-in failed. Please try again." {
		t.Fatalf("flash = %v", me["flash"])
	}
}

func TestOIDCPreferredUsernameCollision(t *testing.T) {
	claims := map[string]any{
		"iss":                "issuer",
		"sub":                "subject-1",
		"preferred_username": "alice",
	}
	_, server, c := startOIDC(t, claims, func(cfg *config.Config) { cfg.OIDCAutoProvision = true })

	c.registerAndLogin("alice", "correct horse battery staple")

	// The OIDC login endpoint redirects authenticated users to /months, so
	// the collision is exercised from a separate anonymous client.
	oidcClient := newClient(t, server.URL)
	_, state := startAuthorization(t, oidcClient, "/auth/oidc/login")
	resp, _ := runCallback(t, oidcClient, state)
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/login" {
		t.Fatalf("callback redirect = %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	me := oidcClient.me()
	flash, _ := me["flash"].(map[string]any)
	if flash == nil || flash["message"] !=
		"A local account with that username already exists. Sign in with its password and connect the identity provider." {
		t.Fatalf("flash = %v", me["flash"])
	}
}

func TestOIDCProvisionClaimsRegistrationGate(t *testing.T) {
	claims := map[string]any{
		"iss":   "issuer",
		"sub":   "subject-1",
		"email": "user@example.com",
	}
	_, _, c := startOIDC(t, claims, func(cfg *config.Config) { cfg.OIDCAutoProvision = true })

	// Before provisioning: registration is open (no users).
	if payload := c.me(); payload["registrationOpen"] != true {
		t.Fatalf("registrationOpen before = %v", payload["registrationOpen"])
	}

	_, state := startAuthorization(t, c, "/auth/oidc/login")
	resp, _ := runCallback(t, c, state)
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/months" {
		t.Fatalf("callback redirect = %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}

	// After provisioning: the gate is claimed.
	if payload := c.me(); payload["registrationOpen"] != false {
		t.Fatalf("registrationOpen after = %v", payload["registrationOpen"])
	}
}

func TestOIDCDisabledRoutesReturn404(t *testing.T) {
	_, c, _ := newTestServer(t, nil)
	for _, path := range []string{"/auth/oidc/settings", "/api/oidc/settings"} {
		resp, _ := c.do("GET", path, nil, nil)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("GET %s status = %d, want 404", path, resp.StatusCode)
		}
	}
	resp, _ := c.postJSON("/auth/oidc/login", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("POST /auth/oidc/login status = %d, want 404", resp.StatusCode)
	}
}

func TestOIDCOnlyFullFlow(t *testing.T) {
	claims := map[string]any{
		"iss":   "issuer",
		"sub":   "subject-1",
		"email": "user@example.com",
	}
	_, _, c := startOIDC(t, claims, func(cfg *config.Config) {
		cfg.OIDCAutoProvision = true
		cfg.OIDCOnly = true
	})

	// Local login disabled.
	resp, payload := c.login("alice", "correct horse battery staple")
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("local login under OIDC-only: %d %v", resp.StatusCode, payload)
	}

	// OIDC login works and lands authenticated.
	_, state := startAuthorization(t, c, "/auth/oidc/login")
	resp, _ = runCallback(t, c, state)
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/months" {
		t.Fatalf("callback redirect = %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	me := c.me()
	if me["authenticated"] != true {
		t.Fatalf("me after OIDC-only login = %v", me)
	}

	// Link is blocked in OIDC-only mode.
	resp, data := c.postJSON("/auth/oidc/link", map[string]any{})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("link under OIDC-only: %d %s", resp.StatusCode, data)
	}
}

// TestOIDCLoginJSONRedirect: the SPA cannot follow the cross-origin provider
// redirect with fetch, so JSON callers must receive the authorize URL to
// navigate to, and the flow must still complete through the callback.
func TestOIDCLoginJSONRedirect(t *testing.T) {
	claims := map[string]any{
		"iss":                "issuer",
		"sub":                "subject-json",
		"email":              "json@example.com",
		"preferred_username": "Json User",
	}
	_, _, c := startOIDC(t, claims, func(cfg *config.Config) { cfg.OIDCAutoProvision = true })

	resp, data := c.do("POST", "/auth/oidc/login", nil, map[string]string{
		"X-CSRFToken": c.csrf(),
		"Accept":      "application/json",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /auth/oidc/login status = %d, want 200 with body %s", resp.StatusCode, data)
	}
	var payload map[string]any
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("body = %s: %v", data, err)
	}
	redirect, _ := payload["redirect"].(string)
	if redirect == "" {
		t.Fatalf("redirect missing from %v", payload)
	}
	authorize, err := url.Parse(redirect)
	if err != nil {
		t.Fatal(err)
	}
	// Visit the provider like a browser so the mock captures the PKCE
	// challenge for the token exchange.
	if respAuthorize, err := c.http.Get(authorize.String()); err != nil {
		t.Fatal(err)
	} else {
		respAuthorize.Body.Close()
	}
	if q := authorize.Query(); q.Get("client_id") != "test-client" ||
		q.Get("code_challenge_method") != "S256" ||
		q.Get("state") == "" ||
		q.Get("nonce") == "" {
		t.Fatalf("authorize params wrong: %v", q)
	}

	resp, data = runCallback(t, c, authorize.Query().Get("state"))
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/months" {
		t.Fatalf("callback: %d %s → %q", resp.StatusCode, data, resp.Header.Get("Location"))
	}
	if me := c.me(); me["authenticated"] != true {
		t.Fatalf("me after JSON login = %v", me)
	}
}
