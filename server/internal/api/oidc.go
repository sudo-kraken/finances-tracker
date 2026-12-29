package api

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"net/http"
	"time"

	"github.com/sudo-kraken/finances-tracker/server/internal/auth"
	"github.com/sudo-kraken/finances-tracker/server/internal/models"
	"github.com/sudo-kraken/finances-tracker/server/internal/oidc"
	"github.com/sudo-kraken/finances-tracker/server/internal/session"
)

// oidcEnabled reports whether the optional OIDC client is configured
// (_require_enabled: abort(404) when disabled).
func (s *Server) oidcEnabled() bool { return s.oidc != nil }

// handleOidcSettingsPage is GET /auth/oidc/settings: serves the SPA when
// OIDC is enabled, 404 otherwise (like the Python blueprint).
func (s *Server) handleOidcSettingsPage(w http.ResponseWriter, r *http.Request) {
	if !s.oidcEnabled() {
		s.jsonError(w, http.StatusNotFound, msgNotFound)
		return
	}
	s.serveSPA(w, r)
}

// handleOidcSettingsAPI is GET /api/oidc/settings.
func (s *Server) handleOidcSettingsAPI(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r)
	if !s.oidcEnabled() {
		s.jsonError(w, http.StatusNotFound, msgNotFound)
		return
	}
	if !sess.Authenticated() {
		s.jsonError(w, http.StatusUnauthorized, msgNotALogin)
		return
	}

	identity, err := s.identityForUser(r.Context(), sess.UserID())
	if err != nil {
		s.internalError(w, err)
		return
	}
	payload := map[string]any{
		"connected":     identity != nil,
		"identity":      nil,
		"canDisconnect": !s.cfg.OIDCOnly && s.recentLocalAuthentication(r),
		"oidcOnly":      s.cfg.OIDCOnly,
		"displayName":   s.oidc.DisplayName,
	}
	if identity != nil {
		payload["identity"] = map[string]any{
			"email":       nullStringValue(identity.Email),
			"issuer":      identity.Issuer,
			"lastLoginAt": models.FormatISO(identity.LastLoginAt.Time),
		}
	}
	writeJSON(w, http.StatusOK, payload)
}

func nullStringValue(value models.NullString) any {
	if !value.Valid {
		return nil
	}
	return value.String
}

func (s *Server) identityForUser(ctx context.Context, userID int64) (*models.OidcIdentity, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, user_id, issuer, subject, email, created_at, last_login_at
		FROM oidc_identity
		WHERE user_id = ? AND issuer = ?
		LIMIT 1`, userID, s.oidc.IssuerURL)
	return scanOidcIdentity(row)
}

func (s *Server) identityByIssuerSubject(ctx context.Context, issuer, subject string) (*models.OidcIdentity, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, user_id, issuer, subject, email, created_at, last_login_at
		FROM oidc_identity
		WHERE issuer = ? AND subject = ?
		LIMIT 1`, issuer, subject)
	return scanOidcIdentity(row)
}

func scanOidcIdentity(row rowScanner) (*models.OidcIdentity, error) {
	var identity models.OidcIdentity
	var email sql.NullString
	var createdAt sql.NullString
	var lastLoginAt sql.NullString
	if err := row.Scan(&identity.ID, &identity.UserID, &identity.Issuer, &identity.Subject,
		&email, &createdAt, &lastLoginAt); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	if email.Valid {
		identity.Email = models.NullString{String: email.String, Valid: true}
	}
	if createdAt.Valid {
		if t, ok := models.ParseNaiveUTC(createdAt.String); ok {
			identity.CreatedAt = models.NullTime{Time: t, Valid: true}
		}
	}
	if lastLoginAt.Valid {
		if t, ok := models.ParseNaiveUTC(lastLoginAt.String); ok {
			identity.LastLoginAt = models.NullTime{Time: t, Valid: true}
		}
	}
	return &identity, nil
}

