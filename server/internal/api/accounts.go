package api

import (
	"context"
	"database/sql"
	"net/http"
	"strings"

	"github.com/sudo-kraken/finances-tracker/server/internal/models"
)

// ownedAccount loads an account of the user (join through month).
func (s *Server) ownedAccount(ctx context.Context, userID, accountID int64) (*accountRow, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT account.id, account.month_id, account.name, account.pos_x, account.pos_y, account.width, account.height, account.created_at
		FROM account
		JOIN month ON account.month_id = month.id
		WHERE account.id = ? AND month.user_id = ?`, accountID, userID)
	var account accountRow
	var createdAt sql.NullString
	if err := row.Scan(&account.ID, &account.MonthID, &account.Name, &account.PosX, &account.PosY, &account.Width, &account.Height, &createdAt); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	if createdAt.Valid {
		if t, ok := models.ParseNaiveUTC(createdAt.String); ok {
			account.CreatedAt = models.NullTime{Time: t, Valid: true}
		}
	}
	return &account, nil
}

type accountRow struct {
	ID        int64
	MonthID   int64
	Name      string
	PosX      sql.NullInt64
	PosY      sql.NullInt64
	Width     sql.NullInt64
	Height    sql.NullInt64
	CreatedAt models.NullTime
}

// handleAccountCreateInMonth is POST /months/<id>/accounts {name}.
func (s *Server) handleAccountCreateInMonth(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r)
	if !sess.Authenticated() {
		s.jsonError(w, http.StatusUnauthorized, msgNotALogin)
		return
	}
	monthID, ok := pathInt(w, r, "id")
	if !ok {
		return
	}
	month, err := s.ownedMonth(r.Context(), sess.UserID(), monthID)
	if err != nil {
		s.internalError(w, err)
		return
	}
	if month == nil {
		s.jsonError(w, http.StatusNotFound, msgNotFound)
		return
	}

	var body struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(r, &body); err != nil {
		s.jsonError(w, http.StatusBadRequest, msgInvalidJSON)
		return
	}
	name, fe := validateAccountName(body.Name)
	if !fe.empty() {
		s.jsonFieldError(w, http.StatusBadRequest, "Validation failed.", fe)
		return
	}

	// routes.month_details: column = count % 2, row = count // 2,
	// x = column * 420, y = row * 370, 400x350.
	var count int
	if err := s.db.QueryRowContext(r.Context(),
		"SELECT COUNT(*) FROM account WHERE month_id = ?", month.ID).Scan(&count); err != nil {
		s.internalError(w, err)
		return
	}
	column := count % 2
	row := count / 2

	posX := column * cardXStep
	posY := row * cardYStep
	accountID, err := s.insertReturningID(r.Context(), `
		INSERT INTO account (month_id, name, pos_x, pos_y, width, height, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, "",
		month.ID, name, posX, posY, cardWidth, cardHeight,
		models.NaiveUTC(models.NaiveUTCNow()))
	if err != nil {
		s.internalError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, accountJSON{
		ID:        accountID,
		Name:      name,
		PosX:      int64(posX),
		PosY:      int64(posY),
		Width:     cardWidth,
		Height:    cardHeight,
		CreatedAt: models.FormatISO(models.NaiveUTCNow()),
		Bills:     []billJSON{},
		Incomes:   []incomeJSON{},
	})
}

// validateAccountName applies AccountForm: strip, DataRequired, Length(100).
func validateAccountName(raw string) (string, fieldErrors) {
	return validateRequiredString("name", raw, true, 0, 100)
}

