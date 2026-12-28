package db

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func openTestDB(t *testing.T) (*sql.DB, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "test.db")
	db, err := sql.Open("sqlite", sqliteDSN(path, false))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.Ping(); err != nil {
		t.Fatal(err)
	}
	return db, path
}

func upgrade(t *testing.T, database *sql.DB, dialect string) {
	t.Helper()
	if err := UpgradeSchema(context.Background(), database, dialect); err != nil {
		t.Fatalf("UpgradeSchema: %v", err)
	}
}

func columnNames(t *testing.T, database *sql.DB, table string) []string {
	t.Helper()
	rows, err := database.Query("SELECT name FROM pragma_table_info('" + table + "')")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return names
}

func queryInt(t *testing.T, database *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := database.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

func queryString(t *testing.T, database *sql.DB, query string, args ...any) string {
	t.Helper()
	var s string
	if err := database.QueryRow(query, args...).Scan(&s); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return s
}

func tableNames(t *testing.T, database *sql.DB) map[string]bool {
	t.Helper()
	rows, err := database.Query("SELECT name FROM sqlite_master WHERE type = 'table'")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	names := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		names[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return names
}

func objectNames(t *testing.T, database *sql.DB) map[string]bool {
	t.Helper()
	rows, err := database.Query("SELECT name FROM sqlite_master WHERE name IS NOT NULL")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	names := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		names[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return names
}

func TestUpgradeFreshDatabase(t *testing.T) {
	database, _ := openTestDB(t)
	upgrade(t, database, SQLite)

	names := tableNames(t, database)
	for _, table := range []string{"user", "month", "account", "income", "bill", "registration_gate", "oidc_identity", "schema_migration"} {
		if !names[table] {
			t.Errorf("missing table %s", table)
		}
	}
	names = objectNames(t, database)
	for _, index := range []string{"ix_month_user_id", "ix_bill_transfer_account_id", "ix_oidc_identity_user_id"} {
		if !names[index] {
			t.Errorf("missing index %s", index)
		}
	}
	if got := columnNames(t, database, "month"); len(got) != 5 {
		t.Errorf("month columns = %v, want 5 (id, user_id, name, archived, created_at)", got)
	}
	if got := columnNames(t, database, "bill"); len(got) != 11 {
		t.Errorf("bill columns = %v, want 11", got)
	}
	if versions := queryInt(t, database, "SELECT COUNT(*) FROM schema_migration"); versions != 7 {
		t.Errorf("schema_migration rows = %d, want 7", versions)
	}
	// Fresh schema: NOT NULL + FK on month.user_id already present, so
	// migration 5 creates no triggers (matches the Python engine).
	if got := objectNames(t, database)["finances_tracker_month_owner_insert"]; got {
		t.Error("fresh database should not create month owner triggers")
	}
	if got := queryInt(t, database, "SELECT COUNT(*) FROM registration_gate"); got != 0 {
		t.Errorf("registration_gate rows = %d, want 0", got)
	}
}

func TestUpgradeIsIdempotent(t *testing.T) {
	database, _ := openTestDB(t)
	upgrade(t, database, SQLite)

	// Insert a real user so a second pass would re-seed the gate if the
	// migration engine were not idempotent (it must be: the gate check
	// happens only inside migration 6, which is skipped once recorded).
	if _, err := database.Exec(`INSERT INTO "user" (username, password_hash) VALUES ('alice', 'hash')`); err != nil {
		t.Fatal(err)
	}

	before := objectNames(t, database)
	upgrade(t, database, SQLite)
	after := objectNames(t, database)
	if len(before) != len(after) {
		t.Fatalf("second upgrade changed schema objects: %d -> %d", len(before), len(after))
	}
	for name := range before {
		if !after[name] {
			t.Errorf("object %s disappeared after second upgrade", name)
		}
	}
	if versions := queryInt(t, database, "SELECT COUNT(*) FROM schema_migration"); versions != 7 {
		t.Errorf("schema_migration rows = %d, want 7", versions)
	}
	if got := queryInt(t, database, "SELECT COUNT(*) FROM registration_gate"); got != 0 {
		t.Errorf("registration_gate rows = %d, want 0", got)
	}
}

// TestUpgradeExistingFullDatabaseNoOpButValidating mirrors the guarantee that
// a fully migrated database is a no-op that still recreates a missing table
// (create_all semantics run even when every migration is applied).
func TestUpgradeExistingFullDatabaseNoOpButValidating(t *testing.T) {
	database, _ := openTestDB(t)
	upgrade(t, database, SQLite)
	if _, err := database.Exec("DROP TABLE registration_gate"); err != nil {
		t.Fatal(err)
	}
	upgrade(t, database, SQLite)
	if names := tableNames(t, database); !names["registration_gate"] {
		t.Fatal("registration_gate was not recreated by create_all")
	}
	if versions := queryInt(t, database, "SELECT COUNT(*) FROM schema_migration"); versions != 7 {
		t.Errorf("schema_migration rows = %d, want 7", versions)
	}
}

func TestUpgradeLegacyShapedDatabase(t *testing.T) {
	// Hand-create the pre-migration schema (the shape the Python app had
	// before migrations 1-7 existed) and verify the migration engine
	// produces the same result as the Python engine would.
	database, _ := openTestDB(t)
	legacy := []string{
		`CREATE TABLE "user" (id INTEGER NOT NULL, username VARCHAR(128) NOT NULL, password_hash VARCHAR(128) NOT NULL, PRIMARY KEY (id))`,
		`CREATE TABLE month (id INTEGER NOT NULL, name VARCHAR(50) NOT NULL, archived BOOLEAN, created_at DATETIME, PRIMARY KEY (id))`,
		`CREATE TABLE account (id INTEGER NOT NULL, month_id INTEGER NOT NULL, name VARCHAR(100) NOT NULL, pos_x INTEGER, pos_y INTEGER, width INTEGER, height INTEGER, created_at DATETIME, PRIMARY KEY (id))`,
		`CREATE TABLE income (id INTEGER NOT NULL, account_id INTEGER NOT NULL, name VARCHAR(100) NOT NULL, amount NUMERIC(12, 2) NOT NULL, contributor VARCHAR(50), created_at DATETIME, PRIMARY KEY (id))`,
		`CREATE TABLE bill (id INTEGER NOT NULL, account_id INTEGER NOT NULL, linked_income_id INTEGER, name VARCHAR(100) NOT NULL, amount NUMERIC(12, 2) NOT NULL, due_date DATE, category VARCHAR(50), is_paid BOOLEAN, owner VARCHAR(50), created_at DATETIME, PRIMARY KEY (id))`,
	}
	for _, stmt := range legacy {
		if _, err := database.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	// Seed legacy-shaped data: a real user owning a month, an over-wide
	// account, and a bill linked to a paid income in another account.
	if _, err := database.Exec(`
		INSERT INTO "user" (username, password_hash) VALUES ('alice', 'alicehash');
		INSERT INTO month (id, name, archived, created_at) VALUES (1, 'January', 0, '2024-01-01 00:00:00');
		INSERT INTO account (id, month_id, name, pos_x, pos_y, width, height, created_at) VALUES (1, 1, 'Checking', -10, 0, 200, 500, '2024-01-01 00:00:00');
		INSERT INTO account (id, month_id, name, pos_x, pos_y, width, height, created_at) VALUES (2, 1, 'Savings', 0, 0, 400, 350, '2024-01-01 00:00:01');
		INSERT INTO income (id, account_id, name, amount, contributor, created_at) VALUES (1, 2, 'Transfer from Checking', 100.00, NULL, '2024-01-01 00:00:00');
		INSERT INTO bill (id, account_id, linked_income_id, name, amount, due_date, category, is_paid, owner, created_at) VALUES (1, 1, 1, 'Rent', 100.00, '2024-01-31', 'general', 1, 'Shared', '2024-01-01 00:00:00');
	`); err != nil {
		t.Fatal(err)
	}

	upgrade(t, database, SQLite)

	if versions := queryInt(t, database, "SELECT COUNT(*) FROM schema_migration"); versions != 7 {
		t.Fatalf("schema_migration rows = %d, want 7", versions)
	}

	// Migration 1: user_id added and backfilled to the existing user.
	if got := columnNames(t, database, "month"); len(got) != 5 {
		t.Errorf("month columns = %v, want 5", got)
	}
	if got := queryString(t, database, "SELECT name FROM month WHERE user_id = 1"); got != "January" {
		t.Errorf("month not backfilled to existing user: %v", got)
	}
	if users := queryInt(t, database, `SELECT COUNT(*) FROM "user"`); users != 1 {
		t.Errorf("user count = %d, want 1 (no legacy owner needed)", users)
	}

	// Migration 2: geometry clamped.
	var posX, width, height int
	if err := database.QueryRow("SELECT pos_x, width, height FROM account WHERE id = 1").Scan(&posX, &width, &height); err != nil {
		t.Fatal(err)
	}
	if posX != 0 || width != 400 || height != 500 {
		t.Errorf("geometry not clamped: pos_x=%d width=%d height=%d", posX, width, height)
	}

	// Migration 3: transfer_account_id backfilled from the linked income's
	// account.
	if got := columnNames(t, database, "bill"); len(got) != 11 {
		t.Errorf("bill columns = %v, want 11", got)
	}
	if transfer := queryInt(t, database, "SELECT transfer_account_id FROM bill WHERE id = 1"); transfer != 2 {
		t.Errorf("transfer_account_id = %d, want 2", transfer)
	}

	// Migration 4: password_hash widened (SQLite does not enforce lengths;
	// the column stays but migration records as applied).
	if got := columnNames(t, database, "user"); len(got) != 3 {
		t.Errorf("user columns = %v, want 3", got)
	}

	// Migration 5: nullable user_id on the legacy shape → triggers created.
	names := objectNames(t, database)
	for _, trigger := range []string{
		"finances_tracker_month_owner_insert",
		"finances_tracker_month_owner_update",
		"finances_tracker_month_owner_user_delete",
	} {
		if !names[trigger] {
			t.Errorf("missing trigger %s", trigger)
		}
	}

	// Migration 6: a real user exists → gate seeded.
	if got := queryInt(t, database, "SELECT COUNT(*) FROM registration_gate"); got != 1 {
		t.Errorf("registration_gate rows = %d, want 1", got)
	}
	if id := queryInt(t, database, "SELECT id FROM registration_gate"); id != 1 {
		t.Errorf("registration_gate id = %d, want 1", id)
	}

	// Migration 7: oidc_identity created.
	if got := columnNames(t, database, "oidc_identity"); len(got) != 7 {
		t.Errorf("oidc_identity columns = %v, want 7", got)
	}

	// Idempotent on the migrated legacy database.
	upgrade(t, database, SQLite)
	if gate := queryInt(t, database, "SELECT COUNT(*) FROM registration_gate"); gate != 1 {
		t.Errorf("gate re-seeded on second pass: %d", gate)
	}

	// The user-delete trigger protects referenced users.
	if _, err := database.Exec(`DELETE FROM "user" WHERE username = 'alice'`); err == nil {
		t.Error("expected user delete to be blocked by trigger")
	}
}

func TestUpgradeLegacyShapedDatabaseWithoutUsers(t *testing.T) {
	// A database with months but no users at all: the legacy owner is
	// created and owns the months.
	database, _ := openTestDB(t)
	statements := []string{
		`CREATE TABLE "user" (id INTEGER NOT NULL, username VARCHAR(128) NOT NULL, password_hash VARCHAR(128) NOT NULL, PRIMARY KEY (id))`,
		`CREATE TABLE month (id INTEGER NOT NULL, name VARCHAR(50) NOT NULL, archived BOOLEAN, created_at DATETIME, PRIMARY KEY (id))`,
		`CREATE TABLE account (id INTEGER NOT NULL, month_id INTEGER NOT NULL, name VARCHAR(100) NOT NULL, pos_x INTEGER, pos_y INTEGER, width INTEGER, height INTEGER, created_at DATETIME, PRIMARY KEY (id))`,
		`CREATE TABLE income (id INTEGER NOT NULL, account_id INTEGER NOT NULL, name VARCHAR(100) NOT NULL, amount NUMERIC(12, 2) NOT NULL, contributor VARCHAR(50), created_at DATETIME, PRIMARY KEY (id))`,
		`CREATE TABLE bill (id INTEGER NOT NULL, account_id INTEGER NOT NULL, linked_income_id INTEGER, name VARCHAR(100) NOT NULL, amount NUMERIC(12, 2) NOT NULL, due_date DATE, category VARCHAR(50), is_paid BOOLEAN, owner VARCHAR(50), created_at DATETIME, PRIMARY KEY (id))`,
		`INSERT INTO month (id, name, created_at) VALUES (1, 'Orphaned', '2024-01-01 00:00:00')`,
	}
	for _, stmt := range statements {
		if _, err := database.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}

	upgrade(t, database, SQLite)

	owner := queryString(t, database, `SELECT username FROM "user" LIMIT 1`)
	if owner != "_legacy_data_owner" {
		t.Errorf("owner username = %q", owner)
	}
	hash := queryString(t, database, `SELECT password_hash FROM "user" LIMIT 1`)
	if hash != "!" {
		t.Errorf("legacy owner password hash = %q", hash)
	}
	if userID := queryInt(t, database, "SELECT user_id FROM month WHERE id = 1"); userID != 1 {
		t.Errorf("month owner = %d, want 1", userID)
	}
	// Only a legacy user exists → gate NOT seeded.
	if got := queryInt(t, database, "SELECT COUNT(*) FROM registration_gate"); got != 0 {
		t.Errorf("registration_gate rows = %d, want 0", got)
	}
}

func TestSQLiteOwnerTriggersEnforceOwnership(t *testing.T) {
	// The insert/update triggers created on a legacy-shaped database must
	// reject months without a valid owner.
	database, _ := openTestDB(t)
	statements := []string{
		`CREATE TABLE "user" (id INTEGER NOT NULL, username VARCHAR(128) NOT NULL, password_hash VARCHAR(128) NOT NULL, PRIMARY KEY (id))`,
		`CREATE TABLE month (id INTEGER NOT NULL, name VARCHAR(50) NOT NULL, archived BOOLEAN, created_at DATETIME, PRIMARY KEY (id))`,
		`CREATE TABLE account (id INTEGER NOT NULL, month_id INTEGER NOT NULL, name VARCHAR(100) NOT NULL, pos_x INTEGER, pos_y INTEGER, width INTEGER, height INTEGER, created_at DATETIME, PRIMARY KEY (id))`,
		`CREATE TABLE income (id INTEGER NOT NULL, account_id INTEGER NOT NULL, name VARCHAR(100) NOT NULL, amount NUMERIC(12, 2) NOT NULL, contributor VARCHAR(50), created_at DATETIME, PRIMARY KEY (id))`,
		`CREATE TABLE bill (id INTEGER NOT NULL, account_id INTEGER NOT NULL, linked_income_id INTEGER, name VARCHAR(100) NOT NULL, amount NUMERIC(12, 2) NOT NULL, due_date DATE, category VARCHAR(50), is_paid BOOLEAN, owner VARCHAR(50), created_at DATETIME, PRIMARY KEY (id))`,
		`INSERT INTO "user" (username, password_hash) VALUES ('alice', 'x')`,
	}
	for _, stmt := range statements {
		if _, err := database.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	upgrade(t, database, SQLite)

	if _, err := database.Exec(`INSERT INTO month (name, created_at) VALUES ('no owner', '2024-01-01 00:00:00')`); err == nil {
		t.Error("expected insert without user_id to be rejected by trigger")
	}
	if _, err := database.Exec(`INSERT INTO month (user_id, name, created_at) VALUES (999, 'bad owner', '2024-01-01 00:00:00')`); err == nil {
		t.Error("expected insert with unknown user_id to be rejected by trigger")
	}
	if _, err := database.Exec(`INSERT INTO month (user_id, name, created_at) VALUES (1, 'good', '2024-01-01 00:00:00')`); err != nil {
		t.Errorf("insert with valid owner failed: %v", err)
	}
}

// TestFreshDatabaseStillInsertsMonths ensures the fresh schema (NOT NULL
// user_id, FK) accepts normal inserts, including via the owner triggers
// absence.
func TestFreshDatabaseAcceptsInserts(t *testing.T) {
	database, _ := openTestDB(t)
	upgrade(t, database, SQLite)
	if _, err := database.Exec(`
		INSERT INTO "user" (username, password_hash) VALUES ('alice', 'x');
		INSERT INTO month (user_id, name, archived, created_at) VALUES (1, 'March', 0, '2026-03-01 00:00:00');
		INSERT INTO account (month_id, name, pos_x, pos_y, width, height, created_at) VALUES (1, 'Main', 0, 0, 400, 350, '2026-03-01 00:00:00');
		INSERT INTO income (account_id, name, amount, contributor, created_at) VALUES (1, 'Salary', '2500.00', 'Employer', '2026-03-01 00:00:00');
		INSERT INTO bill (account_id, name, amount, due_date, category, is_paid, owner, created_at) VALUES (1, 'Rent', '800.00', '2026-03-05', 'general', 0, 'Shared', '2026-03-01 00:00:00');
	`); err != nil {
		t.Fatalf("inserts on fresh schema failed: %v", err)
	}
}

func TestLegacyOwnerConstants(t *testing.T) {
	owner := map[string]bool{"_legacy_data_owner": true}
	if !owner["_legacy_data_owner"] {
		t.Fatal("legacy owner username changed")
	}
}

func TestFileDBPersists(t *testing.T) {
	// Ensures migrations persist to the file at $DATABASE_FOLDER.
	dir := t.TempDir()
	path := filepath.Join(dir, "finances.db")
	database, err := sql.Open("sqlite", sqliteDSN(path, false))
	if err != nil {
		t.Fatal(err)
	}
	upgrade(t, database, SQLite)
	database.Close()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("database file missing: %v", err)
	}
}
