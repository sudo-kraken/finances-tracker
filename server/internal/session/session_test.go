package session

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRoundTripAndVerify(t *testing.T) {
	store := NewStore("secret", false)
	data := &Data{
		UserID:               42,
		AuthMethod:           "password",
		LocalAuthenticatedAt: 1700000000,
		CSRFToken:            "token",
	}
	s := &Session{data: data, modified: true}
	rec := httptest.NewRecorder()
	store.Save(rec, s)
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("cookies = %v", cookies)
	}
	cookie := cookies[0]
	if cookie.Name != CookieName {
		t.Fatalf("cookie name = %q", cookie.Name)
	}
	if cookie.Path != "/" || !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.Secure {
		t.Fatalf("cookie flags wrong: %+v", cookie)
	}
	if cookie.MaxAge != 0 && cookie.Expires.IsZero() == false {
		t.Fatalf("session cookie must not have MaxAge/Expires: %+v", cookie)
	}

	// Reload through a request.
	req := httptest.NewRequest("GET", "/", nil)
	req.AddCookie(cookie)
	loaded := store.Load(req)
	if loaded.UserID() != 42 || loaded.AuthMethod() != "password" ||
		loaded.LocalAuthenticatedAt() != 1700000000 || loaded.Data().CSRFToken != "token" {
		t.Fatalf("loaded = %+v", loaded.Data())
	}
	if loaded.Modified() {
		t.Fatal("unmodified load must not be marked modified")
	}
}

func TestSecureCookieFlag(t *testing.T) {
	store := NewStore("secret", true)
	s := &Session{data: &Data{CSRFToken: "t"}, modified: true}
	rec := httptest.NewRecorder()
	store.Save(rec, s)
	if !rec.Result().Cookies()[0].Secure {
		t.Fatal("secure flag missing")
	}
}

func TestGarbageCookiesAnonymous(t *testing.T) {
	store := NewStore("secret", false)
	for _, value := range []string{"garbage", "abc.def", "eyJhIjox.bad-signature"} {
		req := httptest.NewRequest("GET", "/", nil)
		req.AddCookie(&http.Cookie{Name: CookieName, Value: value})
		s := store.Load(req)
		if s.Authenticated() || s.Data().CSRFToken != "" {
			t.Fatalf("garbage cookie %q loaded data: %+v", value, s.Data())
		}
	}
}

func TestSignatureTamper(t *testing.T) {
	store := NewStore("secret", false)
	s := &Session{data: &Data{UserID: 7}, modified: true}
	rec := httptest.NewRecorder()
	store.Save(rec, s)
	cookie := rec.Result().Cookies()[0]

	// Tamper with the payload.
	tampered := cookie.Value[:len(cookie.Value)-4] + "AAAA"
	req := httptest.NewRequest("GET", "/", nil)
	req.AddCookie(&http.Cookie{Name: CookieName, Value: tampered})
	if loaded := store.Load(req); loaded.Authenticated() {
		t.Fatal("tampered cookie must be rejected")
	}

	// A different key must reject the cookie.
	other := NewStore("other-key", false)
	req2 := httptest.NewRequest("GET", "/", nil)
	req2.AddCookie(cookie)
	if loaded := other.Load(req2); loaded.Authenticated() {
		t.Fatal("cookie signed with another key must be rejected")
	}
}

func TestClearDeletesCookie(t *testing.T) {
	store := NewStore("secret", false)
	s := &Session{data: &Data{UserID: 7, AuthMethod: "password"}, modified: true}
	s.Clear()
	rec := httptest.NewRecorder()
	store.Save(rec, s)
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Value != "" || cookies[0].MaxAge != -1 {
		t.Fatalf("clear cookies = %+v", cookies)
	}
}

func TestFlowAndFlashSingleUse(t *testing.T) {
	s := &Session{data: &Data{}, modified: false}
	s.SetFlow(&Flow{Action: "login", State: "s", Nonce: "n", CodeVerifier: "v"})
	if s.Data().OidcFlow == nil {
		t.Fatal("flow not stored")
	}
	flow := s.PopFlow()
	if flow == nil || flow.Action != "login" {
		t.Fatalf("flow = %+v", flow)
	}
	if s.PopFlow() != nil {
		t.Fatal("flow must be single use")
	}
	s.SetFlash("boom", "error")
	flash := s.PopFlash()
	if flash == nil || flash.Message != "boom" || flash.Category != "error" {
		t.Fatalf("flash = %+v", flash)
	}
	if s.PopFlash() != nil {
		t.Fatal("flash must be single use")
	}
}

func TestStartLoginClearsPriorData(t *testing.T) {
	store := NewStore("secret", false)
	s := &Session{data: &Data{UserID: 1, CSRFToken: "old", OidcFlow: &Flow{Action: "login"}}, modified: true}
	s.StartLogin(9, "oidc", 0)
	rec := httptest.NewRecorder()
	store.Save(rec, s)
	req := httptest.NewRequest("GET", "/", nil)
	req.AddCookie(rec.Result().Cookies()[0])
	loaded := store.Load(req)
	if loaded.UserID() != 9 || loaded.AuthMethod() != "oidc" {
		t.Fatalf("loaded = %+v", loaded.Data())
	}
	if loaded.Data().CSRFToken != "" || loaded.Data().OidcFlow != nil {
		t.Fatalf("login must clear prior data: %+v", loaded.Data())
	}
}

func TestCSRFTokenStable(t *testing.T) {
	s := &Session{data: &Data{}, modified: false}
	first := s.CSRToken()
	if first == "" {
		t.Fatal("token missing")
	}
	if s.CSRToken() != first {
		t.Fatal("token changed on second call")
	}
	if len(first) < 32 {
		t.Fatalf("token too short: %q", first)
	}
}
