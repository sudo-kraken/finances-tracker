package api

import (
	"context"
	"database/sql"
	"net/http"
	"regexp"
	"time"

	"github.com/sudo-kraken/finances-tracker/server/internal/auth"
	"github.com/sudo-kraken/finances-tracker/server/internal/models"
	"github.com/sudo-kraken/finances-tracker/server/internal/oidc"
)

var usernameRegexp = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

// oidcDisplayName returns the (already normalized) display name.
func (s *Server) oidcDisplayName() string {
	if s.oidc == nil {
		return oidc.DisplayName("")
	}
	return s.oidc.DisplayName
}

// registrationOpen is _registration_open: OIDC_ONLY → closed;
// ALLOW_REGISTRATION → open; gate row → closed; otherwise open only when
// every user is the legacy owner.
func (s *Server) registrationOpen(ctx context.Context) bool {
	if s.cfg.OIDCOnly {
		return false
	}
	if s.cfg.AllowRegistration {
		return true
	}
	var gateCount int
	if err := s.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM registration_gate WHERE id = 1").Scan(&gateCount); err != nil {
		return false
	}
	if gateCount > 0 {
		return false
	}
	rows, err := s.db.QueryContext(ctx, `SELECT username, password_hash FROM "user"`)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var username, passwordHash string
		if err := rows.Scan(&username, &passwordHash); err != nil {
			return false
		}
		if !models.IsLegacyOwner(username, passwordHash) {
			return false
		}
	}
	return rows.Err() == nil
}

// handleCSRF is GET /api/csrf: creates the session and returns the token.
func (s *Server) handleCSRF(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r)
	writeJSON(w, http.StatusOK, map[string]string{"csrfToken": sess.CSRToken()})
}

// handleMe is GET /api/me: session state + boot payload for the SPA.
func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r)
	payload := map[string]any{
		"authenticated": false,
		"userId":        nil,
		"username":      nil,
		"csrfToken":     sess.CSRToken(),
		"oidc": map[string]any{
			"enabled":     s.oidc != nil,
			"only":        s.cfg.OIDCOnly,
			"displayName": s.oidcDisplayName(),
		},
		"registrationOpen":  s.registrationOpen(r.Context()),
		"localLoginEnabled": !s.cfg.OIDCOnly,
	}
	if sess.Authenticated() {
		user, err := s.userByID(r.Context(), sess.UserID())
		if err == nil && user != nil {
			payload["authenticated"] = true
			payload["userId"] = user.ID
			payload["username"] = user.Username
		} else if err == nil {
			// Stale session (user deleted): treat as anonymous.
			sess.Clear()
		}
	}
	if flash := sess.PopFlash(); flash != nil {
		payload["flash"] = flash
	}
	writeJSON(w, http.StatusOK, payload)
}

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// handleLogin is POST /api/auth/login.
func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if s.cfg.OIDCOnly {
		s.jsonError(w, http.StatusForbidden,
			"Username and password sign-in is disabled. Use "+s.oidcDisplayName()+".")
		return
	}
	var body loginRequest
	if err := decodeJSON(r, &body); err != nil {
		s.jsonError(w, http.StatusBadRequest, msgInvalidJSON)
		return
	}

	fe := fieldErrors{}
	username, _ := validateLoginUsername(&fe, body.Username)
	if strip(body.Password) == "" {
		fe.add("password", msgRequired)
	}
	if !fe.empty() {
		s.jsonFieldError(w, http.StatusBadRequest, "Validation failed.", fe)
		return
	}

	user, err := s.userByNameInsensitive(r.Context(), username)
	if err != nil {
		s.internalError(w, err)
		return
	}
	if user == nil || !auth.CheckPasswordHash(user.PasswordHash, body.Password) {
		s.jsonError(w, http.StatusUnauthorized, "Invalid username or password.")
		return
	}

	sess := sessionFrom(r)
	sess.StartLogin(user.ID, "password", time.Now().Unix())
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// validateLoginUsername applies the LoginForm chain (strip, DataRequired,
// Length(max=64)), stopping at the first failure per field like WTForms.
func validateLoginUsername(fe *fieldErrors, raw string) (string, bool) {
	value := strip(raw)
	if value == "" {
		fe.add("username", msgRequired)
		return "", false
	}
	if runeLen(value) > 64 {
		fe.add("username", lengthMaxMessage(64))
		return "", false
	}
	return value, true
}

type registerRequest struct {
	Username        string `json:"username"`
	Password        string `json:"password"`
	ConfirmPassword string `json:"confirmPassword"`
}

