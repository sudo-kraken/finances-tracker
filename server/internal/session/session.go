// Package session implements the signed-cookie session shared with the Flask
// app's contract: an HMAC-SHA256 signature over a JSON payload in a cookie
// named "session" (HttpOnly, SameSite=Lax, Secure per environment, Path=/,
// no MaxAge — a browser-session cookie).
//
// Session fields: user_id, auth_method ("password"|"oidc"),
// local_authenticated_at (unix seconds), csrf_token, transient oidc_flow,
// and a one-shot flash message used to carry Python-style flash strings to
// the SPA. Old or garbage cookies are treated as anonymous.
package session

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// CookieName matches Flask's default session cookie name.
const CookieName = "session"

// Flow describes a transient OIDC authorization flow (single-use).
type Flow struct {
	Action       string `json:"action"` // "login" | "link"
	UserID       int64  `json:"user_id,omitempty"`
	HasUserID    bool   `json:"has_user_id,omitempty"`
	State        string `json:"state"`
	Nonce        string `json:"nonce"`
	CodeVerifier string `json:"code_verifier"`
}

// Flash is a one-shot message carried to the SPA via /api/me.
type Flash struct {
	Message  string `json:"message"`
	Category string `json:"category"` // "error" | "warning" | "success" | "message"
}

// Data is the JSON payload of the session cookie.
type Data struct {
	UserID               int64  `json:"user_id,omitempty"`
	AuthMethod           string `json:"auth_method,omitempty"`
	LocalAuthenticatedAt int64  `json:"local_authenticated_at,omitempty"`
	CSRFToken            string `json:"csrf_token,omitempty"`
	OidcFlow             *Flow  `json:"oidc_flow,omitempty"`
	Flash                *Flash `json:"flash,omitempty"`
}

// Store signs and verifies session cookies with SECRET_KEY.
type Store struct {
	key    []byte
	secure bool
}

func NewStore(secretKey string, secure bool) *Store {
	return &Store{key: []byte(secretKey), secure: secure}
}

// Session is the per-request view of the session data.
type Session struct {
	data     *Data
	store    *Store
	modified bool
}

// ContextKey is the context key under which the middleware stores the
// request's session.
type ContextKey struct{}

// FromContext returns the request's session (set by the middleware).
func FromContext(ctx context.Context) *Session {
	if s, ok := ctx.Value(ContextKey{}).(*Session); ok {
		return s
	}
	return nil
}

// Data returns the underlying payload (read-only view).
func (s *Session) Data() *Data { return s.data }

// Modified reports whether the session changed since load.
func (s *Session) Modified() bool { return s.modified }

func (s *Session) mark() { s.modified = true }

// UserID returns the signed-in user id, or 0 when anonymous.
func (s *Session) UserID() int64 {
	if s.data == nil {
		return 0
	}
	return s.data.UserID
}

// Authenticated reports whether a user is signed in.
func (s *Session) Authenticated() bool { return s.UserID() != 0 }

// AuthMethod returns "password", "oidc" or "".
func (s *Session) AuthMethod() string {
	if s.data == nil {
		return ""
	}
	return s.data.AuthMethod
}

// LocalAuthenticatedAt returns the unix timestamp of the last password
// sign-in, or 0.
func (s *Session) LocalAuthenticatedAt() int64 {
	if s.data == nil {
		return 0
	}
	return s.data.LocalAuthenticatedAt
}

// Clear empties the session (Flask session.clear()).
func (s *Session) Clear() {
	s.data = &Data{}
	s.mark()
}

// StartLogin mirrors the Flask login flow: session.clear() then set the
// given fields.
func (s *Session) StartLogin(userID int64, authMethod string, authenticatedAt int64) {
	s.data = &Data{UserID: userID, AuthMethod: authMethod, LocalAuthenticatedAt: authenticatedAt}
	s.mark()
}

// SetFlow stores the transient OIDC flow state.
func (s *Session) SetFlow(flow *Flow) {
	s.data.OidcFlow = flow
	s.mark()
}

// PopFlow removes and returns the flow state (single use).
func (s *Session) PopFlow() *Flow {
	flow := s.data.OidcFlow
	s.data.OidcFlow = nil
	if flow != nil {
		s.mark()
	}
	return flow
}

// SetFlash stores a one-shot message.
func (s *Session) SetFlash(message, category string) {
	s.data.Flash = &Flash{Message: message, Category: category}
	s.mark()
}

