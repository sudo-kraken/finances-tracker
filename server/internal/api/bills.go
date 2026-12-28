package api

import (
	"context"
	"database/sql"
	"net/http"

	"github.com/sudo-kraken/finances-tracker/server/internal/models"
)

// billInput carries the parsed bill create/edit fields.
type billInput struct {
	name        string
	amount      string
	dueDate     string // "" = NULL
	category    string // "" = NULL
	owner       string // "" = NULL
	isPaid      bool
	transfer    bool
	destination int64 // 0 = none
}

// parseBillBody validates the shared bill fields (BillForm semantics).
func parseBillBody(body map[string]any) (billInput, fieldErrors) {
	var input billInput
	fe := fieldErrors{}

	// name: strip, DataRequired, Length(max=100)
	value, ok := jsonStringField(body["name"])
	if !ok {
		fe.add("name", msgRequired)
	} else {
		stripped := strip(value)
		if stripped == "" {
			fe.add("name", msgRequired)
		} else if runeLen(stripped) > 100 {
			fe.add("name", lengthMaxMessage(100))
		} else {
			input.name = stripped
		}
	}

	// amount
	amountRaw, _ := jsonStringField(body["amount"])
	canonical, amountFE := validateAmount(amountRaw)
	for _, message := range amountFE["amount"] {
		fe.add("amount", message)
	}
	input.amount = canonical

	// due_date: optional, format %Y-%m-%d
	dateRaw, _ := jsonStringField(body["dueDate"])
	if dueDate, ok, dateFE := validateOptionalDate("due_date", dateRaw); !ok {
		for _, message := range dateFE["due_date"] {
			fe.add("dueDate", message)
		}
	} else {
		input.dueDate = dueDate
	}

	// category / owner: optional, Length(max=50)
	if category, ok, catFE := validateOptionalString("category", jsonStringOrEmpty(body["category"]), 50); !ok {
		for _, message := range catFE["category"] {
			fe.add("category", message)
		}
	} else {
		input.category = category
	}
	if owner, ok, ownerFE := validateOptionalString("owner", jsonStringOrEmpty(body["owner"]), 50); !ok {
		for _, message := range ownerFE["owner"] {
			fe.add("owner", message)
		}
	} else {
		input.owner = owner
	}

	if isPaid, ok := jsonBoolField(body["isPaid"]); ok {
		input.isPaid = isPaid
	} else if body["isPaid"] != nil {
		fe.add("isPaid", "Not a valid boolean value.")
	}

	// transfer / destination_account
	transfer, transferOK := jsonBoolField(body["transfer"])
	if !transferOK && body["transfer"] != nil {
		fe.add("transfer", "Not a valid boolean value.")
	}
	input.transfer = transfer && transferOK
	if input.transfer {
		destination, ok := jsonIntField(body["destinationAccountId"])
		if !ok {
			// SelectField coerce: missing value → 0 → "Choose a
			// destination account for a transfer."
			destination = 0
		}
		input.destination = destination
		if destination == 0 {
			fe.add("destination_account", "Choose a destination account for a transfer.")
		}
	}

	return input, fe
}

func jsonStringOrEmpty(v any) string {
	s, _ := jsonStringField(v)
	return s
}

// destinationAccount resolves the transfer destination within the month.
func (s *Server) destinationAccount(ctx context.Context, monthID, accountID int64) (int64, bool, error) {
	row := s.db.QueryRowContext(ctx,
		"SELECT id FROM account WHERE id = ? AND month_id = ?", accountID, monthID)
	var id int64
	if err := row.Scan(&id); err != nil {
		if err == sql.ErrNoRows {
			return 0, false, nil
		}
		return 0, false, err
	}
	return id, true, nil
}

