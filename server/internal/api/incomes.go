package api

import (
	"net/http"

	"github.com/sudo-kraken/finances-tracker/server/internal/models"
)

// handleIncomeCreate is POST /months/<id>/incomes {accountId, name, amount,
// contributor?}.
func (s *Server) handleIncomeCreate(w http.ResponseWriter, r *http.Request) {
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

	sourceAccountID, ok := jsonIntField(body["accountId"])
	if !ok || sourceAccountID <= 0 {
		s.jsonError(w, http.StatusNotFound, msgNotFound)
		return
	}
	if _, found, err := s.destinationAccount(r.Context(), month.ID, sourceAccountID); err != nil {
		s.internalError(w, err)
		return
	} else if !found {
		s.jsonError(w, http.StatusNotFound, msgNotFound)
		return
	}

	fe := fieldErrors{}
	nameRaw, _ := jsonStringField(body["name"])
	name, nameFE := validateIncomeName(nameRaw)
	for field, messages := range nameFE {
		for _, message := range messages {
			fe.add(field, message)
		}
	}
	amountRaw, _ := jsonStringField(body["amount"])
	amount, amountFE := validateAmount(amountRaw)
	for field, messages := range amountFE {
		for _, message := range messages {
			fe.add(field, message)
		}
	}
	var contributor any
	if raw, present := body["contributor"]; present && raw != nil {
		if contributorValue, ok, contributorFE := validateOptionalString("contributor", jsonStringOrEmpty(raw), 50); !ok {
			for field, messages := range contributorFE {
				for _, message := range messages {
					fe.add(field, message)
				}
			}
		} else if contributorValue != "" {
			value := contributorValue
			contributor = &value
		}
	}
	if !fe.empty() {
		s.jsonFieldError(w, http.StatusBadRequest, "Validation failed.", fe)
		return
	}

	incomeID, err := s.insertReturningID(r.Context(), `
		INSERT INTO income (account_id, name, amount, contributor, created_at)
		VALUES (?, ?, ?, ?, ?)`, "",
		sourceAccountID, name, amount, contributor,
		models.NaiveUTC(models.NaiveUTCNow()))
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":          incomeID,
		"name":        name,
		"amount":      amount,
		"contributor": contributor,
	})
}

// validateIncomeName applies IncomeForm: strip, DataRequired, Length(100).
func validateIncomeName(raw string) (string, fieldErrors) {
	return validateRequiredString("name", raw, true, 0, 100)
}

// handleIncomeEdit is POST /income/<id>/edit {name, amount, contributor?}.
func (s *Server) handleIncomeEdit(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r)
	if !sess.Authenticated() {
		s.jsonError(w, http.StatusUnauthorized, msgNotALogin)
		return
	}
	incomeID, ok := pathInt(w, r, "id")
	if !ok {
		return
	}
	income, _, err := s.ownedIncome(r.Context(), sess.UserID(), incomeID)
	if err != nil {
		s.internalError(w, err)
		return
	}
	if income == nil {
		s.jsonError(w, http.StatusNotFound, msgNotFound)
		return
	}

	var body map[string]any
	if err := decodeJSON(r, &body); err != nil {
		s.jsonError(w, http.StatusBadRequest, msgInvalidJSON)
		return
	}

	fe := fieldErrors{}
	nameRaw, _ := jsonStringField(body["name"])
	name, nameFE := validateIncomeName(nameRaw)
	for field, messages := range nameFE {
		for _, message := range messages {
			fe.add(field, message)
		}
	}
	amountRaw, _ := jsonStringField(body["amount"])
	amount, amountFE := validateAmount(amountRaw)
	for field, messages := range amountFE {
		for _, message := range messages {
			fe.add(field, message)
		}
	}
	var contributor any
	if raw, present := body["contributor"]; present && raw != nil {
		if contributorValue, ok, contributorFE := validateOptionalString("contributor", jsonStringOrEmpty(raw), 50); !ok {
			for field, messages := range contributorFE {
				for _, message := range messages {
					fe.add(field, message)
				}
			}
		} else if contributorValue != "" {
			value := contributorValue
			contributor = &value
		}
	}
	if !fe.empty() {
		s.jsonFieldError(w, http.StatusBadRequest, "Validation failed.", fe)
		return
	}

	if _, err := s.db.ExecContext(r.Context(),
		"UPDATE income SET name = ?, amount = ?, contributor = ? WHERE id = ?",
		name, amount, contributor, income.ID); err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleIncomeDelete is POST /income/<id>/delete: unlink bills first.
func (s *Server) handleIncomeDelete(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r)
	if !sess.Authenticated() {
		s.jsonError(w, http.StatusUnauthorized, msgNotALogin)
		return
	}
	incomeID, ok := pathInt(w, r, "id")
	if !ok {
		return
	}
	income, _, err := s.ownedIncome(r.Context(), sess.UserID(), incomeID)
	if err != nil {
		s.internalError(w, err)
		return
	}
	if income == nil {
		s.jsonError(w, http.StatusNotFound, msgNotFound)
		return
	}

	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		s.internalError(w, err)
		return
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(r.Context(), `
		UPDATE bill SET linked_income_id = NULL, transfer_account_id = NULL
		WHERE linked_income_id = ?`, income.ID); err != nil {
		s.internalError(w, err)
		return
	}
	if _, err := tx.ExecContext(r.Context(), "DELETE FROM income WHERE id = ?", income.ID); err != nil {
		s.internalError(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