// handleRegister is POST /api/auth/register.
func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	if s.cfg.OIDCOnly {
		s.jsonError(w, http.StatusForbidden,
			"Username and password registration is disabled. Use "+s.oidcDisplayName()+".")
		return
	}
	if !s.registrationOpen(r.Context()) {
		s.jsonError(w, http.StatusForbidden, "Registration is disabled. Ask the administrator to create an account.")
		return
	}

	var body registerRequest
	if err := decodeJSON(r, &body); err != nil {
		s.jsonError(w, http.StatusBadRequest, msgInvalidJSON)
		return
	}

	fe := fieldErrors{}
	username, usernameOK := validateRegistrationUsername(&fe, body.Username)

	// PasswordField: DataRequired, Length(min=12, max=128) — no strip filter.
	if body.Password == "" {
		fe.add("password", msgRequired)
	} else if length := runeLen(body.Password); length < 12 || length > 128 {
		fe.add("password", lengthBetweenMessage(12, 128))
	}

	// confirm_password: DataRequired, EqualTo("password") — stops at the
	// first failure like WTForms.
	if body.ConfirmPassword == "" {
		fe.add("confirm_password", msgRequired)
	} else if body.ConfirmPassword != body.Password {
		fe.add("confirm_password", msgEqualToConfirm)
	}

	if !fe.empty() {
		s.jsonFieldError(w, http.StatusBadRequest, "Validation failed.", fe)
		return
	}
	_ = usernameOK

	existing, err := s.userByNameInsensitive(r.Context(), username)
	if err != nil {
		s.internalError(w, err)
		return
	}
	if existing != nil {
		s.jsonError(w, http.StatusConflict, "Username already taken.")
		return
	}

	if !s.cfg.AllowRegistration && !s.claimFirstRegistration(r.Context()) {
		s.jsonError(w, http.StatusForbidden, "Registration is disabled. Ask the administrator to create an account.")
		return
	}

	if _, err := s.createUserWithLegacyClaim(r.Context(), username, body.Password); err != nil {
		if s.isUniqueViolation(err) {
			s.jsonError(w, http.StatusConflict, "Username already taken.")
			return
		}
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// validateRegistrationUsername applies the RegistrationForm chain (strip,
// DataRequired, Length(3..64), Regexp), stopping at the first failure.
func validateRegistrationUsername(fe *fieldErrors, raw string) (string, bool) {
	value := strip(raw)
	if value == "" {
		fe.add("username", msgRequired)
		return "", false
	}
	if length := runeLen(value); length < 3 || length > 64 {
		fe.add("username", lengthBetweenMessage(3, 64))
		return "", false
	}
	if !usernameRegexp.MatchString(value) {
		fe.add("username", msgRegexpUsername)
		return "", false
	}
	return value, true
}

// claimFirstRegistration is _claim_first_registration: atomically insert the
// registration_gate row (unique PK race loses gracefully).
func (s *Server) claimFirstRegistration(ctx context.Context) bool {
	_, err := s.db.ExecContext(ctx,
		"INSERT INTO registration_gate (id, claimed_at) VALUES (1, ?)",
		models.NaiveUTCNow().Format("2006-01-02 15:04:05.000000"))
	if err != nil {
		// Another request claimed the gate.
		return false
	}
	return true
}

// createUserWithLegacyClaim inserts a user and, when the legacy data owner
// exists, reassigns its months to the new user and deletes the owner
// (identical to routes.register and oidc._provision_user).
func (s *Server) createUserWithLegacyClaim(ctx context.Context, username, password string) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	var userID int64
	if s.dialect == "postgresql" {
		err = tx.QueryRowContext(ctx,
			`INSERT INTO "user" (username, password_hash) VALUES (?, ?) RETURNING id`,
			username, auth.GeneratePasswordHash(password)).Scan(&userID)
		if err != nil {
			return 0, err
		}
	} else {
		res, err := tx.ExecContext(ctx, `INSERT INTO "user" (username, password_hash) VALUES (?, ?)`,
			username, auth.GeneratePasswordHash(password))
		if err != nil {
			return 0, err
		}
		userID, err = res.LastInsertId()
		if err != nil {
			return 0, err
		}
	}

	if err := transferLegacyOwnership(ctx, tx, userID); err != nil {
		return 0, err
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return userID, nil
}

// transferLegacyOwnership reassigns the legacy owner's months and deletes
// the owner. Shared by registration and OIDC provisioning.
func transferLegacyOwnership(ctx context.Context, tx *sql.Tx, newUserID int64) error {
	var legacyID int64
	err := tx.QueryRowContext(ctx,
		`SELECT id FROM "user" WHERE username = ? AND password_hash = ? LIMIT 1`,
		models.LegacyOwnerUsername, models.LegacyOwnerPasswordHash,
	).Scan(&legacyID)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil
		}
		return err
	}
	if _, err := tx.ExecContext(ctx,
		"UPDATE month SET user_id = ? WHERE user_id = ?", newUserID, legacyID,
	); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM "user" WHERE id = ?`, legacyID); err != nil {
		return err
	}
	return nil
}

func (s *Server) internalError(w http.ResponseWriter, err error) {
	s.logger.Printf("internal error: %v", err)
	s.jsonError(w, http.StatusInternalServerError, "Internal server error.")
}

// recentLocalAuthentication is oidc._recent_local_authentication: password
// auth within the 15-minute window (and never in OIDC-only mode).
func (s *Server) recentLocalAuthentication(r *http.Request) bool {
	if s.cfg.OIDCOnly {
		return false
	}
	sess := sessionFrom(r)
	if sess.AuthMethod() != "password" {
		return false
	}
	authenticatedAt := sess.LocalAuthenticatedAt()
	if authenticatedAt <= 0 {
		return false
	}
	now := time.Now().Unix()
	return 0 <= now-authenticatedAt && now-authenticatedAt <= oidc.LinkWindowSeconds
}

// handleLogout is POST /logout (and POST /api/auth/logout): clears the
// session.
func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r)
	if !sess.Authenticated() {
		s.jsonError(w, http.StatusUnauthorized, msgNotALogin)
		return
	}
	sess.Clear()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