// insertBillTx inserts a bill and, when it is a paid transfer, creates and
// links the transfer income (routes.month_details bill-submit).
func (s *Server) insertBillTx(ctx context.Context, tx *sql.Tx, accountID int64, input billInput, sourceAccountName string) (int64, error) {
	var linkedIncomeID, transferAccountID any
	if input.transfer && input.destination != 0 {
		transferAccountID = input.destination
	}

	var billID int64
	now := models.NaiveUTC(models.NaiveUTCNow())
	if s.dialect == "postgresql" {
		err := tx.QueryRowContext(ctx, `
			INSERT INTO bill (account_id, linked_income_id, transfer_account_id, name, amount, due_date, category, is_paid, owner, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
			accountID, linkedIncomeID, transferAccountID, input.name, input.amount,
			input.dueDate, input.category, input.isPaid, input.owner, now,
		).Scan(&billID)
		if err != nil {
			return 0, err
		}
	} else {
		result, err := tx.ExecContext(ctx, `
			INSERT INTO bill (account_id, linked_income_id, transfer_account_id, name, amount, due_date, category, is_paid, owner, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			accountID, linkedIncomeID, transferAccountID, input.name, input.amount,
			input.dueDate, input.category, input.isPaid, input.owner, now)
		if err != nil {
			return 0, err
		}
		billID, err = result.LastInsertId()
		if err != nil {
			return 0, err
		}
	}

	// When transfer && is_paid: create income "Transfer from <source>" in
	// the destination account and link it.
	if input.transfer && input.destination != 0 && input.isPaid {
		incomeID, err := insertIncomeTx(ctx, s, tx, input.destination,
			transferIncomeName(sourceAccountName), input.amount, input.owner)
		if err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx,
			"UPDATE bill SET linked_income_id = ? WHERE id = ?", incomeID, billID); err != nil {
			return 0, err
		}
	}
	return billID, nil
}

// handleBillCreate is POST /months/<id>/bills.
func (s *Server) handleBillCreate(w http.ResponseWriter, r *http.Request) {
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

	var body map[string]any
	if err := decodeJSON(r, &body); err != nil {
		s.jsonError(w, http.StatusBadRequest, msgInvalidJSON)
		return
	}

	// account_id comes from the JSON payload (routes uses form account_id).
	sourceAccountID, ok := jsonIntField(body["accountId"])
	if !ok || sourceAccountID <= 0 {
		s.jsonError(w, http.StatusNotFound, msgNotFound)
		return
	}
	sourceName, err := s.accountNameInMonth(r.Context(), month.ID, sourceAccountID)
	if err != nil {
		s.internalError(w, err)
		return
	}
	if sourceName == "" {
		s.jsonError(w, http.StatusNotFound, msgNotFound)
		return
	}

	input, fe := parseBillBody(body)
	if !fe.empty() {
		s.jsonFieldError(w, http.StatusBadRequest, "Validation failed.", fe)
		return
	}

	// routes: a transfer must use a different destination account.
	if input.transfer && input.destination == sourceAccountID {
		s.jsonFieldError(w, http.StatusBadRequest, "Validation failed.",
			fieldErrors{"destination_account": {"A transfer must use a different destination account."}})
		return
	}
	if input.transfer {
		if _, found, err := s.destinationAccount(r.Context(), month.ID, input.destination); err != nil {
			s.internalError(w, err)
			return
		} else if !found {
			s.jsonError(w, http.StatusNotFound, msgNotFound)
			return
		}
	}

	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		s.internalError(w, err)
		return
	}
	defer tx.Rollback()

	billID, err := s.insertBillTx(r.Context(), tx, sourceAccountID, input, sourceName)
	if err != nil {
		s.internalError(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		s.internalError(w, err)
		return
	}

	dueDate := any(nil)
	if input.dueDate != "" {
		value := input.dueDate
		dueDate = &value
	}
	category := any(nil)
	if input.category != "" {
		value := input.category
		category = &value
	}
	owner := any(nil)
	if input.owner != "" {
		value := input.owner
		owner = &value
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":       billID,
		"name":     input.name,
		"amount":   input.amount,
		"dueDate":  dueDate,
		"category": category,
		"owner":    owner,
		"isPaid":   input.isPaid,
	})
}

