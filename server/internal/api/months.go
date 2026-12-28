package api

import (
	"context"
	"database/sql"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/sudo-kraken/finances-tracker/server/internal/models"
	"github.com/sudo-kraken/finances-tracker/server/internal/session"
)

// Form is the parsed form values type.
type Form = url.Values

const (
	cardWidth    = 400
	cardHeight   = 350
	cardXStep    = 420
	cardYStep    = 370
	monthNameMax = 50
)

// ownedMonth returns the user's month or nil (404).
func (s *Server) ownedMonth(ctx context.Context, userID, monthID int64) (*models.Month, error) {
	row := s.db.QueryRowContext(ctx,
		"SELECT id, user_id, name, archived, created_at FROM month WHERE id = ? AND user_id = ?",
		monthID, userID)
	var month models.Month
	if err := scanMonth(row, &month); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &month, nil
}

type rowScanner interface{ Scan(dest ...any) error }

func scanMonth(row rowScanner, month *models.Month) error {
	var archived sql.NullBool
	var createdAt sql.NullString
	if err := row.Scan(&month.ID, &month.UserID, &month.Name, &archived, &createdAt); err != nil {
		return err
	}
	month.Archived = models.NullBool{Bool: archived.Bool, Valid: archived.Valid}
	if createdAt.Valid {
		if t, ok := models.ParseNaiveUTC(createdAt.String); ok {
			month.CreatedAt = models.NullTime{Time: t, Valid: true}
		}
	}
	return nil
}

type monthsResponse struct {
	Months []monthJSON `json:"months"`
}

type monthJSON struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Archived  bool   `json:"archived"`
	CreatedAt string `json:"createdAt"`
}

// handleMonthsList is GET /api/months: newest first.
func (s *Server) handleMonthsList(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r)
	if !sess.Authenticated() {
		s.jsonError(w, http.StatusUnauthorized, msgNotALogin)
		return
	}
	rows, err := s.db.QueryContext(r.Context(),
		"SELECT id, user_id, name, archived, created_at FROM month WHERE user_id = ? ORDER BY created_at DESC",
		sess.UserID())
	if err != nil {
		s.internalError(w, err)
		return
	}
	defer rows.Close()

	response := monthsResponse{Months: []monthJSON{}}
	for rows.Next() {
		var month models.Month
		if err := scanMonth(rows, &month); err != nil {
			s.internalError(w, err)
			return
		}
		response.Months = append(response.Months, monthJSON{
			ID:        month.ID,
			Name:      month.Name,
			Archived:  month.Archived.Bool,
			CreatedAt: models.FormatISO(month.CreatedAt.Time),
		})
	}
	if err := rows.Err(); err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, response)
}

// validateMonthName applies MonthForm: strip, DataRequired, Length(max=50).
func validateMonthName(raw string) (string, fieldErrors) {
	return validateRequiredString("name", raw, true, 0, monthNameMax)
}

func wantsJSON(r *http.Request) bool {
	contentType := r.Header.Get("Content-Type")
	if strings.Contains(strings.ToLower(contentType), "json") {
		return true
	}
	accept := r.Header.Get("Accept")
	return strings.Contains(accept, "application/json")
}

// handleMonthCreate is POST /months: JSON {name} (legacy form-encoded
// accepted; legacy form posts redirect like the Python views).
func (s *Server) handleMonthCreate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r)
	if !sess.Authenticated() {
		s.jsonError(w, http.StatusUnauthorized, msgNotALogin)
		return
	}

	name := r.PostFormValue("name")
	legacy := !wantsJSON(r)
	if !legacy {
		var body struct {
			Name string `json:"name"`
		}
		if err := decodeJSON(r, &body); err != nil {
			s.jsonError(w, http.StatusBadRequest, msgInvalidJSON)
			return
		}
		name = body.Name
	}

	value, fe := validateMonthName(name)
	if !fe.empty() {
		s.jsonFieldError(w, http.StatusBadRequest, "Validation failed.", fe)
		return
	}

	created, err := s.createMonth(r.Context(), sess.UserID(), value)
	if err != nil {
		s.internalError(w, err)
		return
	}

	if legacy {
		sess.SetFlash("Month created.", "success")
		http.Redirect(w, r, "/months", http.StatusFound)
		return
	}
	writeJSON(w, http.StatusOK, created)
}

