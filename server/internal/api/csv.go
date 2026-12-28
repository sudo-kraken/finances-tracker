package api

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/sudo-kraken/finances-tracker/server/internal/models"
)

// csvQuoteMode mirrors Python csv.writer's QUOTE_MINIMAL: quote a field
// when it contains the delimiter, the quotechar, or any character in the
// line terminator (\r or \n); escape embedded quotes by doubling. Note:
// Go's encoding/csv additionally quotes fields containing whitespace,
// which would break byte parity with the Flask export, hence this writer.
func csvMinimalField(field string) string {
	if strings.ContainsAny(field, ",\"\r\n") {
		return `"` + strings.ReplaceAll(field, `"`, `""`) + `"`
	}
	return field
}

func csvRow(fields ...string) string {
	quoted := make([]string, len(fields))
	for i, field := range fields {
		quoted[i] = csvMinimalField(field)
	}
	return strings.Join(quoted, ",") + "\r\n"
}

// csvText is _csv_text: keep user-entered labels from becoming spreadsheet
// formulas by prefixing a single quote.
func csvText(value string) string {
	if strings.TrimLeft(value, " \t\n\r\v\f") != "" {
		switch strings.TrimLeft(value, " \t\n\r\v\f")[0] {
		case '=', '+', '-', '@':
			return "'" + value
		}
	}
	return value
}

// handleExportMonth is GET /months/<id>/export.csv: byte-level parity with
// the Flask export (BOM, CRLF, minimal quoting, bills then incomes per
// account, accounts in created_at order).
func (s *Server) handleExportMonth(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r)
	if !sess.Authenticated() {
		// Python redirects to login (flask_login) — SPA clients get a 401.
		http.Redirect(w, r, "/login", http.StatusFound)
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

	accounts, err := s.loadAccountsForCSV(r.Context(), month.ID)
	if err != nil {
		s.internalError(w, err)
		return
	}

	// linked = {bill.linked_income_id for ... if bill.linked_income_id}
	linked := map[int64]bool{}
	for _, account := range accounts {
		for _, bill := range account.bills {
			if bill.linkedIncomeID.Valid {
				linked[bill.linkedIncomeID.Int64] = true
			}
		}
	}

	var builder strings.Builder
	builder.WriteString(csvRow("Account", "Type", "Name", "Owner or contributor", "Category", "Due", "Paid", "Amount"))
	for _, account := range accounts {
		name := csvText(account.name)
		for _, bill := range account.bills {
			rowType := "Bill"
			if bill.linkedIncomeID.Valid {
				rowType = "Transfer out"
			}
			due := ""
			if bill.dueDate.Valid && bill.dueDate.String != "" {
				due = bill.dueDate.String
				if len(due) > 10 {
					due = due[:10]
				}
			}
			paid := "No"
			if bill.isPaid.Bool {
				paid = "Yes"
			}
			builder.WriteString(csvRow(
				name,
				rowType,
				csvText(bill.name),
				csvText(bill.owner.String),
				csvText(bill.category.String),
				due,
				paid,
				bill.amount,
			))
		}
		for _, income := range account.incomes {
			rowType := "Income"
			if linked[income.id] {
				rowType = "Transfer in"
			}
			builder.WriteString(csvRow(
				name,
				rowType,
				csvText(income.name),
				csvText(income.contributor.String),
				"",
				"",
				"",
				income.amount,
			))
		}
	}

	body := []byte(builder.String())
	payload := make([]byte, 0, len(body)+3)
	payload = append(payload, 0xEF, 0xBB, 0xBF) // utf-8-sig BOM
	payload = append(payload, body...)

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=\"month-"+strconv.FormatInt(monthID, 10)+".csv\"")
	_, _ = w.Write(payload)
}

// csvRowData mirrors the raw rows used by the CSV export.
type csvRowData struct {
	id             int64
	name           string
	linkedIncomeID models.NullInt64
	amount         string
	dueDate        models.NullString
	category       models.NullString
	isPaid         models.NullBool
	owner          models.NullString
}

type csvAccountData struct {
	id      int64
	name    string
	bills   []csvRowData
	incomes []csvIncomeData
}

type csvIncomeData struct {
	id          int64
	name        string
	amount      string
	contributor models.NullString
}

// loadAccountsForCSV loads accounts (created_at, id) with bills and incomes
// in id order (the Python relationship iteration order).
func (s *Server) loadAccountsForCSV(ctx context.Context, monthID int64) ([]csvAccountData, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name FROM account WHERE month_id = ? ORDER BY created_at, id`, monthID)
	if err != nil {
		return nil, err
	}
	type accountStub struct {
		id   int64
		name string
	}
	var stubs []accountStub
	for rows.Next() {
		var stub accountStub
		if err := rows.Scan(&stub.id, &stub.name); err != nil {
			rows.Close()
			return nil, err
		}
		stubs = append(stubs, stub)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	accounts := make([]csvAccountData, 0, len(stubs))
	for _, stub := range stubs {
		account := csvAccountData{id: stub.id, name: stub.name}

		billRows, err := s.db.QueryContext(ctx, `
			SELECT id, linked_income_id, name, amount, due_date, category, is_paid, owner
			FROM bill WHERE account_id = ? ORDER BY id`, stub.id)
		if err != nil {
			return nil, err
		}
		for billRows.Next() {
			var bill csvRowData
			var amount any
			if err := billRows.Scan(&bill.id, &bill.linkedIncomeID, &bill.name, &amount,
				&bill.dueDate, &bill.category, &bill.isPaid, &bill.owner); err != nil {
				billRows.Close()
				return nil, err
			}
			bill.amount = normalizeAmountString(amount)
			account.bills = append(account.bills, bill)
		}
		if err := billRows.Err(); err != nil {
			billRows.Close()
			return nil, err
		}
		billRows.Close()

		incomeRows, err := s.db.QueryContext(ctx, `
			SELECT id, name, amount, contributor FROM income WHERE account_id = ? ORDER BY id`, stub.id)
		if err != nil {
			return nil, err
		}
		for incomeRows.Next() {
			var income csvIncomeData
			var amount any
			if err := incomeRows.Scan(&income.id, &income.name, &amount, &income.contributor); err != nil {
				incomeRows.Close()
				return nil, err
			}
			income.amount = normalizeAmountString(amount)
			account.incomes = append(account.incomes, income)
		}
		if err := incomeRows.Err(); err != nil {
			incomeRows.Close()
			return nil, err
		}
		incomeRows.Close()

		accounts = append(accounts, account)
	}
	return accounts, nil
}