// accountNameInMonth returns the account's name when it belongs to the month.
func (s *Server) accountNameInMonth(ctx context.Context, monthID, accountID int64) (string, error) {
	row := s.db.QueryRowContext(ctx,
		"SELECT name FROM account WHERE id = ? AND month_id = ?", accountID, monthID)
	var name string
	if err := row.Scan(&name); err != nil {
		if err == sql.ErrNoRows {
			return "", nil
		}
		return "", err
	}
	return name, nil
}

// handleBillEdit is POST /bill/<id>/edit: port of routes.edit_bill with the
// linked-income lifecycle.
func (s *Server) handleBillEdit(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r)
	if !sess.Authenticated() {
		s.jsonError(w, http.StatusUnauthorized, msgNotALogin)
		return
	}
	billID, ok := pathInt(w, r, "id")
	if !ok {
		return
	}
	bill, monthID, err := s.ownedBill(r.Context(), sess.UserID(), billID)
	if err != nil {
		s.internalError(w, err)
		return
	}
	if bill == nil {
		s.jsonError(w, http.StatusNotFound, msgNotFound)
		return
	}

	var body map[string]any
	if err := decodeJSON(r, &body); err != nil {
		s.jsonError(w, http.StatusBadRequest, msgInvalidJSON)
		return
	}

	input, fe := parseBillBody(body)
	if !fe.empty() {
		s.jsonFieldError(w, http.StatusBadRequest, "Validation failed.", fe)
		return
	}

	// routes.edit_bill: transfer with the source account as destination.
	if input.transfer && input.destination == bill.AccountID {
		s.jsonFieldError(w, http.StatusBadRequest, "Validation failed.",
			fieldErrors{"destination_account": {"A transfer must use a different destination account."}})
		return
	}
	if input.transfer {
		if _, found, err := s.destinationAccount(r.Context(), monthID, input.destination); err != nil {
			s.internalError(w, err)
			return
		} else if !found {
			s.jsonError(w, http.StatusNotFound, msgNotFound)
			return
		}
	}

	sourceName, err := s.accountNameByID(r.Context(), bill.AccountID)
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

	var transferAccountID any
	if input.transfer && input.destination != 0 {
		transferAccountID = input.destination
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE bill
		SET name = ?, amount = ?, due_date = ?, category = ?, owner = ?, is_paid = ?, transfer_account_id = ?
		WHERE id = ?`,
		input.name, input.amount, input.dueDate, input.category, input.owner, input.isPaid,
		transferAccountID, bill.ID); err != nil {
		s.internalError(w, err)
		return
	}

	if input.transfer && input.destination != 0 && input.isPaid {
		if bill.LinkedIncomeID.Valid {
			// Update the existing linked income in place.
			if _, err := tx.ExecContext(ctx, `
				UPDATE income SET account_id = ?, amount = ?, contributor = ?, name = ? WHERE id = ?`,
				input.destination, input.amount, input.owner, transferIncomeName(sourceName),
				bill.LinkedIncomeID.Int64); err != nil {
				s.internalError(w, err)
				return
			}
		} else {
			incomeID, err := insertIncomeTx(ctx, s, tx, input.destination,
				transferIncomeName(sourceName), input.amount, input.owner)
			if err != nil {
				s.internalError(w, err)
				return
			}
			if _, err := tx.ExecContext(ctx,
				"UPDATE bill SET linked_income_id = ? WHERE id = ?", incomeID, bill.ID); err != nil {
				s.internalError(w, err)
				return
			}
		}
	} else if bill.LinkedIncomeID.Valid {
		// Switching off transfer/paid: delete the linked income and unlink
		// (SQLAlchemy nullifies the FK before the delete).
		if _, err := tx.ExecContext(ctx,
			"UPDATE bill SET linked_income_id = NULL WHERE id = ?", bill.ID); err != nil {
			s.internalError(w, err)
			return
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM income WHERE id = ?", bill.LinkedIncomeID.Int64); err != nil {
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

// handleBillDelete is POST /bill/<id>/delete: delete the linked income
// first, then the bill.
func (s *Server) handleBillDelete(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r)
	if !sess.Authenticated() {
		s.jsonError(w, http.StatusUnauthorized, msgNotALogin)
		return
	}
	billID, ok := pathInt(w, r, "id")
	if !ok {
		return
	}
	bill, _, err := s.ownedBill(r.Context(), sess.UserID(), billID)
	if err != nil {
		s.internalError(w, err)
		return
	}
	if bill == nil {
		s.jsonError(w, http.StatusNotFound, msgNotFound)
		return
	}

	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		s.internalError(w, err)
		return
	}
	defer tx.Rollback()
	if bill.LinkedIncomeID.Valid {
		if _, err := tx.ExecContext(r.Context(),
			"UPDATE bill SET linked_income_id = NULL WHERE id = ?", bill.ID); err != nil {
			s.internalError(w, err)
			return
		}
		if _, err := tx.ExecContext(r.Context(), "DELETE FROM income WHERE id = ?", bill.LinkedIncomeID.Int64); err != nil {
			s.internalError(w, err)
			return
		}
	}
	if _, err := tx.ExecContext(r.Context(), "DELETE FROM bill WHERE id = ?", bill.ID); err != nil {
		s.internalError(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ownedBill loads a user-owned bill; also returns its month id.
func (s *Server) ownedBill(ctx context.Context, userID, billID int64) (*billRow, int64, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT bill.id, bill.account_id, bill.linked_income_id, bill.transfer_account_id, bill.name, bill.amount, month.id
		FROM bill
		JOIN account ON bill.account_id = account.id
		JOIN month ON account.month_id = month.id
		WHERE bill.id = ? AND month.user_id = ?`, billID, userID)
	var bill billRow
	var monthID int64
	if err := row.Scan(&bill.ID, &bill.AccountID, &bill.LinkedIncomeID, &bill.TransferAccountID, &bill.Name, &bill.Amount, &monthID); err != nil {
		if err == sql.ErrNoRows {
			return nil, 0, nil
		}
		return nil, 0, err
	}
	return &bill, monthID, nil
}