// startAuthorizationRedirect ports _authorization_redirect: store the flow
// state in the session, redirect to the provider. On provider/discovery
// failure the flow state is popped and the user is flashed + redirected.
func (s *Server) startAuthorizationRedirect(w http.ResponseWriter, r *http.Request, action string, userID int64) {
	sess := sessionFrom(r)
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	discovery, err := s.oidc.Discover(ctx)
	if err != nil {
		sess.PopFlow()
		s.logger.Printf("OIDC authorization could not start (%T)", err)
		if s.cfg.OIDCOnly {
			sess.SetFlash("Could not contact the identity provider. Please try again later.", "error")
		} else {
			sess.SetFlash("Could not contact the identity provider. Local password sign-in is still available.", "error")
		}
		if wantsJSON(r) {
			s.jsonError(w, http.StatusBadGateway, sess.Data().Flash.Message)
			return
		}
		destination := "/login"
		if sess.Authenticated() {
			destination = "/auth/oidc/settings"
		}
		http.Redirect(w, r, destination, http.StatusFound)
		s.sessions.Save(w, sess)
		return
	}

	flow := &session.Flow{
		Action:       action,
		UserID:       userID,
		HasUserID:    action == "link",
		State:        oidc.TokenURLSafe(32),
		Nonce:        oidc.TokenURLSafe(32),
		CodeVerifier: oidc.NewCodeVerifier(),
	}
	sess.SetFlow(flow)

	prompt := ""
	if action == "link" {
		prompt = "login"
	}
	authorizeURL := s.oidc.AuthorizeURL(discovery, flow.State, flow.Nonce, flow.CodeVerifier, prompt)
	if wantsJSON(r) {
		// The SPA cannot follow this redirect with fetch: the provider is
		// cross-origin and would fail CORS before the browser navigates.
		// Hand the authorize URL back and let the SPA navigate itself.
		writeJSON(w, http.StatusOK, map[string]any{"redirect": authorizeURL})
		s.sessions.Save(w, sess)
		return
	}
	http.Redirect(w, r, authorizeURL, http.StatusFound)
	s.sessions.Save(w, sess)
}

// handleOidcLogin is POST /auth/oidc/login.
func (s *Server) handleOidcLogin(w http.ResponseWriter, r *http.Request) {
	if !s.oidcEnabled() {
		s.jsonError(w, http.StatusNotFound, msgNotFound)
		return
	}
	sess := sessionFrom(r)
	if sess.Authenticated() {
		if wantsJSON(r) {
			writeJSON(w, http.StatusOK, map[string]any{"redirect": "/months"})
			return
		}
		http.Redirect(w, r, "/months", http.StatusFound)
		return
	}
	s.startAuthorizationRedirect(w, r, "login", 0)
}

// handleOidcLink is POST /auth/oidc/link.
func (s *Server) handleOidcLink(w http.ResponseWriter, r *http.Request) {
	if !s.oidcEnabled() {
		s.jsonError(w, http.StatusNotFound, msgNotFound)
		return
	}
	sess := sessionFrom(r)
	if !sess.Authenticated() {
		s.jsonError(w, http.StatusUnauthorized, msgNotALogin)
		return
	}
	if s.cfg.OIDCOnly {
		sess.SetFlash("Account linking is disabled while OIDC-only login is enabled.", "warning")
		s.oidcGuardResponse(w, r, sess, http.StatusForbidden)
		return
	}
	if !s.recentLocalAuthentication(r) {
		sess.SetFlash("Sign out and sign in with your password again before connecting an identity provider.", "warning")
		s.oidcGuardResponse(w, r, sess, http.StatusForbidden)
		return
	}

	existing, err := s.identityForUser(r.Context(), sess.UserID())
	if err != nil {
		s.internalError(w, err)
		return
	}
	if existing != nil {
		sess.SetFlash(s.oidc.DisplayName+" is already connected.", "message")
		s.oidcGuardResponse(w, r, sess, http.StatusConflict)
		return
	}
	s.startAuthorizationRedirect(w, r, "link", sess.UserID())
}

// oidcGuardResponse answers guard failures: JSON for SPA callers, a
// redirect to the settings page for browser navigation.
func (s *Server) oidcGuardResponse(w http.ResponseWriter, r *http.Request, sess *session.Session, status int) {
	if wantsJSON(r) {
		writeJSON(w, status, map[string]any{"ok": true, "message": sess.Data().Flash.Message})
		return
	}
	http.Redirect(w, r, "/auth/oidc/settings", http.StatusFound)
	s.sessions.Save(w, sess)
}

