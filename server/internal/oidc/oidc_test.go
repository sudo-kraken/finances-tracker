package oidc

import (
	"net/url"
	"strings"
	"testing"
)

func TestNewDisabled(t *testing.T) {
	client, err := New(map[string]string{}, false, false, "")
	if client != nil || err != nil {
		t.Fatalf("expected (nil, nil), got (%v, %v)", client, err)
	}
}

func TestNewOIDCOnlyWithoutConfig(t *testing.T) {
	_, err := New(map[string]string{}, false, true, "")
	if err == nil {
		t.Fatal("expected error")
	}
	want := "OIDC_ONLY requires a complete OIDC configuration; set OIDC_ISSUER_URL, " +
		"OIDC_CLIENT_ID, OIDC_CLIENT_SECRET and OIDC_REDIRECT_URI"
	if err.Error() != want {
		t.Fatalf("message = %q, want %q", err.Error(), want)
	}
}

func TestNewIncompleteConfig(t *testing.T) {
	_, err := New(map[string]string{
		"OIDC_ISSUER_URL": "https://id.example.com",
		"OIDC_CLIENT_ID":  "client",
	}, false, false, "")
	if err == nil {
		t.Fatal("expected error")
	}
	want := "OIDC configuration is incomplete; also set: OIDC_CLIENT_SECRET, OIDC_REDIRECT_URI"
	if err.Error() != want {
		t.Fatalf("message = %q, want %q", err.Error(), want)
	}
}

func validCore(redirect string) map[string]string {
	return map[string]string{
		"OIDC_ISSUER_URL":    "https://id.example.com",
		"OIDC_CLIENT_ID":     "client",
		"OIDC_CLIENT_SECRET": "secret",
		"OIDC_REDIRECT_URI":  redirect,
	}
}

func TestNewValidConfig(t *testing.T) {
	client, err := New(validCore("https://app.example.com/auth/oidc/callback"), true, false, "My ID")
	if err != nil {
		t.Fatal(err)
	}
	if !client.AutoProvision {
		t.Fatal("auto provision flag lost")
	}
	if client.DisplayName != "My ID" {
		t.Fatalf("display name = %q", client.DisplayName)
	}
	if client.ClientSecret != "secret" {
		t.Fatalf("secret = %q", client.ClientSecret)
	}
}