type billRow struct {
	ID                int64
	AccountID         int64
	LinkedIncomeID    sql.NullInt64
	TransferAccountID sql.NullInt64
	Name              string
	Amount            string
}

// accountNameByID returns an account name by id (owner checked upstream).
func (s *Server) accountNameByID(ctx context.Context, accountID int64) (string, error) {
	row := s.db.QueryRowContext(ctx, "SELECT name FROM account WHERE id = ?", accountID)
	var name string
	if err := row.Scan(&name); err != nil {
		if err == sql.ErrNoRows {
			return "", nil
		}
		return "", err
	}
	return name, nil
}

// ownedIncome loads a user-owned income; also returns its month id.
func (s *Server) ownedIncome(ctx context.Context, userID, incomeID int64) (*incomeRow, int64, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT income.id, income.account_id, income.name, income.amount, income.contributor
		FROM income
		JOIN account ON income.account_id = account.id
		JOIN month ON account.month_id = month.id
		WHERE income.id = ? AND month.user_id = ?`, incomeID, userID)
	var income incomeRow
	var contributor sql.NullString
	if err := row.Scan(&income.ID, &income.AccountID, &income.Name, &income.Amount, &contributor); err != nil {
		if err == sql.ErrNoRows {
			return nil, 0, nil
		}
		return nil, 0, err
	}
	var monthID int64
	if err := s.db.QueryRowContext(ctx,
		"SELECT month_id FROM account WHERE id = ?", income.AccountID).Scan(&monthID); err != nil {
		return nil, 0, err
	}
	return &income, monthID, nil
}

type incomeRow struct {
	ID          int64
	AccountID   int64
	Name        string
	Amount      string
	Contributor sql.NullString
}