// handleOidcDisconnect is POST /auth/oidc/disconnect.
func (s *Server) handleOidcDisconnect(w http.ResponseWriter, r *http.Request) {
	if !s.oidcEnabled() {
		s.jsonError(w, http.StatusNotFound, msgNotFound)
		return
	}
	sess := sessionFrom(r)
	if !sess.Authenticated() {
		s.jsonError(w, http.StatusUnauthorized, msgNotALogin)
		return
	}
	if s.cfg.OIDCOnly {
		sess.SetFlash(s.oidc.DisplayName+" cannot be disconnected while OIDC-only login is enabled.", "warning")
		s.oidcGuardResponse(w, r, sess, http.StatusForbidden)
		return
	}
	if !s.recentLocalAuthentication(r) {
		sess.SetFlash("Sign in with your local password again before disconnecting "+s.oidc.DisplayName+".", "warning")
		s.oidcGuardResponse(w, r, sess, http.StatusForbidden)
		return
	}

	identity, err := s.identityForUser(r.Context(), sess.UserID())
	if err != nil {
		s.internalError(w, err)
		return
	}
	if identity == nil {
		sess.SetFlash("No identity provider is connected to this account.", "message")
		s.oidcGuardResponse(w, r, sess, http.StatusConflict)
		return
	}

	if _, err := s.db.ExecContext(r.Context(),
		"DELETE FROM oidc_identity WHERE id = ?", identity.ID); err != nil {
		s.internalError(w, err)
		return
	}
	sess.SetFlash(s.oidc.DisplayName+" disconnected.", "success")
	s.oidcGuardResponse(w, r, sess, http.StatusOK)
}

