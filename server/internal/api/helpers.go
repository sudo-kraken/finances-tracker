package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/sudo-kraken/finances-tracker/server/internal/models"
)

// fieldErrors carries per-field validation messages, mirroring the Python
// API contract {"error": ..., "fieldErrors": {"field": ["msg"]}}.
type fieldErrors map[string][]string

func (fe fieldErrors) add(field, message string) {
	fe[field] = append(fe[field], message)
}

func (fe fieldErrors) empty() bool { return len(fe) == 0 }

type errorResponse struct {
	Error       string      `json:"error,omitempty"`
	FieldErrors fieldErrors `json:"fieldErrors,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func (s *Server) jsonError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, errorResponse{Error: message})
}

func (s *Server) jsonFieldError(w http.ResponseWriter, status int, message string, fe fieldErrors) {
	if fe.empty() {
		s.jsonError(w, status, message)
		return
	}
	writeJSON(w, status, errorResponse{Error: message, FieldErrors: fe})
}

// ---------------------------------------------------------------------------
// validation messages (WTForms texts)
// ---------------------------------------------------------------------------

const (
	msgRequired     = "This field is required."
	msgInvalidJSON  = "Invalid JSON body."
	msgNotALogin    = "Authentication required."
	msgNotFound     = "Not found."
	msgInvalidDate  = "Not a valid date value."
	msgInvalidMoney = "Not a valid decimal value."
)

func lengthBetweenMessage(minimum, maximum int) string {
	return fmt.Sprintf("Field must be between %d and %d characters long.", minimum, maximum)
}

func lengthMaxMessage(maximum int) string {
	return fmt.Sprintf("Field must be at most %d characters long.", maximum)
}

const (
	msgRegexpUsername = "Use letters, numbers, dots, hyphens, or underscores."
	msgAmountRange    = "Enter an amount between 0.01 and 9999999999.99."
	msgAmountPlaces   = "Use no more than two decimal places."
	msgAmountFinite   = "Enter a finite amount."
	msgEqualToConfirm = "Field must be equal to Password."
)

func intToString(value int) string {
	return strconv.Itoa(value)
}

func strip(value string) string {
	return strings.TrimSpace(value)
}

func runeLen(value string) int { return utf8.RuneCountInString(value) }

// validateRequiredString applies the StringField validation chain:
// strip filter, DataRequired, Length(min..max). Empty values (after strip)
// fail when required; otherwise the stripped value is returned.
func validateRequiredString(field, raw string, required bool, minLen, maxLen int) (string, fieldErrors) {
	value := strip(raw)
	var fe fieldErrors
	if value == "" {
		if required {
			fe = fieldErrors{}
			fe.add(field, msgRequired)
		}
		return value, fe
	}
	if length := runeLen(value); length < minLen || length > maxLen {
		fe = fieldErrors{}
		if minLen > 0 && maxLen > 0 {
			fe.add(field, lengthBetweenMessage(minLen, maxLen))
		} else if maxLen > 0 {
			fe.add(field, lengthMaxMessage(maxLen))
		}
	}
	return value, fe
}

// validateOptionalString applies strip + Optional() + Length(max).
// Returns (value, valid=true) where value=="" means NULL.
func validateOptionalString(field, raw string, maxLen int) (string, bool, fieldErrors) {
	value := strip(raw)
	if value == "" {
		return "", true, nil
	}
	var fe fieldErrors
	if runeLen(value) > maxLen {
		fe = fieldErrors{}
		fe.add(field, lengthMaxMessage(maxLen))
		return "", false, fe
	}
	return value, true, nil
}

// ---------------------------------------------------------------------------
// amount handling (DecimalField + validate_currency_precision semantics)
// ---------------------------------------------------------------------------

// decimalValue represents digits * 10^exp exactly.
type decimalValue struct {
	digits string // decimal digits only (no sign, no dot)
	exp    int    // value = digits * 10^exp
	neg    bool
}

// parseDecimal accepts the same shapes as Python's Decimal() constructor:
// optional sign, digits with optional fraction and optional exponent.
func parseDecimal(raw string) (decimalValue, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return decimalValue{}, false
	}
	neg := false
	switch s[0] {
	case '+':
		s = s[1:]
	case '-':
		neg = true
		s = s[1:]
	}
	if s == "" {
		return decimalValue{}, false
	}

	// Split off a trailing exponent.
	sciExp := 0
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		expPart := s[i+1:]
		s = s[:i]
		value, ok := parseExponent(expPart)
		if !ok {
			return decimalValue{}, false
		}
		sciExp = value
	}
	if s == "" {
		return decimalValue{}, false
	}

	dv, ok := parseMantissa(s)
	if !ok {
		return decimalValue{}, false
	}
	dv.exp += sciExp
	dv.neg = neg
	return dv, true
}

func parseExponent(part string) (int, bool) {
	if part == "" {
		return 0, false
	}
	neg := false
	switch part[0] {
	case '+':
		part = part[1:]
	case '-':
		neg = true
		part = part[1:]
	}
	if part == "" {
		return 0, false
	}
	value := 0
	for _, r := range part {
		if r < '0' || r > '9' {
			return 0, false
		}
		value = value*10 + int(r-'0')
		if value > 1_000_000_000 { // avoid overflow on absurd exponents
			return 0, false
		}
	}
	if neg {
		value = -value
	}
	return value, true
}

// parseMantissa parses "[digits][.digits]".
func parseMantissa(s string) (decimalValue, bool) {
	dot := strings.IndexByte(s, '.')
	intPart := s
	fracPart := ""
	if dot >= 0 {
		intPart = s[:dot]
		fracPart = s[dot+1:]
		if strings.Contains(fracPart, ".") {
			return decimalValue{}, false
		}
	}
	if intPart == "" && fracPart == "" {
		return decimalValue{}, false
	}
	for _, r := range intPart {
		if r < '0' || r > '9' {
			return decimalValue{}, false
		}
	}
	for _, r := range fracPart {
		if r < '0' || r > '9' {
			return decimalValue{}, false
		}
	}
	digits := intPart + fracPart
	if digits == "" {
		return decimalValue{}, false
	}
	// Strip leading zeros (value-preserving) and fold trailing zeros into
	// the exponent.
	trimmed := strings.TrimLeft(digits, "0")
	if trimmed == "" {
		trimmed = "0"
	}
	exp := -len(fracPart)
	if trimmed != "0" {
		trailing := len(trimmed) - len(strings.TrimRight(trimmed, "0"))
		trimmed = strings.TrimRight(trimmed, "0")
		exp += trailing
	}
	return decimalValue{digits: trimmed, exp: exp}, true
}

// scaledInt returns digits * 10^(exp+scale), or ok=false when the result
// would not be an integer.
func (d decimalValue) scaledInt(scale int) (*big.Int, bool) {
	shift := d.exp + scale
	result := new(big.Int)
	result.SetString(d.digits, 10)
	if shift >= 0 {
		result.Mul(result, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(shift)), nil))
		return result, true
	}
	// Negative shift: only exact when digits end with enough zeros.
	divisor := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(-shift)), nil)
	remainder := new(big.Int)
	result.QuoRem(result, divisor, remainder)
	if remainder.Sign() != 0 {
		return nil, false
	}
	return result, true
}

// validateAmount ports the BillForm/IncomeForm amount validator chain:
// InputRequired, validate_currency_precision (finite, ≤ 2 decimals) and
// NumberRange(0.01..9999999999.99). Returns the canonical 2-decimal string.
func validateAmount(raw string) (string, fieldErrors) {
	lower := strings.ToLower(strings.TrimSpace(raw))
	if lower == "" {
		return "", fieldErrors{"amount": {msgRequired}}
	}
	value, ok := parseDecimal(raw)
	if !ok {
		// Python's Decimal parses NaN/Infinity (non-finite) but rejects
		// other malformed text with InvalidOperation.
		if isNonFinite(lower) {
			return "", fieldErrors{"amount": {msgAmountFinite}}
		}
		return "", fieldErrors{"amount": {msgInvalidMoney}}
	}
	// validate_currency_precision: exponent < -2 → error (checked before range).
	hundredths, exact := value.scaledInt(2)
	if !exact {
		return "", fieldErrors{"amount": {msgAmountPlaces}}
	}
	minimum := big.NewInt(1)            // 0.01 * 100
	maximum := big.NewInt(999999999999) // 9999999999.99 * 100
	if hundredths.Sign() < 0 || hundredths.Cmp(minimum) < 0 || hundredths.Cmp(maximum) > 0 {
		return "", fieldErrors{"amount": {msgAmountRange}}
	}
	return formatDecimal(value, 2), nil
}

// formatDecimal renders value with exactly `decimals` fraction digits.
func formatDecimal(d decimalValue, decimals int) string {
	digits := d.digits
	if digits == "" {
		digits = "0"
	}
	if strings.HasPrefix(digits, "-") {
		d.neg = true
		digits = digits[1:]
	}
	shift := d.exp + decimals
	if shift >= 0 {
		digits += strings.Repeat("0", shift)
	} else {
		cut := -shift
		if cut >= len(digits) {
			digits = "0"
		} else {
			digits = digits[:len(digits)-cut]
		}
	}
	digits = strings.TrimLeft(digits, "0")
	if digits == "" {
		digits = "0"
	}
	var builder strings.Builder
	if d.neg && digits != "0" {
		builder.WriteByte('-')
	}
	if decimals == 0 {
		builder.WriteString(digits)
		return builder.String()
	}
	if len(digits) <= decimals {
		builder.WriteString("0.")
		builder.WriteString(strings.Repeat("0", decimals-len(digits)))
		builder.WriteString(digits)
	} else {
		builder.WriteString(digits[:len(digits)-decimals])
		builder.WriteString(".")
		builder.WriteString(digits[len(digits)-decimals:])
	}
	return builder.String()
}

// normalizeAmountString converts a value read from the database into the
// canonical 2-decimal string (Python Decimal round-trip semantics).
func normalizeAmountString(value any) string {
	switch v := value.(type) {
	case nil:
		return "0.00"
	case []byte:
		return normalizeAmountString(string(v))
	case string:
		if d, ok := parseDecimal(v); ok {
			return formatDecimal(d, 2)
		}
		return "0.00"
	case int64:
		return fmt.Sprintf("%d.00", v)
	case float64:
		if d, ok := parseDecimal(strconv.FormatFloat(v, 'f', -1, 64)); ok {
			return formatDecimal(d, 2)
		}
		return "0.00"
	default:
		return "0.00"
	}
}

func isNonFinite(lower string) bool {
	switch strings.TrimLeft(lower, "+-") {
	case "nan", "inf", "infinity":
		return true
	default:
		return false
	}
}

// ---------------------------------------------------------------------------
// dates
// ---------------------------------------------------------------------------

// validateOptionalDate ports the DateField(format="%Y-%m-%d", Optional()).
func validateOptionalDate(field, raw string) (string, bool, fieldErrors) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", true, nil
	}
	parsed, err := parseDateOnly(value)
	if err != nil {
		return "", false, fieldErrors{field: {msgInvalidDate}}
	}
	return parsed, true, nil
}

func parseDateOnly(value string) (string, error) {
	// datetime.strptime("%Y-%m-%d") is strict about the shape.
	parts := strings.Split(value, "-")
	if len(parts) != 3 {
		return "", fmt.Errorf("bad date")
	}
	year, err := strconv.Atoi(parts[0])
	if err != nil {
		return "", err
	}
	month, err := strconv.Atoi(parts[1])
	if err != nil {
		return "", err
	}
	day, err := strconv.Atoi(parts[2])
	if err != nil {
		return "", err
	}
	if len(parts[1]) != 2 || len(parts[2]) != 2 {
		return "", fmt.Errorf("bad date fields")
	}
	if year < 1 || year > 9999 {
		return "", fmt.Errorf("bad year")
	}
	if month < 1 || month > 12 {
		return "", fmt.Errorf("bad month")
	}
	if day < 1 || day > daysInMonth(year, month) {
		return "", fmt.Errorf("bad day")
	}
	return fmt.Sprintf("%04d-%02d-%02d", year, month, day), nil
}

func daysInMonth(year, month int) int {
	switch month {
	case 1, 3, 5, 7, 8, 10, 12:
		return 31
	case 4, 6, 9, 11:
		return 30
	case 2:
		if year%4 == 0 && (year%100 != 0 || year%400 == 0) {
			return 29
		}
		return 28
	default:
		return 0
	}
}

// addMonthsClamped adds calendar months with Python's
// relativedelta(months=1) day-clamping: Jan 31 → Feb 28/29, Aug 31 → Sep 30.
// time.AddDate does NOT clamp (it overflows into the next month).
func addMonthsClamped(d calendarDate, months int) calendarDate {
	year := d.year
	month := d.month - 1 + months
	year += month / 12
	month = month % 12
	if month < 0 {
		month += 12
		year--
	}
	targetMonth := month + 1
	lastDay := daysInMonth(year, targetMonth)
	day := d.day
	if day > lastDay {
		day = lastDay
	}
	return calendarDate{year: year, month: targetMonth, day: day}
}

// calendarDate is a plain calendar date triple so duplicate_month can do
// day clamping without time-zone surprises (due dates are DATE columns).
type calendarDate struct {
	year, month, day int
}

func parseCalendarDate(value string) (calendarDate, bool) {
	if value == "" {
		return calendarDate{}, false
	}
	parsed, err := parseDateOnly(value)
	if err != nil {
		return calendarDate{}, false
	}
	year, _ := strconv.Atoi(parsed[0:4])
	month, _ := strconv.Atoi(parsed[5:7])
	day, _ := strconv.Atoi(parsed[8:10])
	return calendarDate{year: year, month: month, day: day}, true
}

func formatCalendarDate(d calendarDate) string {
	return fmt.Sprintf("%04d-%02d-%02d", d.year, d.month, d.day)
}

// ---------------------------------------------------------------------------
// JSON helpers
// ---------------------------------------------------------------------------

// decodeJSON parses a JSON object body. Non-JSON content types or malformed
// bodies return an error (Python get_json(silent=True) semantics are applied
// per-endpoint where relevant).
func decodeJSON(r *http.Request, target any) error {
	contentType := r.Header.Get("Content-Type")
	if contentType == "" || !strings.Contains(strings.ToLower(contentType), "json") {
		return errNotJSON
	}
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(target); err != nil {
		return err
	}
	return nil
}

var errNotJSON = fmt.Errorf("not a JSON body")

// jsonStringField reads a JSON value that may arrive as a string or a
// number (amounts are strings per the spec, but numbers are tolerated).
func jsonStringField(v any) (string, bool) {
	switch t := v.(type) {
	case string:
		return t, true
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64), true
	case json.Number:
		return t.String(), true
	default:
		return "", false
	}
}

// jsonIntField reads a JSON value like Python int(data.get("x")): floats
// truncate toward zero, numeric strings parse, nil/other types fail.
func jsonIntField(v any) (int64, bool) {
	switch t := v.(type) {
	case float64:
		if t != t || t > 1e18 || t < -1e18 { // NaN / out of int64 range
			return 0, false
		}
		return int64(t), true
	case json.Number:
		if f, err := t.Float64(); err == nil {
			return int64(f), true
		}
		return 0, false
	case string:
		parsed, err := strconv.ParseInt(strings.TrimSpace(t), 10, 64)
		if err != nil {
			return 0, false
		}
		return parsed, true
	default:
		return 0, false
	}
}

func jsonBoolField(v any) (bool, bool) {
	switch t := v.(type) {
	case bool:
		return t, true
	case float64:
		return t != 0, true
	case string:
		switch strings.ToLower(t) {
		case "y", "yes", "t", "true", "on", "1":
			return true, true
		case "n", "no", "f", "false", "off", "0", "":
			return false, true
		default:
			return false, false
		}
	default:
		return false, false
	}
}

// ---------------------------------------------------------------------------
// shared queries
// ---------------------------------------------------------------------------

func (s *Server) userByID(ctx context.Context, id int64) (*models.User, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id, username, password_hash FROM "user" WHERE id = ?`, id)
	var user models.User
	if err := row.Scan(&user.ID, &user.Username, &user.PasswordHash); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &user, nil
}