// handleAccountEdit is POST /account/<id>/edit {name}: rename and refresh
// linked transfer income names.
func (s *Server) handleAccountEdit(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r)
	if !sess.Authenticated() {
		s.jsonError(w, http.StatusUnauthorized, msgNotALogin)
		return
	}
	accountID, ok := pathInt(w, r, "id")
	if !ok {
		return
	}
	account, err := s.ownedAccount(r.Context(), sess.UserID(), accountID)
	if err != nil {
		s.internalError(w, err)
		return
	}
	if account == nil {
		s.jsonError(w, http.StatusNotFound, msgNotFound)
		return
	}

	var body struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(r, &body); err != nil {
		s.jsonError(w, http.StatusBadRequest, msgInvalidJSON)
		return
	}
	name, fe := validateAccountName(body.Name)
	if !fe.empty() {
		s.jsonFieldError(w, http.StatusBadRequest, "Validation failed.", fe)
		return
	}

	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		s.internalError(w, err)
		return
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(r.Context(),
		"UPDATE account SET name = ? WHERE id = ?", name, account.ID); err != nil {
		s.internalError(w, err)
		return
	}
	// routes.edit_account: for bill in account.bills: if bill.linked_income:
	// bill.linked_income.name = _transfer_income_name(account.name)
	if _, err := tx.ExecContext(r.Context(), `
		UPDATE income
		SET name = ?
		WHERE id IN (
			SELECT bill.linked_income_id FROM bill WHERE bill.account_id = ? AND bill.linked_income_id IS NOT NULL
		)`, transferIncomeName(name), account.ID); err != nil {
		s.internalError(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleAccountDelete is POST /account/<id>/delete: the exact unlink order
// from routes.delete_account.
func (s *Server) handleAccountDelete(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r)
	if !sess.Authenticated() {
		s.jsonError(w, http.StatusUnauthorized, msgNotALogin)
		return
	}
	accountID, ok := pathInt(w, r, "id")
	if !ok {
		return
	}
	account, err := s.ownedAccount(r.Context(), sess.UserID(), accountID)
	if err != nil {
		s.internalError(w, err)
		return
	}
	if account == nil {
		s.jsonError(w, http.StatusNotFound, msgNotFound)
		return
	}

	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		s.internalError(w, err)
		return
	}
	defer tx.Rollback()
	ctx := r.Context()

	// 1. Bills linked to incomes that live in this account: unlink them.
	if _, err := tx.ExecContext(ctx, `
		UPDATE bill
		SET linked_income_id = NULL, transfer_account_id = NULL
		WHERE linked_income_id IN (SELECT id FROM income WHERE account_id = ?)`, account.ID); err != nil {
		s.internalError(w, err)
		return
	}
	// 2. Bills transferring into this account: unlink the destination.
	if _, err := tx.ExecContext(ctx, `
		UPDATE bill SET transfer_account_id = NULL WHERE transfer_account_id = ?`, account.ID); err != nil {
		s.internalError(w, err)
		return
	}
	// 3. This account's bills whose linked income lives elsewhere: the
	// income is a generated transfer income → unlink the references, then
	// delete it (SQLAlchemy nullifies the FK before the delete). The ids
	// are captured first because the unlink pass erases the references.
	rows, err := tx.QueryContext(ctx,
		"SELECT DISTINCT linked_income_id FROM bill WHERE account_id = ? AND linked_income_id IS NOT NULL",
		account.ID)
	if err != nil {
		s.internalError(w, err)
		return
	}
	var linkedIDs []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			s.internalError(w, err)
			return
		}
		linkedIDs = append(linkedIDs, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		s.internalError(w, err)
		return
	}
	if len(linkedIDs) > 0 {
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(linkedIDs)), ",")
		args := make([]any, 0, len(linkedIDs)+1)
		for _, id := range linkedIDs {
			args = append(args, id)
		}
		unlinkArgs := append([]any{}, args...)
		if _, err := tx.ExecContext(ctx,
			"UPDATE bill SET linked_income_id = NULL WHERE linked_income_id IN ("+placeholders+")",
			unlinkArgs...); err != nil {
			s.internalError(w, err)
			return
		}
		deleteArgs := append(args, account.ID)
		if _, err := tx.ExecContext(ctx,
			"DELETE FROM income WHERE account_id != ? AND id IN ("+placeholders+")",
			deleteArgs...); err != nil {
			s.internalError(w, err)
			return
		}
	}
	// 4. Delete the account (children cascade in-app: incomes and bills).
	if _, err := tx.ExecContext(ctx, "DELETE FROM bill WHERE account_id = ?", account.ID); err != nil {
		s.internalError(w, err)
		return
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM income WHERE account_id = ?", account.ID); err != nil {
		s.internalError(w, err)
		return
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM account WHERE id = ?", account.ID); err != nil {
		s.internalError(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleUpdatePosition is POST /account/<id>/update_position: the exact
// bounds from routes.update_account_position.
func (s *Server) handleUpdatePosition(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r)
	if !sess.Authenticated() {
		s.jsonError(w, http.StatusUnauthorized, msgNotALogin)
		return
	}
	accountID, ok := pathInt(w, r, "id")
	if !ok {
		return
	}
	account, err := s.ownedAccount(r.Context(), sess.UserID(), accountID)
	if err != nil {
		s.internalError(w, err)
		return
	}
	if account == nil {
		s.jsonError(w, http.StatusNotFound, msgNotFound)
		return
	}

	contentType := r.Header.Get("Content-Type")
	if contentType == "" || !strings.Contains(strings.ToLower(contentType), "json") {
		s.jsonError(w, http.StatusBadRequest, "No JSON data provided")
		return
	}
	var raw map[string]any
	if err := decodeJSON(r, &raw); err != nil || raw == nil {
		s.jsonError(w, http.StatusBadRequest, "No JSON data provided")
		return
	}
	newX, xOK := jsonIntField(raw["x"])
	newY, yOK := jsonIntField(raw["y"])
	newW, wOK := jsonIntField(raw["width"])
	newH, hOK := jsonIntField(raw["height"])
	if !xOK || !yOK || !wOK || !hOK {
		s.jsonError(w, http.StatusBadRequest, "Invalid numeric data")
		return
	}

	if newX < 0 || newY < 0 ||
		newW < cardWidth || newH < cardHeight ||
		newW > maxLayoutWidth || newH > maxCardHeight ||
		newX+newW > maxLayoutWidth ||
		newY > maxCanvasY {
		s.jsonError(w, http.StatusBadRequest, "Position or size is outside the allowed workspace")
		return
	}

	if _, err := s.db.ExecContext(r.Context(),
		"UPDATE account SET pos_x = ?, pos_y = ?, width = ?, height = ? WHERE id = ?",
		newX, newY, newW, newH, account.ID); err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

var maxLayoutWidth = int64(10000)
var maxCardHeight = int64(1200)
var maxCanvasY = int64(10000)