// handleOidcCallback is GET /auth/oidc/callback: port of oidc.callback.
func (s *Server) handleOidcCallback(w http.ResponseWriter, r *http.Request) {
	if !s.oidcEnabled() {
		s.jsonError(w, http.StatusNotFound, msgNotFound)
		return
	}
	sess := sessionFrom(r)

	flow := sess.PopFlow()
	if flow == nil || (flow.Action != "login" && flow.Action != "link") {
		s.oidcAuthenticationFailed(w, r, "The sign-in request expired. Please try again.", nil)
		return
	}
	if flow.Action == "link" && s.cfg.OIDCOnly {
		s.oidcAuthenticationFailed(w, r, "Account linking is disabled while OIDC-only login is enabled.", flow)
		return
	}

	// Authlib verifies the state parameter against the flow state.
	if r.URL.Query().Get("state") != flow.State {
		s.logger.Printf("OIDC callback failed (MismatchingStateError)")
		s.oidcAuthenticationFailed(w, r, "Identity provider sign-in failed. Please try again.", flow)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	discovery, err := s.oidc.Discover(ctx)
	if err != nil {
		s.logger.Printf("OIDC callback failed (%T)", err)
		s.oidcAuthenticationFailed(w, r, "Identity provider sign-in failed. Please try again.", flow)
		return
	}
	token, err := s.oidc.ExchangeToken(ctx, discovery, r.URL.Query().Get("code"), flow.CodeVerifier)
	if err != nil {
		s.logger.Printf("OIDC callback failed (%T)", err)
		s.oidcAuthenticationFailed(w, r, "Identity provider sign-in failed. Please try again.", flow)
		return
	}
	claims, err := s.oidc.FetchUserinfo(ctx, discovery, token)
	if err != nil {
		s.logger.Printf("OIDC callback failed (%T)", err)
		s.oidcAuthenticationFailed(w, r, "Identity provider sign-in failed. Please try again.", flow)
		return
	}

	identity := s.oidc.ValidateIdentity(claims)
	if identity == nil {
		s.oidcAuthenticationFailed(w, r, "Identity provider sign-in failed. Please try again.", flow)
		return
	}

	if flow.Action == "link" {
		s.completeLink(w, r, flow, identity)
		return
	}
	s.completeLogin(w, r, identity, claims)
}

// oidcAuthenticationFailed is _authentication_failed: flash + redirect to
// the settings page when a link flow was under way, otherwise to /login.
func (s *Server) oidcAuthenticationFailed(w http.ResponseWriter, r *http.Request, message string, flow *session.Flow) {
	sess := sessionFrom(r)
	sess.SetFlash(message, "error")
	if flow != nil && flow.Action == "link" && sess.Authenticated() {
		http.Redirect(w, r, "/auth/oidc/settings", http.StatusFound)
	} else {
		http.Redirect(w, r, "/login", http.StatusFound)
	}
	s.sessions.Save(w, sess)
}

// completeLink is _complete_link.
func (s *Server) completeLink(w http.ResponseWriter, r *http.Request, flow *session.Flow, identity *oidc.ValidatedIdentity) {
	sess := sessionFrom(r)
	if s.cfg.OIDCOnly {
		s.oidcAuthenticationFailed(w, r, "Account linking is disabled while OIDC-only login is enabled.", flow)
		return
	}
	if !sess.Authenticated() || !flow.HasUserID || sess.UserID() != flow.UserID || !s.recentLocalAuthentication(r) {
		s.oidcAuthenticationFailed(w, r, "The account-linking request expired. Please sign in again.", flow)
		return
	}

	claimed, err := s.identityByIssuerSubject(r.Context(), identity.Issuer, identity.Subject)
	if err != nil {
		s.internalError(w, err)
		return
	}
	if claimed != nil {
		if claimed.UserID != sess.UserID() {
			s.oidcAuthenticationFailed(w, r, "That identity cannot be connected to this account.", flow)
			return
		}
		if identity.HasEmail {
			if _, err := s.db.ExecContext(r.Context(),
				"UPDATE oidc_identity SET email = ? WHERE id = ?", identity.Email, claimed.ID); err != nil {
				s.internalError(w, err)
				return
			}
		}
		sess.SetFlash(s.oidc.DisplayName+" is already connected.", "success")
		http.Redirect(w, r, "/auth/oidc/settings", http.StatusFound)
		s.sessions.Save(w, sess)
		return
	}

	currentProvider, err := s.identityForUser(r.Context(), sess.UserID())
	if err != nil {
		s.internalError(w, err)
		return
	}
	if currentProvider != nil {
		s.oidcAuthenticationFailed(w, r, "This account already has an identity provider connection.", flow)
		return
	}

	_, err = s.db.ExecContext(r.Context(), `
		INSERT INTO oidc_identity (user_id, issuer, subject, email, created_at)
		VALUES (?, ?, ?, ?, ?)`,
		sess.UserID(), identity.Issuer, identity.Subject, identity.Email,
		models.NaiveUTC(models.NaiveUTCNow()))
	if err != nil {
		if s.isUniqueViolation(err) {
			s.oidcAuthenticationFailed(w, r, "That identity cannot be connected to this account.", flow)
			return
		}
		s.internalError(w, err)
		return
	}

	sess.SetFlash(s.oidc.DisplayName+" connected successfully.", "success")
	http.Redirect(w, r, "/auth/oidc/settings", http.StatusFound)
	s.sessions.Save(w, sess)
}

// completeLogin is _complete_login + _provision_user.
func (s *Server) completeLogin(w http.ResponseWriter, r *http.Request, identity *oidc.ValidatedIdentity, claims map[string]any) {
	sess := sessionFrom(r)

	existing, err := s.identityByIssuerSubject(r.Context(), identity.Issuer, identity.Subject)
	if err != nil {
		s.internalError(w, err)
		return
	}
	if existing != nil {
		if identity.HasEmail {
			if _, err := s.db.ExecContext(r.Context(),
				"UPDATE oidc_identity SET email = ?, last_login_at = ? WHERE id = ?",
				identity.Email, models.NaiveUTC(models.NaiveUTCNow()),
				existing.ID); err != nil {
				s.internalError(w, err)
				return
			}
		} else if _, err := s.db.ExecContext(r.Context(),
			"UPDATE oidc_identity SET last_login_at = ? WHERE id = ?",
			models.NaiveUTC(models.NaiveUTCNow()), existing.ID); err != nil {
			s.internalError(w, err)
			return
		}
		user, err := s.userByID(r.Context(), existing.UserID)
		if err != nil {
			s.internalError(w, err)
			return
		}
		if user == nil {
			s.oidcAuthenticationFailed(w, r, "Identity provider sign-in failed. Please try again.", nil)
			return
		}
		s.logInWithOIDC(w, r, user)
		return
	}

	if !s.oidc.AutoProvision {
		if s.cfg.OIDCOnly {
			sess.SetFlash(
				"No linked account was found. Ask the administrator to temporarily disable OIDC-only mode "+
					"to link the existing account, or enable OIDC auto-provisioning.", "warning")
		} else {
			sess.SetFlash(
				"No linked account was found. Sign in with your password, then connect the identity provider from Account.",
				"warning")
		}
		http.Redirect(w, r, "/login", http.StatusFound)
		s.sessions.Save(w, sess)
		return
	}

	s.provisionUser(w, r, identity, claims)
}

// provisionUser is _provision_user.
func (s *Server) provisionUser(w http.ResponseWriter, r *http.Request, identity *oidc.ValidatedIdentity, claims map[string]any) {
	sess := sessionFrom(r)
	ctx := r.Context()

	if preferred, _ := claims["preferred_username"].(string); preferred != "" && strip(preferred) != "" {
		matching, err := s.userByNameInsensitive(ctx, strip(preferred))
		if err != nil {
			s.internalError(w, err)
			return
		}
		if matching != nil && !models.IsLegacyOwner(matching.Username, matching.PasswordHash) {
			if s.cfg.OIDCOnly {
				sess.SetFlash(
					"A local account with that username already exists. Ask the administrator to resolve the account link.",
					"warning")
			} else {
				sess.SetFlash(
					"A local account with that username already exists. Sign in with its password and connect the identity provider.",
					"warning")
			}
			http.Redirect(w, r, "/login", http.StatusFound)
			s.sessions.Save(w, sess)
			return
		}
	}

	username, err := s.provisionedUsername(ctx, identity.Issuer, identity.Subject, claims)
	if err != nil {
		s.oidcAuthenticationFailed(w, r, "The account could not be created. Please try again.", nil)
		return
	}

	if !s.ensureRegistrationGate(ctx) {
		s.oidcAuthenticationFailed(w, r, "The account could not be created. Please try again.", nil)
		return
	}

	// Random unusable password (secrets.token_urlsafe(64)) in Werkzeug
	// format so a rolled-back Python deployment can still read the row.
	randomPassword := oidc.TokenURLSafe(64)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.internalError(w, err)
		return
	}
	defer tx.Rollback()

	now := models.NaiveUTCNow().Format("2006-01-02 15:04:05.000000")
	var userID int64
	if s.dialect == "postgresql" {
		err = tx.QueryRowContext(ctx, `INSERT INTO "user" (username, password_hash) VALUES (?, ?) RETURNING id`,
			username, auth.GeneratePasswordHash(randomPassword)).Scan(&userID)
	} else {
		var result sql.Result
		result, err = tx.ExecContext(ctx, `INSERT INTO "user" (username, password_hash) VALUES (?, ?)`,
			username, auth.GeneratePasswordHash(randomPassword))
		if err == nil {
			userID, err = result.LastInsertId()
		}
	}
	if err != nil {
		if s.isUniqueViolation(err) {
			s.provisionRaceLogin(w, r, identity)
			return
		}
		s.internalError(w, err)
		return
	}

	// Legacy data-owner transfer on provision.
	var legacyID int64
	legacyErr := tx.QueryRowContext(ctx,
		`SELECT id FROM "user" WHERE username = ? AND password_hash = ? LIMIT 1`,
		models.LegacyOwnerUsername, models.LegacyOwnerPasswordHash).Scan(&legacyID)
	if legacyErr != nil && legacyErr != sql.ErrNoRows {
		s.internalError(w, legacyErr)
		return
	}
	if legacyErr == nil {
		if _, err := tx.ExecContext(ctx, "UPDATE month SET user_id = ? WHERE user_id = ?", userID, legacyID); err != nil {
			s.internalError(w, err)
			return
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM "user" WHERE id = ?`, legacyID); err != nil {
			s.internalError(w, err)
			return
		}
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO oidc_identity (user_id, issuer, subject, email, created_at, last_login_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		userID, identity.Issuer, identity.Subject, identity.Email, now, now); err != nil {
		if s.isUniqueViolation(err) {
			// The owning transaction is aborted on PostgreSQL; retry the
			// winner lookup on a fresh connection.
			s.provisionRaceLogin(w, r, identity)
			return
		}
		s.internalError(w, err)
		return
	}

	if err := tx.Commit(); err != nil {
		if s.isUniqueViolation(err) {
			s.provisionRaceLogin(w, r, identity)
			return
		}
		s.internalError(w, err)
		return
	}

	user := &models.User{ID: userID, Username: username}
	sess.SetFlash("Account created from the identity provider.", "success")
	s.logInWithOIDC(w, r, user)
}

// provisionRaceLogin handles the IntegrityError race: the winning identity
// already exists, so sign in as that user.
func (s *Server) provisionRaceLogin(w http.ResponseWriter, r *http.Request, identity *oidc.ValidatedIdentity) {
	winner, err := s.identityByIssuerSubject(r.Context(), identity.Issuer, identity.Subject)
	if err != nil {
		s.internalError(w, err)
		return
	}
	if winner != nil {
		user, err := s.userByID(r.Context(), winner.UserID)
		if err != nil {
			s.internalError(w, err)
			return
		}
		if user != nil {
			s.logInWithOIDC(w, r, user)
			return
		}
	}
	s.oidcAuthenticationFailed(w, r, "The account could not be created. Please try again.", nil)
}

// provisionedUsername is _provisioned_username: sanitize
// preferred_username/name to [A-Za-z0-9_.-], fallback "oidc-user", append
// "-" + first 12 hex of sha256(issuer + "\0" + subject); on collision,
// "-2", "-3"… suffixes; at most 64 characters.
func (s *Server) provisionedUsername(ctx context.Context, issuer, subject string, claims map[string]any) (string, error) {
	rawName, _ := claims["preferred_username"].(string)
	if strip(rawName) == "" {
		rawName, _ = claims["name"].(string)
	}
	if strip(rawName) == "" {
		rawName = "oidc-user"
	}

	base := sanitizeUsername(strip(rawName))
	if base == "" || !isAlnumRune(firstRune(base)) {
		base = "oidc-user"
	}
	digest := sha256.Sum256([]byte(issuer + "\x00" + subject))
	hexDigest := hex.EncodeToString(digest[:])[:12]

	baseRunes := []rune(base)
	maxBase := 64 - len(hexDigest) - 1
	if len(baseRunes) > maxBase {
		baseRunes = baseRunes[:maxBase]
	}
	base = string(baseRunes)
	candidate := base + "-" + hexDigest

	taken, err := s.usernameTaken(ctx, candidate)
	if err != nil {
		return "", err
	}
	if !taken {
		return candidate, nil
	}

	for suffix := 2; suffix < 100; suffix++ {
		suffixText := "-" + intToString(suffix)
		alternateRunes := []rune(candidate)
		maxLen := 64 - len(suffixText)
		if len(alternateRunes) > maxLen {
			alternateRunes = alternateRunes[:maxLen]
		}
		alternate := string(alternateRunes) + suffixText
		taken, err := s.usernameTaken(ctx, alternate)
		if err != nil {
			return "", err
		}
		if !taken {
			return alternate, nil
		}
	}
	return "", &usernameAllocationError{}
}

type usernameAllocationError struct{}

func (e *usernameAllocationError) Error() string { return "could not allocate an OIDC username" }

func (s *Server) usernameTaken(ctx context.Context, username string) (bool, error) {
	var count int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM "user" WHERE lower(username) = lower(?)`, username,
	).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

func sanitizeUsername(value string) string {
	var builder []rune
	lastDash := false
	for _, r := range value {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') ||
			r == '_' || r == '.' || r == '-' {
			builder = append(builder, r)
			lastDash = false
		} else if !lastDash {
			builder = append(builder, '-')
			lastDash = true
		}
	}
	// re.sub replaces each run with one '-', so collapse is handled above;
	// Python then strips "._-" from both ends.
	return stringsTrim(builder)
}

func stringsTrim(runes []rune) string {
	start, end := 0, len(runes)
	isCut := func(r rune) bool {
		return r == '.' || r == '_' || r == '-'
	}
	for start < end && isCut(runes[start]) {
		start++
	}
	for end > start && isCut(runes[end-1]) {
		end--
	}
	return string(runes[start:end])
}

func firstRune(value string) rune {
	for _, r := range value {
		return r
	}
	return 0
}

func isAlnumRune(r rune) bool {
	return (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
}

// ensureRegistrationGate is _ensure_registration_gate: claim the row when
// missing; a concurrent claim keeps provisioning allowed.
func (s *Server) ensureRegistrationGate(ctx context.Context) bool {
	var count int
	if err := s.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM registration_gate WHERE id = 1").Scan(&count); err != nil {
		return false
	}
	if count > 0 {
		return true
	}
	_, err := s.db.ExecContext(ctx,
		"INSERT INTO registration_gate (id, claimed_at) VALUES (1, ?)",
		models.NaiveUTCNow().Format("2006-01-02 15:04:05.000000"))
	if err != nil {
		// Another request claimed the gate; OIDC provisioning remains allowed.
		if err2 := s.db.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM registration_gate WHERE id = 1").Scan(&count); err2 != nil {
			return false
		}
		return count > 0
	}
	return true
}

// logInWithOIDC is _log_in: session.clear() then set user_id and
// auth_method="oidc".
func (s *Server) logInWithOIDC(w http.ResponseWriter, r *http.Request, user *models.User) {
	sess := sessionFrom(r)
	sess.StartLogin(user.ID, "oidc", 0)
	sess.SetFlash("Signed in with "+s.oidc.DisplayName+".", "success")
	http.Redirect(w, r, "/months", http.StatusFound)
	s.sessions.Save(w, sess)
}