func (s *Server) createMonth(ctx context.Context, userID int64, name string) (*monthJSON, error) {
	now := models.NaiveUTCNow()
	var id int64
	var err error
	if s.dialect == "postgresql" {
		err = s.db.QueryRowContext(ctx,
			"INSERT INTO month (user_id, name, archived, created_at) VALUES (?, ?, ?, ?) RETURNING id",
			userID, name, false, models.NaiveUTC(now)).Scan(&id)
	} else {
		var result sql.Result
		result, err = s.db.ExecContext(ctx,
			"INSERT INTO month (user_id, name, archived, created_at) VALUES (?, ?, ?, ?)",
			userID, name, false, models.NaiveUTC(now))
		if err == nil {
			id, err = result.LastInsertId()
		}
	}
	if err != nil {
		return nil, err
	}
	return &monthJSON{ID: id, Name: name, Archived: false, CreatedAt: models.FormatISO(now)}, nil
}

// monthDetailsResponse is the GET /api/months/<id> payload.
type monthDetailsResponse struct {
	Month    monthJSON     `json:"month"`
	Accounts []accountJSON `json:"accounts"`
}

type accountJSON struct {
	ID           int64        `json:"id"`
	Name         string       `json:"name"`
	PosX         int64        `json:"posX"`
	PosY         int64        `json:"posY"`
	Width        int64        `json:"width"`
	Height       int64        `json:"height"`
	CreatedAt    string       `json:"createdAt"`
	TotalBills   string       `json:"totalBills"`
	TotalIncomes string       `json:"totalIncomes"`
	Remainder    string       `json:"remainder"`
	Bills        []billJSON   `json:"bills"`
	Incomes      []incomeJSON `json:"incomes"`
}

type billJSON struct {
	ID                int64   `json:"id"`
	Name              string  `json:"name"`
	Amount            string  `json:"amount"`
	DueDate           *string `json:"dueDate"`
	Category          *string `json:"category"`
	Owner             *string `json:"owner"`
	IsPaid            bool    `json:"isPaid"`
	LinkedIncomeID    *int64  `json:"linkedIncomeId"`
	TransferAccountID *int64  `json:"transferAccountId"`
	CreatedAt         string  `json:"createdAt"`
}

type incomeJSON struct {
	ID          int64   `json:"id"`
	Name        string  `json:"name"`
	Amount      string  `json:"amount"`
	Contributor *string `json:"contributor"`
	CreatedAt   string  `json:"createdAt"`
}

// handleMonthDetails is GET /api/months/<id>: full month payload.
func (s *Server) handleMonthDetails(w http.ResponseWriter, r *http.Request) {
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

	accounts, err := s.loadAccounts(r.Context(), month.ID)
	if err != nil {
		s.internalError(w, err)
		return
	}

	response := monthDetailsResponse{
		Month: monthJSON{
			ID:        month.ID,
			Name:      month.Name,
			Archived:  month.Archived.Bool,
			CreatedAt: models.FormatISO(month.CreatedAt.Time),
		},
		Accounts: accounts,
	}
	writeJSON(w, http.StatusOK, response)
}