func TestValidateURLCases(t *testing.T) {
	cases := []struct {
		name     string
		value    string
		callback bool
		wantErr  string
	}{
		{"http localhost ok", "http://localhost:8080/auth/oidc/callback", true, ""},
		{"http 127.0.0.1 ok", "http://127.0.0.1/auth/oidc/callback", true, ""},
		{"http ::1 ok", "http://[::1]/auth/oidc/callback", true, ""},
		{"https ok", "https://app.example.com/auth/oidc/callback", true, ""},
		{"http external", "http://app.example.com/auth/oidc/callback", true, "OIDC_ISSUER_URL must use HTTPS except on localhost"},
		{"query forbidden", "https://app.example.com/auth/oidc/callback?x=1", true, "OIDC_ISSUER_URL must be an absolute HTTP(S) URL without a query or fragment"},
		{"fragment forbidden", "https://app.example.com/auth/oidc/callback#f", true, "OIDC_ISSUER_URL must be an absolute HTTP(S) URL without a query or fragment"},
		{"userinfo forbidden", "https://user:pass@app.example.com/cb", false, "OIDC_ISSUER_URL must be an absolute HTTP(S) URL without a query or fragment"},
		{"space forbidden", "https://app example.com/cb", false, "OIDC_ISSUER_URL must be an absolute HTTP(S) URL without a query or fragment"},
		{"not a url", "not a url", false, "OIDC_ISSUER_URL must be an absolute HTTP(S) URL without a query or fragment"},
		{"wrong callback path", "https://app.example.com/callback", true, "OIDC_REDIRECT_URI must end with /auth/oidc/callback"},
		{"ftp scheme", "ftp://app.example.com/cb", false, "OIDC_ISSUER_URL must be an absolute HTTP(S) URL without a query or fragment"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateURL("OIDC_ISSUER_URL", tc.value, tc.callback)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			// The name in the expected message depends on which URL failed;
			// validateURL uses the passed name.
			if err == nil {
				t.Fatalf("expected error %q, got nil", tc.wantErr)
			}
			if err.Error() != tc.wantErr {
				t.Fatalf("error = %q, want %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestIssuerLengthLimit(t *testing.T) {
	core := validCore("https://app.example.com/auth/oidc/callback")
	long := "https://" + strings.Repeat("a", 300) + ".com"
	core["OIDC_ISSUER_URL"] = long
	_, err := New(core, false, false, "")
	if err == nil || err.Error() != "OIDC_ISSUER_URL must be no longer than 255 characters" {
		t.Fatalf("err = %v", err)
	}
}

func TestDisplayNameNormalization(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", "Pocket ID"},
		{"   ", "Pocket ID"},
		{"  My Provider  ", "My Provider"},
		{strings.Repeat("x", 100), strings.Repeat("x", 64)},
	}
	for _, tc := range cases {
		if got := DisplayName(tc.in); got != tc.want {
			t.Errorf("DisplayName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestValidateIdentity(t *testing.T) {
	client := &Client{IssuerURL: "https://id.example.com"}

	if got := client.ValidateIdentity(nil); got != nil {
		t.Fatal("nil claims must fail")
	}
	if got := client.ValidateIdentity(map[string]any{"iss": "other", "sub": "s"}); got != nil {
		t.Fatal("issuer mismatch must fail")
	}
	if got := client.ValidateIdentity(map[string]any{"iss": "https://id.example.com", "sub": ""}); got != nil {
		t.Fatal("empty subject must fail")
	}
	if got := client.ValidateIdentity(map[string]any{"iss": "https://id.example.com", "sub": strings.Repeat("s", 256)}); got != nil {
		t.Fatal("long subject must fail")
	}
	got := client.ValidateIdentity(map[string]any{
		"iss": "https://id.example.com", "sub": "s", "email": "a@b.co",
	})
	if got == nil || got.Issuer != "https://id.example.com" || got.Subject != "s" || got.Email != "a@b.co" {
		t.Fatalf("identity = %+v", got)
	}
	// Email longer than 320 characters is dropped (identity still valid).
	got = client.ValidateIdentity(map[string]any{
		"iss": "https://id.example.com", "sub": "s", "email": strings.Repeat("e", 321),
	})
	if got == nil || got.HasEmail {
		t.Fatalf("long email must be dropped: %+v", got)
	}
	// Non-string email is dropped.
	got = client.ValidateIdentity(map[string]any{
		"iss": "https://id.example.com", "sub": "s", "email": 42,
	})
	if got == nil || got.HasEmail {
		t.Fatalf("non-string email must be dropped: %+v", got)
	}
}

func TestAuthorizeURLIncludesPKCE(t *testing.T) {
	client := &Client{
		IssuerURL:   "https://id.example.com",
		ClientID:    "client",
		RedirectURI: "https://app.example.com/auth/oidc/callback",
	}
	discovery := &Discovery{AuthorizationEndpoint: "https://id.example.com/authorize?foo=bar"}
	raw := client.AuthorizeURL(discovery, "state-1", "nonce-1", "verifier-1", "login")
	parsed, err := url.ParseQuery(raw[strings.Index(raw, "?")+1:])
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Get("code_challenge_method") != "S256" || parsed.Get("code_challenge") == "" {
		t.Fatalf("missing PKCE: %v", parsed)
	}
	if parsed.Get("state") != "state-1" || parsed.Get("nonce") != "nonce-1" {
		t.Fatalf("state/nonce wrong: %v", parsed)
	}
	if parsed.Get("prompt") != "login" {
		t.Fatalf("prompt wrong: %v", parsed)
	}
}
