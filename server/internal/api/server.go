// Package api implements every HTTP route from REWRITE_SPEC.md's "HTTP API
// for the React frontend" table plus the SPA shell serving, the security
// headers, the CSRF middleware and the OIDC-only session enforcement.
package api

import (
	"context"
	"database/sql"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/sudo-kraken/finances-tracker/server/internal/config"
	"github.com/sudo-kraken/finances-tracker/server/internal/oidc"
	"github.com/sudo-kraken/finances-tracker/server/internal/session"
	"github.com/sudo-kraken/finances-tracker/server/webui"
)

// Server holds the application dependencies.
type Server struct {
	cfg      *config.Config
	db       *sql.DB
	dialect  string
	sessions *session.Store
	oidc     *oidc.Client
	logger   *log.Logger
}

// New builds a Server.
func New(cfg *config.Config, database *sql.DB, dialect string, client *oidc.Client, logger *log.Logger) *Server {
	if logger == nil {
		logger = log.Default()
	}
	return &Server{
		cfg:      cfg,
		db:       database,
		dialect:  dialect,
		sessions: session.NewStore(cfg.SecretKey, cfg.SessionCookieSecure),
		oidc:     client,
		logger:   logger,
	}
}

// Handler builds the complete HTTP handler tree.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Health.
	mux.HandleFunc("GET /health", s.handleHealth)

	// Root redirect.
	mux.HandleFunc("GET /{$}", s.handleIndex)

	// SPA pages.
	mux.HandleFunc("GET /login", s.serveSPA)
	mux.HandleFunc("GET /register", s.serveSPA)
	mux.HandleFunc("GET /months", s.serveSPA)
	mux.HandleFunc("GET /months/{id}", s.serveSPA)
	mux.HandleFunc("GET /auth/oidc/settings", s.handleOidcSettingsPage)

	// Embedded static assets (no Cache-Control: no-store). The embedded FS
	// mirrors the URL layout (dist/assets/... under /assets/...), so no
	// StripPrefix: stripping it would make the FileServer look for the files
	// one directory too high.
	mux.Handle("GET /assets/", http.FileServer(http.FS(webui.Assets())))

	// Session/CSRF/me.
	mux.HandleFunc("GET /api/csrf", s.handleCSRF)
	mux.HandleFunc("GET /api/me", s.handleMe)

	// Authentication.
	mux.HandleFunc("POST /api/auth/login", s.handleLogin)
	mux.HandleFunc("POST /api/auth/register", s.handleRegister)
	mux.HandleFunc("POST /logout", s.handleLogout)
	mux.HandleFunc("POST /api/auth/logout", s.handleLogout)

	// Months.
	mux.HandleFunc("GET /api/months", s.handleMonthsList)
	mux.HandleFunc("POST /months", s.handleMonthCreate)
	mux.HandleFunc("GET /api/months/{id}", s.handleMonthDetails)
	mux.HandleFunc("POST /months/{id}", s.handleMonthDetailsPOST)
	mux.HandleFunc("POST /months/{id}/edit", s.handleMonthEdit)
	mux.HandleFunc("POST /months/{id}/delete", s.handleMonthDelete)
	mux.HandleFunc("POST /months/{id}/duplicate", s.handleMonthDuplicate)
	mux.HandleFunc("POST /months/{id}/accounts", s.handleAccountCreateInMonth)
	mux.HandleFunc("POST /months/{id}/bills", s.handleBillCreate)
	mux.HandleFunc("POST /months/{id}/incomes", s.handleIncomeCreate)
	mux.HandleFunc("GET /months/{id}/export.csv", s.handleExportMonth)

	// Accounts.
	mux.HandleFunc("POST /account/{id}/edit", s.handleAccountEdit)
	mux.HandleFunc("POST /account/{id}/delete", s.handleAccountDelete)
	mux.HandleFunc("POST /account/{id}/update_position", s.handleUpdatePosition)

	// Bills.
	mux.HandleFunc("POST /bill/{id}/edit", s.handleBillEdit)
	mux.HandleFunc("POST /bill/{id}/delete", s.handleBillDelete)

	// Incomes.
	mux.HandleFunc("POST /income/{id}/edit", s.handleIncomeEdit)
	mux.HandleFunc("POST /income/{id}/delete", s.handleIncomeDelete)

	// OIDC.
	mux.HandleFunc("GET /api/oidc/settings", s.handleOidcSettingsAPI)
	mux.HandleFunc("POST /auth/oidc/login", s.handleOidcLogin)
	mux.HandleFunc("POST /auth/oidc/link", s.handleOidcLink)
	mux.HandleFunc("POST /auth/oidc/disconnect", s.handleOidcDisconnect)
	mux.HandleFunc("GET /auth/oidc/callback", s.handleOidcCallback)

	// Fallbacks: unknown API paths → JSON 404; unknown GET paths → SPA
	// (client routing); other unknown paths → 404.
	mux.HandleFunc("GET /", s.handleFallback)
	mux.HandleFunc("POST /", s.handleUnknownMethodPath)
	mux.HandleFunc("/", s.handleUnknownMethodPath)

	return s.middleware(mux)
}