// loadAccounts loads a month's accounts ordered by created_at, id with
// their bills (id order), incomes (id order) and totals.
func (s *Server) loadAccounts(ctx context.Context, monthID int64) ([]accountJSON, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, pos_x, pos_y, width, height, created_at
		FROM account WHERE month_id = ?
		ORDER BY created_at, id`, monthID)
	if err != nil {
		return nil, err
	}
	type accountRow struct {
		id        int64
		name      string
		posX      sql.NullInt64
		posY      sql.NullInt64
		width     sql.NullInt64
		height    sql.NullInt64
		createdAt sql.NullString
	}
	var accountRows []accountRow
	for rows.Next() {
		var row accountRow
		if err := rows.Scan(&row.id, &row.name, &row.posX, &row.posY, &row.width, &row.height, &row.createdAt); err != nil {
			rows.Close()
			return nil, err
		}
		accountRows = append(accountRows, row)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	accounts := make([]accountJSON, 0, len(accountRows))
	for _, row := range accountRows {
		createdAt := ""
		if row.createdAt.Valid {
			if t, ok := models.ParseNaiveUTC(row.createdAt.String); ok {
				createdAt = models.FormatISO(t)
			}
		}
		account := accountJSON{
			ID:        row.id,
			Name:      row.name,
			PosX:      row.posX.Int64,
			PosY:      row.posY.Int64,
			Width:     row.width.Int64,
			Height:    row.height.Int64,
			CreatedAt: createdAt,
			Bills:     []billJSON{},
			Incomes:   []incomeJSON{},
		}

		bills, err := s.loadBills(ctx, row.id)
		if err != nil {
			return nil, err
		}
		totalBills := "0.00"
		for _, bill := range bills {
			totalBills = addAmounts(totalBills, bill.Amount)
			account.Bills = append(account.Bills, bill)
		}

		incomes, err := s.loadIncomes(ctx, row.id)
		if err != nil {
			return nil, err
		}
		totalIncomes := "0.00"
		for _, income := range incomes {
			totalIncomes = addAmounts(totalIncomes, income.Amount)
			account.Incomes = append(account.Incomes, income)
		}

		account.TotalBills = totalBills
		account.TotalIncomes = totalIncomes
		account.Remainder = subtractAmounts(totalIncomes, totalBills)
		accounts = append(accounts, account)
	}
	return accounts, nil
}

func (s *Server) loadBills(ctx context.Context, accountID int64) ([]billJSON, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, linked_income_id, transfer_account_id, name, amount, due_date, category, is_paid, owner, created_at
		FROM bill WHERE account_id = ? ORDER BY id`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var bills []billJSON
	for rows.Next() {
		var (
			bill              billJSON
			linkedIncomeID    sql.NullInt64
			transferAccountID sql.NullInt64
			amount            any
			dueDate           sql.NullString
			category          sql.NullString
			isPaid            sql.NullBool
			owner             sql.NullString
			createdAt         sql.NullString
		)
		if err := rows.Scan(&bill.ID, &linkedIncomeID, &transferAccountID, &bill.Name, &amount,
			&dueDate, &category, &isPaid, &owner, &createdAt); err != nil {
			return nil, err
		}
		bill.Amount = normalizeAmountString(amount)
		if linkedIncomeID.Valid {
			value := linkedIncomeID.Int64
			bill.LinkedIncomeID = &value
		}
		if transferAccountID.Valid {
			value := transferAccountID.Int64
			bill.TransferAccountID = &value
		}
		if dueDate.Valid && dueDate.String != "" {
			value := dueDate.String
			if len(value) > 10 {
				value = value[:10]
			}
			bill.DueDate = &value
		}
		if category.Valid {
			value := category.String
			bill.Category = &value
		}
		bill.IsPaid = isPaid.Bool
		if owner.Valid {
			value := owner.String
			bill.Owner = &value
		}
		if createdAt.Valid {
			if t, ok := models.ParseNaiveUTC(createdAt.String); ok {
				bill.CreatedAt = models.FormatISO(t)
			}
		}
		bills = append(bills, bill)
	}
	if bills == nil {
		bills = []billJSON{}
	}
	return bills, rows.Err()
}

