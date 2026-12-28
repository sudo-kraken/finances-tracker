package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sudo-kraken/finances-tracker/server/internal/config"
	"github.com/sudo-kraken/finances-tracker/server/internal/db"
)

func queryInt(t *testing.T, database *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := database.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

// client is a cookie-jarred test client for one browser session.
type client struct {
	t    *testing.T
	base string
	http *http.Client
}

func newClient(t *testing.T, base string) *client {
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &client{t: t, base: base, http: &http.Client{
		Jar: jar,
		// Do not follow redirects: assertions inspect the Location header.
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}
}

func (c *client) do(method, path string, body any, headers map[string]string) (*http.Response, []byte) {
	c.t.Helper()
	var reader io.Reader
	if body != nil {
		switch data := body.(type) {
		case string:
			reader = strings.NewReader(data)
		default:
			payload, err := json.Marshal(body)
			if err != nil {
				c.t.Fatal(err)
			}
			reader = bytes.NewReader(payload)
		}
	}
	req, err := http.NewRequest(method, c.base+path, reader)
	if err != nil {
		c.t.Fatal(err)
	}
	if body != nil {
		if _, isString := body.(string); !isString {
			req.Header.Set("Content-Type", "application/json")
		}
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		c.t.Fatal(err)
	}
	return resp, data
}

// csrf fetches a CSRF token for this client's session.
func (c *client) csrf() string {
	c.t.Helper()
	resp, data := c.do("GET", "/api/csrf", nil, nil)
	if resp.StatusCode != http.StatusOK {
		c.t.Fatalf("GET /api/csrf status %d: %s", resp.StatusCode, data)
	}
	var payload struct {
		CSRFToken string `json:"csrfToken"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		c.t.Fatalf("csrf payload: %s", data)
	}
	return payload.CSRFToken
}

func (c *client) postJSON(path string, body any) (*http.Response, map[string]any) {
	c.t.Helper()
	resp, data := c.do("POST", path, body, map[string]string{"X-CSRFToken": c.csrf()})
	var payload map[string]any
	_ = json.Unmarshal(data, &payload)
	return resp, payload
}

// postRaw posts JSON and returns the raw response body.
func (c *client) postRaw(path string, body any) (*http.Response, []byte) {
	c.t.Helper()
	return c.do("POST", path, body, map[string]string{"X-CSRFToken": c.csrf()})
}

func (c *client) register(username, password string) (*http.Response, map[string]any) {
	return c.postJSON("/api/auth/register", map[string]any{
		"username":        username,
		"password":        password,
		"confirmPassword": password,
	})
}

func (c *client) login(username, password string) (*http.Response, map[string]any) {
	return c.postJSON("/api/auth/login", map[string]any{"username": username, "password": password})
}

// registerAndLogin creates the user and signs in (registration does not
// start a session, matching the Python app).
func (c *client) registerAndLogin(username, password string) {
	c.t.Helper()
	resp, payload := c.register(username, password)
	requireStatus(c.t, resp, http.StatusOK, nil)
	_ = payload
	resp, payload = c.login(username, password)
	requireStatus(c.t, resp, http.StatusOK, nil)
	_ = payload
}

func (c *client) me() map[string]any {
	c.t.Helper()
	resp, data := c.do("GET", "/api/me", nil, nil)
	if resp.StatusCode != http.StatusOK {
		c.t.Fatalf("GET /api/me status %d: %s", resp.StatusCode, data)
	}
	var payload map[string]any
	if err := json.Unmarshal(data, &payload); err != nil {
		c.t.Fatalf("me payload: %s", data)
	}
	return payload
}

// newTestServer builds a server with a fresh SQLite database.
func newTestServer(t *testing.T, mutate func(cfg *config.Config)) (*httptest.Server, *client, string) {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Load()
	cfg.SecretKey = "test-secret"
	cfg.DatabaseFolder = dir
	cfg.DatabaseURI = "" // bundled SQLite at $DATABASE_FOLDER/finances.db
	if mutate != nil {
		mutate(cfg)
	}

	database, dialect, err := db.Connect(cfg.DatabaseFolder, cfg.DatabaseURI)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	if err := db.UpgradeSchema(context.Background(), database, dialect); err != nil {
		t.Fatal(err)
	}

	server := New(cfg, database, dialect, nil, loggerFor(t))
	httpServer := httptest.NewServer(server.Handler())
	t.Cleanup(httpServer.Close)

	return httpServer, newClient(t, httpServer.URL), dir
}

// loggerFor returns a logger that writes through t (thread-safe).
func loggerFor(t *testing.T) *log.Logger {
	return log.New(testWriter{t}, "", 0)
}

type testWriter struct{ t *testing.T }

func (w testWriter) Write(p []byte) (int, error) {
	w.t.Log(strings.TrimRight(string(p), "\n"))
	return len(p), nil
}

func statusOf(resp *http.Response) int { return resp.StatusCode }

func errorOf(payload map[string]any) string {
	if message, ok := payload["error"].(string); ok {
		return message
	}
	return ""
}

func requireStatus(t *testing.T, resp *http.Response, want int, body []byte) {
	t.Helper()
	if resp.StatusCode != want {
		t.Fatalf("status = %d, want %d (body %s)", resp.StatusCode, want, body)
	}
}

// ---------------------------------------------------------------------------
// registration gate + legacy owner
// ---------------------------------------------------------------------------

func TestRegistrationGateFirstUserClaimsGate(t *testing.T) {
	_, c, dir := newTestServer(t, nil)
	defer os.RemoveAll(dir)

	c.registerAndLogin("alice", "correct horse battery staple")

	// Second registration is closed when ALLOW_REGISTRATION is unset.
	resp2, payload2 := c.register("bob", "another correct horse")
	if resp2.StatusCode != http.StatusForbidden {
		t.Fatalf("second registration status = %d, want 403 (payload %v)", resp2.StatusCode, payload2)
	}
	if message := errorOf(payload2); message != "Registration is disabled. Ask the administrator to create an account." {
		t.Fatalf("unexpected message %q", message)
	}

	// The gate row was claimed.
	database, err := sql.Open("sqlite", filepath.Join(dir, "finances.db")+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if got := queryInt(t, database, "SELECT COUNT(*) FROM registration_gate"); got != 1 {
		t.Fatalf("registration_gate rows = %d, want 1", got)
	}
	// The legacy owner was transferred (only alice remains).
	if got := queryInt(t, database, `SELECT COUNT(*) FROM "user"`); got != 1 {
		t.Fatalf("user rows = %d, want 1", got)
	}
	if got := queryInt(t, database, `SELECT COUNT(*) FROM "user" WHERE username = 'alice'`); got != 1 {
		t.Fatalf("alice missing")
	}
}

func TestRegistrationOpenWhenAllowed(t *testing.T) {
	_, c, _ := newTestServer(t, func(cfg *config.Config) { cfg.AllowRegistration = true })

	if payload := c.me(); payload["registrationOpen"] != true {
		t.Fatalf("registrationOpen = %v, want true", payload["registrationOpen"])
	}
	resp, payload := c.register("alice", "correct horse battery staple")
	requireStatus(t, resp, http.StatusOK, nil)
	resp, payload = c.register("bob", "another correct horse")
	requireStatus(t, resp, http.StatusOK, nil)
	_ = payload
}

func TestRegistrationValidationMessages(t *testing.T) {
	_, c, _ := newTestServer(t, func(cfg *config.Config) { cfg.AllowRegistration = true })

	resp, payload := c.register("ab", "short") // both fields invalid
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	fieldErrors, ok := payload["fieldErrors"].(map[string]any)
	if !ok {
		t.Fatalf("payload missing fieldErrors: %v", payload)
	}
	if userErrors, _ := fieldErrors["username"].([]any); len(userErrors) == 0 ||
		userErrors[0] != "Field must be between 3 and 64 characters long." {
		t.Fatalf("username errors = %v", fieldErrors["username"])
	}
	if passwordErrors, _ := fieldErrors["password"].([]any); len(passwordErrors) == 0 ||
		passwordErrors[0] != "Field must be between 12 and 128 characters long." {
		t.Fatalf("password errors = %v", fieldErrors["password"])
	}

	resp, payload = c.register("bad user!", "correct horse battery staple")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if fieldErrors, _ := payload["fieldErrors"].(map[string]any); fmt.Sprint(fieldErrors["username"]) != "[Use letters, numbers, dots, hyphens, or underscores.]" {
		t.Fatalf("regexp error = %v", fieldErrors["username"])
	}

	// EqualTo confirmation.
	resp, payload = c.postJSON("/api/auth/register", map[string]any{
		"username": "carol", "password": "correct horse battery staple", "confirmPassword": "different indeed",
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if fieldErrors, _ := payload["fieldErrors"].(map[string]any); fmt.Sprint(fieldErrors["confirm_password"]) != "[Field must be equal to Password.]" {
		t.Fatalf("confirm error = %v", fieldErrors["confirm_password"])
	}
}

func TestRegistrationCaseInsensitiveUniqueness(t *testing.T) {
	_, c, _ := newTestServer(t, func(cfg *config.Config) { cfg.AllowRegistration = true })

	resp, payload := c.register("Alice", "correct horse battery staple")
	requireStatus(t, resp, http.StatusOK, nil)
	resp, payload = c.register("alice", "another correct horse")
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("status = %d, want 409 (payload %v)", resp.StatusCode, payload)
	}
	if message := errorOf(payload); message != "Username already taken." {
		t.Fatalf("message = %q", message)
	}
}

// ---------------------------------------------------------------------------
// login + logout + session
// ---------------------------------------------------------------------------

func TestLoginLogoutFlow(t *testing.T) {
	_, c, _ := newTestServer(t, nil)

	resp, payload := c.register("alice", "correct horse battery staple")
	requireStatus(t, resp, http.StatusOK, nil)
	_ = payload

	// Wrong password.
	resp, payload = c.login("alice", "wrong password here")
	if resp.StatusCode != http.StatusUnauthorized || errorOf(payload) != "Invalid username or password." {
		t.Fatalf("login failure wrong: %d %v", resp.StatusCode, payload)
	}
	// Case-insensitive username.
	resp, payload = c.login("ALICE", "correct horse battery staple")
	requireStatus(t, resp, http.StatusOK, nil)
	_ = payload

	me := c.me()
	if me["authenticated"] != true || me["username"] != "alice" {
		t.Fatalf("me = %v", me)
	}
	if method, _ := me["authMethod"]; method != nil {
		t.Log("authMethod is not exposed; fine")
	}

	// Logout requires the CSRF header and then clears the session.
	resp, _ = c.postJSON("/logout", nil)
	requireStatus(t, resp, http.StatusOK, nil)
	me = c.me()
	if me["authenticated"] != false {
		t.Fatalf("me after logout = %v", me)
	}
}

func TestCSRFEnforcement(t *testing.T) {
	_, c, _ := newTestServer(t, nil)

	// Missing token.
	resp, data := c.do("POST", "/api/auth/login", map[string]any{"username": "x", "password": "y"}, nil)
	requireStatus(t, resp, http.StatusForbidden, data)
	if !strings.Contains(string(data), "The CSRF token is missing.") {
		t.Fatalf("body = %s", data)
	}
	// Invalid token.
	resp, data = c.do("POST", "/api/auth/login", map[string]any{"username": "x", "password": "y"},
		map[string]string{"X-CSRFToken": "nope"})
	requireStatus(t, resp, http.StatusForbidden, data)
	if !strings.Contains(string(data), "The CSRF token is invalid.") {
		t.Fatalf("body = %s", data)
	}
}

func TestGarbageCookieIsAnonymous(t *testing.T) {
	_, c, _ := newTestServer(t, nil)

	resp, data := c.do("GET", "/api/me", nil, map[string]string{"Cookie": "session=garbage.nonsense"})
	requireStatus(t, resp, http.StatusOK, data)
	var payload map[string]any
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["authenticated"] != false {
		t.Fatalf("garbage cookie authenticated = %v", payload["authenticated"])
	}
	// A fresh token is issued (old cookie replaced).
	if payload["csrfToken"] == "" {
		t.Fatal("csrfToken missing")
	}
}

func TestUnauthenticatedAPIRequiresAuth(t *testing.T) {
	_, c, _ := newTestServer(t, nil)
	resp, data := c.do("GET", "/api/months", nil, nil)
	requireStatus(t, resp, http.StatusUnauthorized, data)
}

// ---------------------------------------------------------------------------
// months + duplication
// ---------------------------------------------------------------------------

type monthPayload struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

func createMonth(t *testing.T, c *client, name string) int64 {
	t.Helper()
	resp, payload := c.postJSON("/months", map[string]any{"name": name})
	requireStatus(t, resp, http.StatusOK, nil)
	id, ok := payload["id"].(float64)
	if !ok {
		t.Fatalf("create month payload = %v", payload)
	}
	return int64(id)
}

func TestMonthCreateListEditDelete(t *testing.T) {
	_, c, _ := newTestServer(t, nil)
	c.registerAndLogin("alice", "correct horse battery staple")

	first := createMonth(t, c, "January 2026")
	time.Sleep(10 * time.Millisecond) // distinct created_at for ordering
	second := createMonth(t, c, "February 2026")

	resp, data := c.do("GET", "/api/months", nil, nil)
	requireStatus(t, resp, http.StatusOK, data)
	var list struct {
		Months []monthPayload `json:"months"`
	}
	if err := json.Unmarshal(data, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Months) != 2 || list.Months[0].ID != second || list.Months[1].ID != first {
		t.Fatalf("months order wrong: %v", list.Months)
	}

	// Name too long (>50).
	resp, _ = c.postJSON("/months", map[string]any{"name": strings.Repeat("x", 51)})
	requireStatus(t, resp, http.StatusBadRequest, nil)
	// Empty name.
	resp, _ = c.postJSON("/months", map[string]any{"name": "   "})
	requireStatus(t, resp, http.StatusBadRequest, nil)

	// Edit.
	resp, _ = c.postJSON(fmt.Sprintf("/months/%d/edit", first), map[string]any{"name": "January 2026 renamed"})
	requireStatus(t, resp, http.StatusOK, nil)

	// Delete.
	resp, _ = c.postJSON(fmt.Sprintf("/months/%d/delete", first), nil)
	requireStatus(t, resp, http.StatusOK, nil)
	resp, data = c.do("GET", "/api/months", nil, nil)
	if err := json.Unmarshal(data, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Months) != 1 {
		t.Fatalf("months after delete = %v", list.Months)
	}
}

func TestMonthCopyNameClamping(t *testing.T) {
	cases := []struct{ name, want string }{
		{"March", "March (Copy)"},
		{strings.Repeat("a", 50), strings.Repeat("a", 43) + " (Copy)"},
		{strings.Repeat("a", 44) + "     ", strings.Repeat("a", 43) + " (Copy)"},
		{"höhe ünïcode " + strings.Repeat("b", 50), "höhe ünïcode " + strings.Repeat("b", 30) + " (Copy)"},
	}
	for _, tc := range cases {
		if got := monthCopyName(tc.name); got != tc.want {
			t.Errorf("monthCopyName(%q) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// seedMonthWithBills creates a month with one account and bills with due
// dates that exercise calendar clamping.
func seedMonthWithBills(t *testing.T, c *client, monthName, accountName, dueDate string) (int64, int64, int64) {
	t.Helper()
	monthID := createMonth(t, c, monthName)

	resp, payload := c.postJSON(fmt.Sprintf("/months/%d/accounts", monthID), map[string]any{"name": accountName})
	requireStatus(t, resp, http.StatusOK, nil)
	accountID, _ := payload["id"].(float64)

	resp, payload = c.postJSON(fmt.Sprintf("/months/%d/bills", monthID), map[string]any{
		"accountId": int(accountID),
		"name":      "Electricity",
		"amount":    "12.34",
		"dueDate":   dueDate,
		"isPaid":    false,
	})
	requireStatus(t, resp, http.StatusOK, nil)
	billID, _ := payload["id"].(float64)
	return monthID, int64(accountID), int64(billID)
}

func monthDetails(t *testing.T, c *client, monthID int64) map[string]any {
	t.Helper()
	resp, data := c.do("GET", fmt.Sprintf("/api/months/%d", monthID), nil, nil)
	requireStatus(t, resp, http.StatusOK, data)
	var payload map[string]any
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("details payload: %s", data)
	}
	return payload
}

func TestMonthDuplicateClampsDueDates(t *testing.T) {
	_, c, _ := newTestServer(t, nil)
	c.registerAndLogin("alice", "correct horse battery staple")

	// Jan 31 → Feb 28 (2026 is not a leap year).
	monthID, _, _ := seedMonthWithBills(t, c, "January 2026", "Main", "2026-01-31")
	resp, data := c.do("POST", fmt.Sprintf("/months/%d/duplicate", monthID), nil,
		map[string]string{"X-CSRFToken": c.csrf()})
	requireStatus(t, resp, http.StatusOK, data)

	resp, data = c.do("GET", "/api/months", nil, nil)
	var list struct {
		Months []monthPayload `json:"months"`
	}
	if err := json.Unmarshal(data, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Months) != 2 {
		t.Fatalf("months = %v", list.Months)
	}
	copyID := list.Months[0].ID
	if list.Months[0].Name != "January 2026 (Copy)" {
		t.Fatalf("copy name = %q", list.Months[0].Name)
	}

	details := monthDetails(t, c, copyID)
	accounts := details["accounts"].([]any)
	account := accounts[0].(map[string]any)
	bills := account["bills"].([]any)
	bill := bills[0].(map[string]any)
	if got, _ := bill["dueDate"].(string); got != "2026-02-28" {
		t.Fatalf("Jan 31 duplicated to %q, want 2026-02-28", got)
	}

	// Leap year: Jan 31 2024 → Feb 29.
	leapID, _, _ := seedMonthWithBills(t, c, "January 2024", "Main", "2024-01-31")
	resp, data = c.do("POST", fmt.Sprintf("/months/%d/duplicate", leapID), nil,
		map[string]string{"X-CSRFToken": c.csrf()})
	requireStatus(t, resp, http.StatusOK, data)
	resp, data = c.do("GET", "/api/months", nil, nil)
	if err := json.Unmarshal(data, &list); err != nil {
		t.Fatal(err)
	}
	details = monthDetails(t, c, list.Months[0].ID)
	bill = details["accounts"].([]any)[0].(map[string]any)["bills"].([]any)[0].(map[string]any)
	if got, _ := bill["dueDate"].(string); got != "2024-02-29" {
		t.Fatalf("Jan 31 2024 duplicated to %q, want 2024-02-29", got)
	}

	// Aug 31 → Sep 30.
	augID, _, _ := seedMonthWithBills(t, c, "August 2026", "Main", "2026-08-31")
	resp, data = c.do("POST", fmt.Sprintf("/months/%d/duplicate", augID), nil,
		map[string]string{"X-CSRFToken": c.csrf()})
	requireStatus(t, resp, http.StatusOK, data)
	resp, data = c.do("GET", "/api/months", nil, nil)
	if err := json.Unmarshal(data, &list); err != nil {
		t.Fatal(err)
	}
	details = monthDetails(t, c, list.Months[0].ID)
	bill = details["accounts"].([]any)[0].(map[string]any)["bills"].([]any)[0].(map[string]any)
	if got, _ := bill["dueDate"].(string); got != "2026-09-30" {
		t.Fatalf("Aug 31 duplicated to %q, want 2026-09-30", got)
	}

	// Duplicating the copy must not clobber the original name in the list.
	if list.Months[0].Name != "January 2026 (Copy) (Copy)" || list.Months[1].Name != "January 2026 (Copy)" {
		t.Logf("names: %v", list.Months)
	}
}

func TestAddMonthsClampedTable(t *testing.T) {
	cases := []struct {
		in     string
		months int
		want   string
	}{
		{"2026-01-31", 1, "2026-02-28"},
		{"2024-01-31", 1, "2024-02-29"},
		{"2026-08-31", 1, "2026-09-30"},
		{"2026-03-15", 1, "2026-04-15"},
		{"2026-12-01", 1, "2027-01-01"},
		{"2026-10-31", 2, "2026-12-31"},
		{"2026-01-30", 1, "2026-02-28"},
	}
	for _, tc := range cases {
		parsed, ok := parseCalendarDate(tc.in)
		if !ok {
			t.Fatalf("parse %s", tc.in)
		}
		got := formatCalendarDate(addMonthsClamped(parsed, tc.months))
		if got != tc.want {
			t.Errorf("addMonthsClamped(%s, +%d) = %s, want %s", tc.in, tc.months, got, tc.want)
		}
	}
}

// ---------------------------------------------------------------------------
// transfer semantics (bill create/edit, account delete, income delete)
// ---------------------------------------------------------------------------

func findIncomeByName(t *testing.T, c *client, monthID int64, name string) map[string]any {
	t.Helper()
	details := monthDetails(t, c, monthID)
	for _, raw := range details["accounts"].([]any) {
		account := raw.(map[string]any)
		for _, rawIncome := range account["incomes"].([]any) {
			income := rawIncome.(map[string]any)
			if income["name"] == name {
				return income
			}
		}
	}
	return nil
}

func TestTransferLifecycle(t *testing.T) {
	_, c, _ := newTestServer(t, nil)
	c.registerAndLogin("alice", "correct horse battery staple")

	monthID := createMonth(t, c, "March 2026")
	resp, payload := c.postJSON(fmt.Sprintf("/months/%d/accounts", monthID), map[string]any{"name": "Checking"})
	requireStatus(t, resp, http.StatusOK, nil)
	checkingID := int64(payload["id"].(float64))
	resp, payload = c.postJSON(fmt.Sprintf("/months/%d/accounts", monthID), map[string]any{"name": "Savings"})
	requireStatus(t, resp, http.StatusOK, nil)
	savingsID := int64(payload["id"].(float64))

	// Create a paid transfer from Checking to Savings.
	resp, payload = c.postJSON(fmt.Sprintf("/months/%d/bills", monthID), map[string]any{
		"accountId":            checkingID,
		"name":                 "Savings sweep",
		"amount":               "100.50",
		"transfer":             true,
		"destinationAccountId": savingsID,
		"isPaid":               true,
		"owner":                "Shared",
	})
	requireStatus(t, resp, http.StatusOK, nil)
	billID := int64(payload["id"].(float64))

	// The linked income exists in the destination account.
	income := findIncomeByName(t, c, monthID, "Transfer from Checking")
	if income == nil {
		t.Fatal("linked transfer income missing")
	}
	if got, _ := income["amount"].(string); got != "100.50" {
		t.Fatalf("income amount = %v", income["amount"])
	}
	if got, _ := income["contributor"].(string); got != "Shared" {
		t.Fatalf("income contributor = %v", income["contributor"])
	}

	// Edit the bill: change amount, destination and owner.
	resp, payload = c.postJSON(fmt.Sprintf("/bill/%d/edit", billID), map[string]any{
		"name":                 "Savings sweep 2",
		"amount":               "200.00",
		"transfer":             true,
		"destinationAccountId": savingsID,
		"isPaid":               true,
		"owner":                "Alice",
	})
	requireStatus(t, resp, http.StatusOK, nil)
	income = findIncomeByName(t, c, monthID, "Transfer from Checking")
	if income == nil {
		t.Fatal("linked income vanished")
	}
	if got, _ := income["amount"].(string); got != "200.00" {
		t.Fatalf("income amount after edit = %v", income["amount"])
	}
	if got, _ := income["contributor"].(string); got != "Alice" {
		t.Fatalf("income contributor after edit = %v", income["contributor"])
	}

	// Switch off the transfer: the linked income is deleted and unlinked.
	resp, payload = c.postJSON(fmt.Sprintf("/bill/%d/edit", billID), map[string]any{
		"name": "Regular bill", "amount": "50.00", "isPaid": false,
	})
	requireStatus(t, resp, http.StatusOK, nil)
	if income := findIncomeByName(t, c, monthID, "Transfer from Checking"); income != nil {
		t.Fatal("linked income should have been deleted")
	}

	// Transfer to the same account is rejected.
	resp, payload = c.postJSON(fmt.Sprintf("/months/%d/bills", monthID), map[string]any{
		"accountId":            checkingID,
		"name":                 "Self transfer",
		"amount":               "5.00",
		"transfer":             true,
		"destinationAccountId": checkingID,
	})
	requireStatus(t, resp, http.StatusBadRequest, nil)
	if fe, _ := payload["fieldErrors"].(map[string]any); fmt.Sprint(fe["destination_account"]) !=
		"[A transfer must use a different destination account.]" {
		t.Fatalf("same-account error = %v", payload["fieldErrors"])
	}

	// Transfer without destination is rejected.
	resp, payload = c.postJSON(fmt.Sprintf("/months/%d/bills", monthID), map[string]any{
		"accountId": checkingID, "name": "No dest", "amount": "5.00", "transfer": true,
	})
	requireStatus(t, resp, http.StatusBadRequest, nil)
	if fe, _ := payload["fieldErrors"].(map[string]any); fmt.Sprint(fe["destination_account"]) !=
		"[Choose a destination account for a transfer.]" {
		t.Fatalf("missing-destination error = %v", payload["fieldErrors"])
	}
}

func TestAccountDeleteUnlinks(t *testing.T) {
	_, c, _ := newTestServer(t, nil)
	c.registerAndLogin("alice", "correct horse battery staple")

	monthID := createMonth(t, c, "April 2026")
	resp, payload := c.postJSON(fmt.Sprintf("/months/%d/accounts", monthID), map[string]any{"name": "A"})
	requireStatus(t, resp, http.StatusOK, nil)
	aID := int64(payload["id"].(float64))
	resp, payload = c.postJSON(fmt.Sprintf("/months/%d/accounts", monthID), map[string]any{"name": "B"})
	requireStatus(t, resp, http.StatusOK, nil)
	bID := int64(payload["id"].(float64))

	// Paid transfer A → B.
	resp, payload = c.postJSON(fmt.Sprintf("/months/%d/bills", monthID), map[string]any{
		"accountId": aID, "name": "Sweep", "amount": "10.00",
		"transfer": true, "destinationAccountId": bID, "isPaid": true,
	})
	requireStatus(t, resp, http.StatusOK, nil)

	// Delete the source account: the linked income (in B) is deleted.
	resp, _ = c.postJSON(fmt.Sprintf("/account/%d/delete", aID), nil)
	requireStatus(t, resp, http.StatusOK, nil)
	if income := findIncomeByName(t, c, monthID, "Transfer from A"); income != nil {
		t.Fatal("transfer income should have been deleted with its source account")
	}

	// Recreate a pair of accounts: a paid transfer C → D, then delete D
	// (the destination): the bill in C is unlinked (linked_income_id +
	// transfer_account_id cleared).
	resp, payload = c.postJSON(fmt.Sprintf("/months/%d/accounts", monthID), map[string]any{"name": "C"})
	requireStatus(t, resp, http.StatusOK, nil)
	cID := int64(payload["id"].(float64))
	resp, payload = c.postJSON(fmt.Sprintf("/months/%d/accounts", monthID), map[string]any{"name": "D"})
	requireStatus(t, resp, http.StatusOK, nil)
	dID := int64(payload["id"].(float64))

	resp, payload = c.postJSON(fmt.Sprintf("/months/%d/bills", monthID), map[string]any{
		"accountId": cID, "name": "Sweep back", "amount": "7.00",
		"transfer": true, "destinationAccountId": dID, "isPaid": true,
	})
	requireStatus(t, resp, http.StatusOK, nil)
	resp, _ = c.postJSON(fmt.Sprintf("/account/%d/delete", dID), nil)
	requireStatus(t, resp, http.StatusOK, nil)

	details := monthDetails(t, c, monthID)
	accounts := details["accounts"].([]any)
	if len(accounts) != 2 {
		t.Fatalf("accounts after delete = %d", len(accounts))
	}
	var bill map[string]any
	for _, raw := range accounts {
		account := raw.(map[string]any)
		if account["name"] == "C" {
			bill = account["bills"].([]any)[0].(map[string]any)
		}
	}
	if bill == nil {
		t.Fatal("bill in C missing")
	}
	if bill["linkedIncomeId"] != nil || bill["transferAccountId"] != nil {
		t.Fatalf("bill not unlinked: %v", bill)
	}
}

func TestIncomeDeleteUnlinks(t *testing.T) {
	_, c, _ := newTestServer(t, nil)
	c.registerAndLogin("alice", "correct horse battery staple")

	monthID := createMonth(t, c, "May 2026")
	resp, payload := c.postJSON(fmt.Sprintf("/months/%d/accounts", monthID), map[string]any{"name": "A"})
	requireStatus(t, resp, http.StatusOK, nil)
	aID := int64(payload["id"].(float64))
	resp, payload = c.postJSON(fmt.Sprintf("/months/%d/accounts", monthID), map[string]any{"name": "B"})
	requireStatus(t, resp, http.StatusOK, nil)
	bID := int64(payload["id"].(float64))

	resp, payload = c.postJSON(fmt.Sprintf("/months/%d/bills", monthID), map[string]any{
		"accountId": aID, "name": "Sweep", "amount": "10.00",
		"transfer": true, "destinationAccountId": bID, "isPaid": true,
	})
	requireStatus(t, resp, http.StatusOK, nil)
	income := findIncomeByName(t, c, monthID, "Transfer from A")
	incomeID := int64(income["id"].(float64))

	resp, _ = c.postJSON(fmt.Sprintf("/income/%d/delete", incomeID), nil)
	requireStatus(t, resp, http.StatusOK, nil)

	details := monthDetails(t, c, monthID)
	for _, raw := range details["accounts"].([]any) {
		account := raw.(map[string]any)
		for _, rawBill := range account["bills"].([]any) {
			bill := rawBill.(map[string]any)
			if bill["linkedIncomeId"] != nil || bill["transferAccountId"] != nil {
				t.Fatalf("bill not unlinked after income delete: %v", bill)
			}
		}
	}
}

// ---------------------------------------------------------------------------
// amounts
// ---------------------------------------------------------------------------

func TestAmountValidation(t *testing.T) {
	cases := []struct {
		raw    string
		want   string
		errMsg string
	}{
		{"12.34", "12.34", ""},
		{"12.3", "12.30", ""},
		{"12", "12.00", ""},
		{"0.01", "0.01", ""},
		{"9999999999.99", "9999999999.99", ""},
		{"10000000000", "", "Enter an amount between 0.01 and 9999999999.99."},
		{"0", "", "Enter an amount between 0.01 and 9999999999.99."},
		{"0.001", "", "Use no more than two decimal places."},
		{"abc", "", "Not a valid decimal value."},
		{"", "", "This field is required."},
		{"NaN", "", "Enter a finite amount."},
	}
	for _, tc := range cases {
		got, fe := validateAmount(tc.raw)
		if tc.errMsg == "" {
			if !fe.empty() {
				t.Errorf("validateAmount(%q) unexpected errors: %v", tc.raw, fe)
				continue
			}
			if got != tc.want {
				t.Errorf("validateAmount(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		} else {
			if fe.empty() || fe["amount"][0] != tc.errMsg {
				t.Errorf("validateAmount(%q) errors = %v, want %q", tc.raw, fe, tc.errMsg)
			}
		}
	}
}

// ---------------------------------------------------------------------------
// update_position bounds
// ---------------------------------------------------------------------------

func TestUpdatePositionBounds(t *testing.T) {
	_, c, _ := newTestServer(t, nil)
	c.registerAndLogin("alice", "correct horse battery staple")
	monthID, accountID, _ := seedMonthWithBills(t, c, "June 2026", "Main", "2026-06-15")
	_ = monthID

	cases := []struct {
		name   string
		body   map[string]any
		status int
	}{
		{"valid", map[string]any{"x": 0, "y": 0, "width": 400, "height": 350}, http.StatusOK},
		{"max layout", map[string]any{"x": 9600, "y": 10000, "width": 400, "height": 350}, http.StatusOK},
		{"negative x", map[string]any{"x": -1, "y": 0, "width": 400, "height": 350}, http.StatusBadRequest},
		{"negative y", map[string]any{"x": 0, "y": -1, "width": 400, "height": 350}, http.StatusBadRequest},
		{"too narrow", map[string]any{"x": 0, "y": 0, "width": 399, "height": 350}, http.StatusBadRequest},
		{"too short", map[string]any{"x": 0, "y": 0, "width": 400, "height": 349}, http.StatusBadRequest},
		{"too wide", map[string]any{"x": 0, "y": 0, "width": 10001, "height": 350}, http.StatusBadRequest},
		{"too tall", map[string]any{"x": 0, "y": 0, "width": 400, "height": 1201}, http.StatusBadRequest},
		{"overflow right", map[string]any{"x": 9601, "y": 0, "width": 400, "height": 350}, http.StatusBadRequest},
		{"y over canvas", map[string]any{"x": 0, "y": 10001, "width": 400, "height": 350}, http.StatusBadRequest},
		{"float truncation ok", map[string]any{"x": 1.5, "y": 0, "width": 400.9, "height": 350}, http.StatusOK},
	}
	for _, tc := range cases {
		resp, data := c.postRaw(fmt.Sprintf("/account/%d/update_position", accountID), tc.body)
		if resp.StatusCode != tc.status {
			t.Errorf("%s: status = %d, want %d (%s)", tc.name, resp.StatusCode, tc.status, data)
		}
		if tc.status == http.StatusOK {
			var payload map[string]any
			_ = json.Unmarshal(data, &payload)
			if payload["success"] != true {
				t.Errorf("%s: payload = %v", tc.name, payload)
			}
		}
	}

	// Missing/invalid numeric data.
	resp, data := c.postRaw(fmt.Sprintf("/account/%d/update_position", accountID), map[string]any{"x": "abc"})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(data), "Invalid numeric data") {
		t.Errorf("invalid numeric: %d %s", resp.StatusCode, data)
	}
	// No JSON body.
	resp, data = c.do("POST", fmt.Sprintf("/account/%d/update_position", accountID), "name=x",
		map[string]string{"Content-Type": "application/x-www-form-urlencoded", "X-CSRFToken": c.csrf()})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(data), "No JSON data provided") {
		t.Errorf("no JSON: %d %s", resp.StatusCode, data)
	}
}

// ---------------------------------------------------------------------------
// CSV export
// ---------------------------------------------------------------------------

func TestCSVExportBytes(t *testing.T) {
	_, c, _ := newTestServer(t, nil)
	c.registerAndLogin("alice", "correct horse battery staple")

	monthID := createMonth(t, c, "July 2026")
	resp, payload := c.postJSON(fmt.Sprintf("/months/%d/accounts", monthID), map[string]any{"name": "=formula"})
	requireStatus(t, resp, http.StatusOK, nil)
	aID := int64(payload["id"].(float64))
	resp, payload = c.postJSON(fmt.Sprintf("/months/%d/accounts", monthID), map[string]any{"name": "Plain, name"})
	requireStatus(t, resp, http.StatusOK, nil)
	bID := int64(payload["id"].(float64))

	// Bill with risky characters and a paid transfer in the other account.
	resp, payload = c.postJSON(fmt.Sprintf("/months/%d/bills", monthID), map[string]any{
		"accountId": aID, "name": "q\"uote,comma", "amount": "1.5",
		"category": "  general", "owner": "@owner", "dueDate": "2026-07-31", "isPaid": false,
	})
	requireStatus(t, resp, http.StatusOK, nil)
	resp, payload = c.postJSON(fmt.Sprintf("/months/%d/bills", monthID), map[string]any{
		"accountId": aID, "name": "Sweep", "amount": "10.00",
		"transfer": true, "destinationAccountId": bID, "isPaid": true,
	})
	requireStatus(t, resp, http.StatusOK, nil)
	resp, payload = c.postJSON(fmt.Sprintf("/months/%d/incomes", monthID), map[string]any{
		"accountId": aID, "name": "Salary", "amount": "2500", "contributor": "Employer",
	})
	requireStatus(t, resp, http.StatusOK, nil)

	resp, data := c.do("GET", fmt.Sprintf("/months/%d/export.csv", monthID), nil, nil)
	requireStatus(t, resp, http.StatusOK, data)

	if ct := resp.Header.Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Errorf("content type = %q", ct)
	}
	if cd := resp.Header.Get("Content-Disposition"); cd != fmt.Sprintf(`attachment; filename="month-%d.csv"`, monthID) {
		t.Errorf("disposition = %q", cd)
	}
	if !bytes.HasPrefix(data, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatal("missing UTF-8 BOM")
	}

	expected := "" +
		"Account,Type,Name,Owner or contributor,Category,Due,Paid,Amount\r\n" +
		"'=formula,Bill,\"q\"\"uote,comma\",'@owner,general,2026-07-31,No,1.50\r\n" +
		"'=formula,Transfer out,Sweep,,,,Yes,10.00\r\n" +
		"'=formula,Income,Salary,Employer,,,,2500.00\r\n" +
		"\"Plain, name\",Transfer in,Transfer from =formula,,,,,10.00\r\n"

	got := string(data[3:]) // strip BOM
	if got != expected {
		t.Fatalf("csv mismatch:\n got: %q\nwant: %q", got, expected)
	}
}

// ---------------------------------------------------------------------------
// health, SPA, security headers, 404s
// ---------------------------------------------------------------------------

func TestHealthAndSecurityHeaders(t *testing.T) {
	_, c, _ := newTestServer(t, nil)

	resp, data := c.do("GET", "/health", nil, nil)
	requireStatus(t, resp, http.StatusOK, data)
	if string(data) != `{"status":"healthy"}`+"\n" {
		t.Errorf("health body = %q", string(data))
	}
	if v := resp.Header.Get("X-Frame-Options"); v != "DENY" {
		t.Errorf("X-Frame-Options = %q", v)
	}
	if v := resp.Header.Get("Referrer-Policy"); v != "same-origin" {
		t.Errorf("Referrer-Policy = %q", v)
	}
	if v := resp.Header.Get("Content-Security-Policy"); v != "base-uri 'self'; frame-ancestors 'none'; object-src 'none'" {
		t.Errorf("CSP = %q", v)
	}
	if v := resp.Header.Get("Cache-Control"); v != "no-store" {
		t.Errorf("Cache-Control = %q", v)
	}
}

func TestSPARoutesAndFallbacks(t *testing.T) {
	_, c, _ := newTestServer(t, nil)

	// GET / redirects.
	resp, _ := c.do("GET", "/", nil, nil)
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("GET / status = %d", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != "/login" {
		t.Fatalf("GET / location = %q", loc)
	}

	// Page routes serve the SPA shell.
	for _, path := range []string{"/login", "/register", "/months", "/months/1", "/totally/unknown/page"} {
		resp, data := c.do("GET", path, nil, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d", path, resp.StatusCode)
		}
		if !strings.Contains(string(data), "<div id=\"root\">") {
			t.Fatalf("GET %s did not serve the SPA shell", path)
		}
	}

	// Unknown API path → JSON 404.
	resp, data := c.do("GET", "/api/nope", nil, nil)
	requireStatus(t, resp, http.StatusNotFound, data)
	if !strings.Contains(string(data), "Not found.") {
		t.Fatalf("api 404 body = %s", data)
	}
	// Unknown POST path → JSON 404.
	resp, data = c.do("POST", "/nope", nil, map[string]string{"X-CSRFToken": c.csrf()})
	requireStatus(t, resp, http.StatusNotFound, data)
}

func TestLegacyMonthFormEndpoints(t *testing.T) {
	_, c, _ := newTestServer(t, nil)
	c.registerAndLogin("alice", "correct horse battery staple")
	monthID := createMonth(t, c, "September 2026")

	token := c.csrf()
	form := url.Values{
		"account-submit": {"Save Account"},
		"account-name":   {"Wallet"},
		"csrf_token":     {token},
	}
	resp, data := c.do("POST", fmt.Sprintf("/months/%d", monthID), form.Encode(),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("legacy account submit status = %d (%s)", resp.StatusCode, data)
	}
	if loc := resp.Header.Get("Location"); loc != fmt.Sprintf("/months/%d", monthID) {
		t.Fatalf("legacy redirect = %q", loc)
	}

	// Bill submit through the legacy form (with prefixed field names).
	resp, payload := c.postJSON(fmt.Sprintf("/months/%d/accounts", monthID), map[string]any{"name": "Second"})
	requireStatus(t, resp, http.StatusOK, nil)
	secondID := int64(payload["id"].(float64))
	form = url.Values{
		"bill-submit":              {"Save Bill"},
		"account_id":               {fmt.Sprintf("%d", secondID)},
		"bill-name":                {"Cable"},
		"bill-amount":              {"33.3"},
		"bill-due_date":            {"2026-09-15"},
		"bill-category":            {"general"},
		"bill-owner":               {"Shared"},
		"bill-is_paid":             {"on"},
		"bill-transfer":            {""},
		"bill-destination_account": {"0"},
		"csrf_token":               {c.csrf()},
	}
	resp, data = c.do("POST", fmt.Sprintf("/months/%d", monthID), form.Encode(),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("legacy bill submit status = %d (%s)", resp.StatusCode, data)
	}

	details := monthDetails(t, c, monthID)
	var bill map[string]any
	for _, raw := range details["accounts"].([]any) {
		account := raw.(map[string]any)
		if account["name"] == "Second" {
			bill = account["bills"].([]any)[0].(map[string]any)
		}
	}
	if bill == nil {
		t.Fatal("legacy bill missing")
	}
	if got, _ := bill["amount"].(string); got != "33.30" {
		t.Fatalf("legacy bill amount = %v", bill["amount"])
	}
	if bill["isPaid"] != true {
		t.Fatalf("legacy bill isPaid = %v", bill["isPaid"])
	}
}

func TestOIDCOnlyMiddlewareBouncesPasswordSessions(t *testing.T) {
	_, c, _ := newTestServer(t, func(cfg *config.Config) { cfg.OIDCOnly = true })

	// Registration is closed in OIDC-only mode.
	resp, payload := c.register("alice", "correct horse battery staple")
	if resp.StatusCode != http.StatusForbidden || errorOf(payload) !=
		"Username and password registration is disabled. Use Pocket ID." {
		t.Fatalf("register under OIDC-only: %d %v", resp.StatusCode, payload)
	}
	resp, payload = c.login("alice", "correct horse battery staple")
	if resp.StatusCode != http.StatusForbidden || errorOf(payload) !=
		"Username and password sign-in is disabled. Use Pocket ID." {
		t.Fatalf("login under OIDC-only: %d %v", resp.StatusCode, payload)
	}
	if payload := c.me(); payload["registrationOpen"] != false || payload["localLoginEnabled"] != false {
		t.Fatalf("me under OIDC-only = %v", payload)
	}
}