// middleware installs the session wrapper, CSRF enforcement, OIDC-only
// session enforcement and the security headers (in the Flask order:
// before_request CSRF, before_request OIDC-only, after_request headers).
func (s *Server) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Security headers on every response except embedded static assets
		// (set before the handler writes so they are always delivered).
		isAsset := strings.HasPrefix(r.URL.Path, "/assets/")
		if w.Header().Get("Content-Security-Policy") == "" {
			w.Header().Set("Content-Security-Policy", "base-uri 'self'; frame-ancestors 'none'; object-src 'none'")
		}
		if w.Header().Get("X-Content-Type-Options") == "" {
			w.Header().Set("X-Content-Type-Options", "nosniff")
		}
		if w.Header().Get("X-Frame-Options") == "" {
			w.Header().Set("X-Frame-Options", "DENY")
		}
		if w.Header().Get("Referrer-Policy") == "" {
			w.Header().Set("Referrer-Policy", "same-origin")
		}
		if !isAsset && w.Header().Get("Cache-Control") == "" {
			w.Header().Set("Cache-Control", "no-store")
		}

		sess := s.sessions.Load(r)
		r = r.WithContext(context.WithValue(r.Context(), session.ContextKey{}, sess))
		r = r.WithContext(context.WithValue(r.Context(), serverKey{}, s))

		// The session writer defers the Set-Cookie header until the handler
		// writes its response, so mid-handler session changes still land.
		sw := &sessionWriter{ResponseWriter: w, sess: sess, store: s.sessions}

		// CSRF (flask-wtf before_request runs first).
		if !safeMethod(r.Method) && !s.csrfTokenValid(r, sess) {
			s.jsonError(sw, http.StatusForbidden, csrfErrorMessage(r, sess))
			sw.flush()
			return
		}

		// OIDC-only session enforcement (app.py before_request).
		if s.cfg.OIDCOnly && sess.Authenticated() && sess.AuthMethod() != "oidc" {
			sess.Clear()
			sess.SetFlash("Sign in with "+s.oidcDisplayName()+" to continue.", "warning")
			http.Redirect(sw, r, "/login", http.StatusFound)
			sw.flush()
			return
		}

		next.ServeHTTP(sw, r)
		sw.flush()
	})
}

// sessionWriter defers saving the session until the response headers are
// written (or the handler returns).
type sessionWriter struct {
	http.ResponseWriter
	sess          *session.Session
	store         *session.Store
	headerWritten bool
}

func (w *sessionWriter) WriteHeader(code int) {
	if !w.headerWritten {
		w.headerWritten = true
		w.store.Save(w.ResponseWriter, w.sess)
		w.ResponseWriter.WriteHeader(code)
	}
}

func (w *sessionWriter) Write(data []byte) (int, error) {
	if !w.headerWritten {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(data)
}

// Flush saves the session when the handler never wrote a response.
func (w *sessionWriter) flush() {
	if !w.headerWritten {
		w.headerWritten = true
		w.store.Save(w.ResponseWriter, w.sess)
	}
}

// sessionFrom extracts the request session (guaranteed by the middleware).
func sessionFrom(r *http.Request) *session.Session {
	if sess := session.FromContext(r.Context()); sess != nil {
		return sess
	}
	panic("api: session middleware did not run")
}

// serverFrom extracts the Server stored by pathInt-style helpers.
func serverFrom(r *http.Request) *Server {
	if server, ok := r.Context().Value(serverKey{}).(*Server); ok {
		return server
	}
	// Fallback for the rare paths that need it before the middleware ran.
	return nil
}

type serverKey struct{}

func safeMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	default:
		return false
	}
}

// csrfTokenValid checks the X-CSRFToken header (or csrf_token form field for
// legacy form posts) against the session token.
func (s *Server) csrfTokenValid(r *http.Request, sess *session.Session) bool {
	token := r.Header.Get("X-CSRFToken")
	if token == "" {
		token = r.Header.Get("X-CSRF-Token")
	}
	if token == "" {
		token = r.PostFormValue("csrf_token")
	}
	if token == "" {
		return false
	}
	return token == sess.CSRToken()
}

func csrfErrorMessage(r *http.Request, sess *session.Session) string {
	token := r.Header.Get("X-CSRFToken")
	if token == "" {
		token = r.Header.Get("X-CSRF-Token")
	}
	if token == "" {
		token = r.PostFormValue("csrf_token")
	}
	if token == "" {
		return "The CSRF token is missing."
	}
	return "The CSRF token is invalid."
}

// handleIndex is GET / → 302 to /months (authenticated) or /login.
func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if sessionFrom(r).Authenticated() {
		http.Redirect(w, r, "/months", http.StatusFound)
		return
	}
	http.Redirect(w, r, "/login", http.StatusFound)
}

// handleFallback serves the SPA shell for unknown GET paths (client-side
// routing) and JSON 404 for unknown /api paths.
func (s *Server) handleFallback(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		s.jsonError(w, http.StatusNotFound, msgNotFound)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/assets/") {
		// The asset file server already handles missing files.
		http.NotFound(w, r)
		return
	}
	s.serveSPA(w, r)
}

func (s *Server) handleUnknownMethodPath(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		s.jsonError(w, http.StatusNotFound, msgNotFound)
		return
	}
	s.jsonError(w, http.StatusNotFound, msgNotFound)
}

// serveSPA serves the embedded SPA shell for page GETs (the React app
// handles client-side routing and unauthenticated redirects).
func (s *Server) serveSPA(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(webui.IndexHTML())
}

// handleHealth ports the /health view: JSON ping with status code.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if err := s.db.PingContext(ctx); err != nil {
		// Python also executes SELECT 1; a ping is the equivalent check.
		s.logger.Printf("Database health check failed: %v", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unhealthy"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "healthy"})
}