func (s *Server) loadIncomes(ctx context.Context, accountID int64) ([]incomeJSON, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, amount, contributor, created_at
		FROM income WHERE account_id = ? ORDER BY id`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var incomes []incomeJSON
	for rows.Next() {
		var (
			income      incomeJSON
			amount      any
			contributor sql.NullString
			createdAt   sql.NullString
		)
		if err := rows.Scan(&income.ID, &income.Name, &amount, &contributor, &createdAt); err != nil {
			return nil, err
		}
		income.Amount = normalizeAmountString(amount)
		if contributor.Valid {
			value := contributor.String
			income.Contributor = &value
		}
		if createdAt.Valid {
			if t, ok := models.ParseNaiveUTC(createdAt.String); ok {
				income.CreatedAt = models.FormatISO(t)
			}
		}
		incomes = append(incomes, income)
	}
	if incomes == nil {
		incomes = []incomeJSON{}
	}
	return incomes, rows.Err()
}

// pathInt parses a numeric path segment (<int:...> converter semantics:
// digits only; anything else is a 404).
func pathInt(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	raw := r.PathValue(name)
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value < 1 || strings.ContainsAny(raw, "+-") {
		if strings.HasPrefix(r.URL.Path, "/api/") || wantsJSON(r) {
			s2 := serverFrom(r)
			s2.jsonError(w, http.StatusNotFound, msgNotFound)
		} else {
			http.NotFound(w, r)
		}
		return 0, false
	}
	return value, true
}

// handleMonthEdit is POST /months/<id>/edit.
func (s *Server) handleMonthEdit(w http.ResponseWriter, r *http.Request) {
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
	value, fe := validateMonthName(body.Name)
	if !fe.empty() {
		s.jsonFieldError(w, http.StatusBadRequest, "Validation failed.", fe)
		return
	}

	if _, err := s.db.ExecContext(r.Context(),
		"UPDATE month SET name = ? WHERE id = ?", value, month.ID); err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleMonthDelete is POST /months/<id>/delete: ORM-style cascading deletes
// inside a transaction (bills → incomes → accounts → month).
func (s *Server) handleMonthDelete(w http.ResponseWriter, r *http.Request) {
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

	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		s.internalError(w, err)
		return
	}
	defer tx.Rollback()

	// db.session.delete(month) cascades: month → accounts → bills/incomes.
	for _, statement := range []string{
		"DELETE FROM bill WHERE account_id IN (SELECT id FROM account WHERE month_id = ?)",
		"DELETE FROM income WHERE account_id IN (SELECT id FROM account WHERE month_id = ?)",
		"DELETE FROM account WHERE month_id = ?",
		"DELETE FROM month WHERE id = ?",
	} {
		if _, err := tx.ExecContext(r.Context(), statement, month.ID); err != nil {
			s.internalError(w, err)
			return
		}
	}
	if err := tx.Commit(); err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleMonthDuplicate is POST /months/<id>/duplicate: copies accounts,
// incomes and bills; due dates gain one calendar month with
// relativedelta-style clamping; transfer links are preserved through the
// copied income map.
func (s *Server) handleMonthDuplicate(w http.ResponseWriter, r *http.Request) {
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

	accounts, err := s.loadAccounts(r.Context(), month.ID)
	if err != nil {
		s.internalError(w, err)
		return
	}

	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		s.internalError(w, err)
		return
	}
	defer tx.Rollback()
	ctx := r.Context()

	newMonthName := monthCopyName(month.Name)
	newMonthID, err := insertMonthTx(ctx, s, tx, sess.UserID(), newMonthName)
	if err != nil {
		s.internalError(w, err)
		return
	}

	accountMap := map[int64]int64{}
	for _, account := range accounts {
		newAccountID, err := insertAccountTx(ctx, s, tx, newMonthID, account.Name, account.PosX, account.PosY, account.Width, account.Height)
		if err != nil {
			s.internalError(w, err)
			return
		}
		accountMap[account.ID] = newAccountID
	}

	// Incomes first so bills can link to the copies.
	incomeMap := map[int64]int64{}
	for _, account := range accounts {
		for _, income := range account.Incomes {
			newIncomeID, err := insertIncomeTx(ctx, s, tx, accountMap[account.ID], income.Name, income.Amount, income.Contributor)
			if err != nil {
				s.internalError(w, err)
				return
			}
			incomeMap[income.ID] = newIncomeID
		}
	}

	for _, account := range accounts {
		for _, bill := range account.Bills {
			newDueDate := ""
			if bill.DueDate != nil && *bill.DueDate != "" {
				if parsed, ok := parseCalendarDate(*bill.DueDate); ok {
					newDueDate = formatCalendarDate(addMonthsClamped(parsed, 1))
				} else {
					newDueDate = *bill.DueDate
				}
			}
			var linkedIncomeID, transferAccountID any
			if bill.LinkedIncomeID != nil {
				if mapped, ok := incomeMap[*bill.LinkedIncomeID]; ok {
					linkedIncomeID = mapped
				}
			}
			if bill.TransferAccountID != nil {
				if mapped, ok := accountMap[*bill.TransferAccountID]; ok {
					transferAccountID = mapped
				}
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO bill (account_id, linked_income_id, transfer_account_id, name, amount, due_date, category, is_paid, owner, created_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				accountMap[account.ID], linkedIncomeID, transferAccountID, bill.Name, bill.Amount,
				newDueDate, bill.Category, bill.IsPaid, bill.Owner,
				models.NaiveUTC(models.NaiveUTCNow())); err != nil {
				s.internalError(w, err)
				return
			}
		}
	}

	if err := tx.Commit(); err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// insertAccountTx inserts an account inside a transaction (dialect-aware id).
func insertAccountTx(ctx context.Context, s *Server, tx *sql.Tx, monthID int64, name string, posX, posY, width, height int64) (int64, error) {
	now := models.NaiveUTC(models.NaiveUTCNow())
	if s.dialect == "postgresql" {
		var id int64
		err := tx.QueryRowContext(ctx, `
			INSERT INTO account (month_id, name, pos_x, pos_y, width, height, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?) RETURNING id`,
			monthID, name, posX, posY, width, height, now).Scan(&id)
		return id, err
	}
	result, err := tx.ExecContext(ctx, `
		INSERT INTO account (month_id, name, pos_x, pos_y, width, height, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		monthID, name, posX, posY, width, height, now)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

// insertIncomeTx inserts an income inside a transaction (dialect-aware id).
func insertIncomeTx(ctx context.Context, s *Server, tx *sql.Tx, accountID int64, name, amount string, contributor any) (int64, error) {
	now := models.NaiveUTC(models.NaiveUTCNow())
	if s.dialect == "postgresql" {
		var id int64
		err := tx.QueryRowContext(ctx, `
			INSERT INTO income (account_id, name, amount, contributor, created_at)
			VALUES (?, ?, ?, ?, ?) RETURNING id`,
			accountID, name, amount, contributor, now).Scan(&id)
		return id, err
	}
	result, err := tx.ExecContext(ctx, `
		INSERT INTO income (account_id, name, amount, contributor, created_at)
		VALUES (?, ?, ?, ?, ?)`,
		accountID, name, amount, contributor, now)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

// insertMonthTx inserts a month inside a transaction (dialect-aware id).
func insertMonthTx(ctx context.Context, s *Server, tx *sql.Tx, userID int64, name string) (int64, error) {
	now := models.NaiveUTC(models.NaiveUTCNow())
	if s.dialect == "postgresql" {
		var id int64
		if err := tx.QueryRowContext(ctx,
			"INSERT INTO month (user_id, name, archived, created_at) VALUES (?, ?, ?, ?) RETURNING id",
			userID, name, false, now).Scan(&id); err != nil {
			return 0, err
		}
		return id, nil
	}
	result, err := tx.ExecContext(ctx,
		"INSERT INTO month (user_id, name, archived, created_at) VALUES (?, ?, ?, ?)",
		userID, name, false, now)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

// monthCopyName is _month_copy_name: name + " (Copy)" within 50 characters,
// trailing whitespace trimmed from the truncated prefix.
func monthCopyName(name string) string {
	suffix := " (Copy)"
	prefix := []rune(name)
	if len(prefix) > monthNameMax-len(suffix) {
		prefix = prefix[:monthNameMax-len(suffix)]
	}
	return strings.TrimRight(string(prefix), " \t\n\r\v\f\u00a0") + suffix
}

// transferIncomeName is _transfer_income_name.
func transferIncomeName(sourceName string) string {
	runes := []rune(sourceName)
	if len(runes) > 100 {
		runes = runes[:100]
	}
	return "Transfer from " + string(runes)
}

// ---------------------------------------------------------------------------
// legacy month-details form endpoints (POST /months/<id> with
// account-submit / bill-submit / income-submit form keys)
// ---------------------------------------------------------------------------

// handleMonthDetailsPOST accepts the legacy form-encoded submissions for
// compatibility with bookmarked flows, mirroring routes.month_details.
func (s *Server) handleMonthDetailsPOST(w http.ResponseWriter, r *http.Request) {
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

	redirect := func() {
		// FormatInt avoids a narrowing int64→int conversion on 32-bit builds.
		http.Redirect(w, r, "/months/"+strconv.FormatInt(monthID, 10), http.StatusFound)
	}
	flashErrors := func(label string, fe fieldErrors) {
		var messages []string
		for _, list := range fe {
			for _, message := range list {
				messages = append(messages, label+": "+message)
			}
		}
		if len(messages) > 0 {
			sess.SetFlash(strings.Join(messages, "; "), "error")
		}
		redirect()
		s.sessions.Save(w, sess)
	}

	if err := r.ParseForm(); err != nil {
		s.jsonError(w, http.StatusBadRequest, msgInvalidJSON)
		return
	}
	form := r.PostForm

	switch {
	case form.Has("account-submit"):
		s.legacyAccountSubmit(w, r, sess, month.ID, form.Get("account-name"), redirect, flashErrors)
	case form.Has("bill-submit"):
		s.legacyBillSubmit(w, r, sess, month.ID, form, redirect, flashErrors)
	case form.Has("income-submit"):
		s.legacyIncomeSubmit(w, r, sess, month.ID, form, redirect, flashErrors)
	default:
		redirect()
	}
}

func (s *Server) legacyAccountSubmit(
	w http.ResponseWriter, r *http.Request, sess *session.Session, monthID int64, rawName string,
	redirect func(), flashErrors func(string, fieldErrors),
) {
	name, fe := validateAccountName(rawName)
	if !fe.empty() {
		flashErrors("Account Name", fe)
		return
	}

	var count int
	if err := s.db.QueryRowContext(r.Context(),
		"SELECT COUNT(*) FROM account WHERE month_id = ?", monthID).Scan(&count); err != nil {
		s.internalError(w, err)
		return
	}
	column := count % 2
	row := count / 2
	if _, err := s.insertReturningID(r.Context(), `
		INSERT INTO account (month_id, name, pos_x, pos_y, width, height, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, "",
		monthID, name, column*cardXStep, row*cardYStep, cardWidth, cardHeight,
		models.NaiveUTC(models.NaiveUTCNow())); err != nil {
		s.internalError(w, err)
		return
	}
	sess.SetFlash("Account added.", "success")
	redirect()
	s.sessions.Save(w, sess)
}

func (s *Server) legacyBillSubmit(
	w http.ResponseWriter, r *http.Request, sess *session.Session, monthID int64, form Form, redirect func(), flashErrors func(string, fieldErrors),
) {
	ctx := r.Context()

	// routes: account_id from the form; unknown account → 404.
	sourceAccountID, ok := formInt(form, "account_id")
	if !ok {
		s.jsonError(w, http.StatusNotFound, msgNotFound)
		return
	}
	sourceName, err := s.accountNameInMonth(ctx, monthID, sourceAccountID)
	if err != nil {
		s.internalError(w, err)
		return
	}
	if sourceName == "" {
		s.jsonError(w, http.StatusNotFound, msgNotFound)
		return
	}

	body := map[string]any{
		"name":     form.Get("bill-name"),
		"amount":   form.Get("bill-amount"),
		"dueDate":  form.Get("bill-due_date"),
		"category": form.Get("bill-category"),
		"owner":    form.Get("bill-owner"),
		"isPaid":   boolFromForm(form.Get("bill-is_paid")),
		"transfer": boolFromForm(form.Get("bill-transfer")),
	}
	if raw := form.Get("bill-destination_account"); raw != "" {
		if value, ok := formInt(form, "bill-destination_account"); ok {
			body["destinationAccountId"] = value
		}
	}

	input, fe := parseBillBody(body)
	if fe.empty() && input.transfer && input.destination == sourceAccountID {
		fe = fieldErrors{"destination_account": {"A transfer must use a different destination account."}}
	}
	if fe.empty() && input.transfer {
		if _, found, destErr := s.destinationAccount(ctx, monthID, input.destination); destErr != nil {
			s.internalError(w, destErr)
			return
		} else if !found {
			s.jsonError(w, http.StatusNotFound, msgNotFound)
			return
		}
	}
	if !fe.empty() {
		flashErrors("Bill", fe)
		return
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.internalError(w, err)
		return
	}
	defer tx.Rollback()
	if _, err := s.insertBillTx(ctx, tx, sourceAccountID, input, sourceName); err != nil {
		s.internalError(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		s.internalError(w, err)
		return
	}
	sess.SetFlash("Bill added.", "success")
	redirect()
	s.sessions.Save(w, sess)
}

func (s *Server) legacyIncomeSubmit(
	w http.ResponseWriter, r *http.Request, sess *session.Session, monthID int64, form Form, redirect func(), flashErrors func(string, fieldErrors),
) {
	ctx := r.Context()
	sourceAccountID, ok := formInt(form, "account_id")
	if !ok {
		s.jsonError(w, http.StatusNotFound, msgNotFound)
		return
	}
	if _, found, err := s.destinationAccount(ctx, monthID, sourceAccountID); err != nil {
		s.internalError(w, err)
		return
	} else if !found {
		s.jsonError(w, http.StatusNotFound, msgNotFound)
		return
	}

	fe := fieldErrors{}
	name, nameFE := validateIncomeName(form.Get("income-name"))
	for _, messages := range nameFE {
		for _, message := range messages {
			fe.add("name", message)
		}
	}
	amount, amountFE := validateAmount(form.Get("income-amount"))
	for _, messages := range amountFE {
		for _, message := range messages {
			fe.add("amount", message)
		}
	}
	var contributor any
	if contributorValue, ok, contributorFE := validateOptionalString("contributor", form.Get("income-contributor"), 50); !ok {
		for _, messages := range contributorFE {
			for _, message := range messages {
				fe.add("contributor", message)
			}
		}
	} else if contributorValue != "" {
		contributor = &contributorValue
	}
	if !fe.empty() {
		flashErrors("Income", fe)
		return
	}

	if _, err := s.insertReturningID(ctx, `
		INSERT INTO income (account_id, name, amount, contributor, created_at)
		VALUES (?, ?, ?, ?, ?)`, "",
		sourceAccountID, name, amount, contributor,
		models.NaiveUTC(models.NaiveUTCNow())); err != nil {
		s.internalError(w, err)
		return
	}
	sess.SetFlash("Income added.", "success")
	redirect()
	s.sessions.Save(w, sess)
}

// boolFromForm mirrors WTForms BooleanField.process_formdata (strtobool).
func boolFromForm(value string) bool {
	switch strings.ToLower(value) {
	case "y", "yes", "t", "true", "on", "1":
		return true
	default:
		return false
	}
}

// formInt reads an integer form value (SelectField destination_coerce:
// empty/None → 0).
func formInt(form Form, key string) (int64, bool) {
	raw := form.Get(key)
	if raw == "" {
		return 0, true
	}
	value, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil {
		return 0, false
	}
	return value, true
}