func (s *Server) userByNameInsensitive(ctx context.Context, username string) (*models.User, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, username, password_hash FROM "user" WHERE lower(username) = lower(?) LIMIT 1`, username)
	var user models.User
	if err := row.Scan(&user.ID, &user.Username, &user.PasswordHash); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &user, nil
}

// isUniqueViolation reports whether err is a unique-constraint failure on
// the current dialect.
func (s *Server) isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	message := err.Error()
	switch s.dialect {
	case "postgresql":
		// lib/pq wraps PostgreSQL error code 23505.
		return strings.Contains(message, "23505") || strings.Contains(message, "duplicate key value")
	case "mysql":
		return strings.Contains(message, "Error 1062") || strings.Contains(message, "Duplicate entry")
	default:
		return strings.Contains(message, "UNIQUE constraint failed")
	}
}

// addAmounts adds two canonical 2-decimal strings exactly.
func addAmounts(a, b string) string {
	da, okA := parseDecimal(a)
	db, okB := parseDecimal(b)
	if !okA || !okB {
		return "0.00"
	}
	// Scale both to exp = -2.
	ha, _ := da.scaledInt(2)
	hb, _ := db.scaledInt(2)
	return formatDecimal(decimalValue{digits: new(big.Int).Add(ha, hb).String(), exp: -2}, 2)
}

// subtractAmounts computes a - b on canonical 2-decimal strings exactly.
func subtractAmounts(a, b string) string {
	da, okA := parseDecimal(a)
	db, okB := parseDecimal(b)
	if !okA || !okB {
		return "0.00"
	}
	ha, _ := da.scaledInt(2)
	hb, _ := db.scaledInt(2)
	return formatDecimal(decimalValue{digits: new(big.Int).Sub(ha, hb).String(), exp: -2}, 2)
}

// insertReturningID executes an INSERT and returns the new row id.
// pgQuery is the PostgreSQL variant with " RETURNING id" applied; pass ""
// to reuse query.
func (s *Server) insertReturningID(ctx context.Context, query, pgQuery string, args ...any) (int64, error) {
	if s.dialect == "postgresql" {
		if pgQuery == "" {
			pgQuery = query + " RETURNING id"
		}
		var id int64
		if err := s.db.QueryRowContext(ctx, pgQuery, args...).Scan(&id); err != nil {
			return 0, err
		}
		return id, nil
	}
	result, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}