// PopFlash returns and clears the stored flash message.
func (s *Session) PopFlash() *Flash {
	flash := s.data.Flash
	s.data.Flash = nil
	if flash != nil {
		s.mark()
	}
	return flash
}

// CSRToken returns the session's CSRF token, generating one when absent
// (mirrors flask-wtf regenerating the token on first use).
func (s *Session) CSRToken() string {
	if s.data.CSRFToken == "" {
		s.data.CSRFToken = NewToken()
		s.mark()
	}
	return s.data.CSRFToken
}

// NewToken returns a random url-safe token (secrets.token_urlsafe equivalent).
func NewToken() string {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		panic("session: cannot generate token: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(buf)
}

// EncodeValue signs a raw JSON payload and returns the cookie value
// (test helper).
func (st *Store) EncodeValue(payload []byte) string {
	mac := hmac.New(sha256.New, st.key)
	mac.Write(payload)
	return base64.RawURLEncoding.EncodeToString(payload) + "." +
		base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// Load parses and verifies the session cookie. A missing, malformed or
// badly signed cookie yields an empty (anonymous) session — never an error.
func (st *Store) Load(r *http.Request) *Session {
	s := &Session{store: st, data: &Data{}}
	cookie, err := r.Cookie(CookieName)
	if err != nil || cookie.Value == "" {
		return s
	}
	payload, err := st.verify(cookie.Value)
	if err != nil {
		return s
	}
	var data Data
	if err := json.Unmarshal(payload, &data); err != nil {
		return s
	}
	s.data = &data
	return s
}

// verify splits value into payload.signature and checks the HMAC.
func (st *Store) verify(value string) ([]byte, error) {
	dot := strings.LastIndexByte(value, '.')
	if dot <= 0 || dot == len(value)-1 {
		return nil, errors.New("session: malformed cookie")
	}
	payloadB64, sigB64 := value[:dot], value[dot+1:]
	payload, err := base64.RawURLEncoding.DecodeString(payloadB64)
	if err != nil {
		return nil, err
	}
	sig, err := base64.RawURLEncoding.DecodeString(sigB64)
	if err != nil {
		return nil, err
	}
	mac := hmac.New(sha256.New, st.key)
	mac.Write(payload)
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return nil, errors.New("session: bad signature")
	}
	return payload, nil
}

// Save writes the session cookie when the session was modified. An empty
// session deletes the cookie. The modified flag is cleared so a second Save
// (e.g. from a deferring writer) is a no-op.
func (st *Store) Save(w http.ResponseWriter, s *Session) {
	if s == nil || !s.modified {
		return
	}
	s.modified = false
	if isEmpty(s.data) {
		// Deletion cookie: no attributes beyond the expiry matter. The
		// session cookie's Secure flag is deployment-controlled
		// (SESSION_COOKIE_SECURE); see newCookie for the rationale.
		http.SetCookie(w, st.deleteCookie()) // lgtm [go/cookie-secure-not-set]
		return
	}
	payload, err := json.Marshal(s.data)
	if err != nil {
		return
	}
	mac := hmac.New(sha256.New, st.key)
	mac.Write(payload)
	value := base64.RawURLEncoding.EncodeToString(payload) + "." +
		base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	// Secure stays deployment-controlled: SESSION_COOKIE_SECURE=true is set
	// whenever the public URL is HTTPS-only (as documented), while local
	// plain-HTTP deployments intentionally keep it false so sign-in keeps
	// working. TLS is terminated at the reverse proxy or ingress in those
	// deployments, mirroring the previous Python behaviour.
	http.SetCookie(w, st.newCookie(value)) // lgtm [go/cookie-secure-not-set]
}

func isEmpty(data *Data) bool {
	return data.UserID == 0 && data.AuthMethod == "" && data.LocalAuthenticatedAt == 0 &&
		data.CSRFToken == "" && data.OidcFlow == nil && data.Flash == nil
}

func (st *Store) newCookie(value string) *http.Cookie {
	return &http.Cookie{
		Name:     CookieName,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		Secure:   st.secure,
		SameSite: http.SameSiteLaxMode,
		// No MaxAge/Expires: browser-session cookie, like the Flask app.
	}
}

func (st *Store) deleteCookie() *http.Cookie {
	return &http.Cookie{
		Name:     CookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   st.secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	}
}
