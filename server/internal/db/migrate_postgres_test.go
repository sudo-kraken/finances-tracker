package db

import (
	"context"
	"database/sql"
	"os"
	"testing"
)

// TestUpgradePostgresWhenAvailable exercises the full upgrade path plus the
// application's own INSERT statements against a real PostgreSQL server.
// CI sets TEST_POSTGRES_URL to a disposable database; locally the test skips.
func TestUpgradePostgresWhenAvailable(t *testing.T) {
	url := os.Getenv("TEST_POSTGRES_URL")
	if url == "" {
		t.Skip("TEST_POSTGRES_URL not set")
	}
	database, err := sql.Open("postgres", url)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer database.Close()
	if err := database.Ping(); err != nil {
		t.Skipf("postgres unreachable: %v", err)
	}

	ctx := context.Background()
	if err := UpgradeSchema(ctx, database, Postgres); err != nil {
		t.Fatalf("UpgradeSchema: %v", err)
	}
	if err := UpgradeSchema(ctx, database, Postgres); err != nil {
		t.Fatalf("UpgradeSchema (idempotent): %v", err)
	}

	// The application relies on identity defaults for every primary key:
	// insert without ids exactly like the handlers do.
	var userID int64
	if err := database.QueryRowContext(ctx,
		`INSERT INTO "user" (username, password_hash) VALUES ($1, $2) RETURNING id`,
		"pg-smoke", "scrypt:32768:8:1$smoketestsalt$abc").Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	var monthID int64
	if err := database.QueryRowContext(ctx,
		`INSERT INTO month (user_id, name, archived, created_at) VALUES ($1, $2, $3, $4) RETURNING id`,
		userID, "PG Smoke", false, "2026-01-01 00:00:00").Scan(&monthID); err != nil {
		t.Fatalf("insert month: %v", err)
	}
	var accountID int64
	if err := database.QueryRowContext(ctx,
		`INSERT INTO account (month_id, name, pos_x, pos_y, width, height, created_at) VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id`,
		monthID, "Main", 0, 0, 400, 350, "2026-01-01 00:00:00").Scan(&accountID); err != nil {
		t.Fatalf("insert account: %v", err)
	}
	var incomeID int64
	if err := database.QueryRowContext(ctx,
		`INSERT INTO income (account_id, name, amount, contributor, created_at) VALUES ($1, $2, $3, $4, $5) RETURNING id`,
		accountID, "Salary", "2000.00", "Joe", "2026-01-01 00:00:00").Scan(&incomeID); err != nil {
		t.Fatalf("insert income: %v", err)
	}
	if _, err := database.ExecContext(ctx,
		`INSERT INTO bill (account_id, linked_income_id, transfer_account_id, name, amount, due_date, category, is_paid, owner, created_at)
		 VALUES ($1, $2, NULL, $3, $4, $5, $6, $7, $8, $9)`,
		accountID, incomeID, "Rent", "500.50", "2026-01-31", "housing", true, "Joe", "2026-01-01 00:00:00"); err != nil {
		t.Fatalf("insert bill: %v", err)
	}

	var count int
	if err := database.QueryRowContext(ctx, `SELECT COUNT(*) FROM bill`).Scan(&count); err != nil {
		t.Fatalf("count bills: %v", err)
	}
	if count != 1 {
		t.Errorf("bills = %d, want 1", count)
	}

	// Leave the disposable database clean for the next run.
	for _, stmt := range []string{
		`DROP TABLE bill`,
		`DROP TABLE income`,
		`DROP TABLE account`,
		`DROP TABLE oidc_identity`,
		`DROP TABLE month`,
		`DROP TABLE registration_gate`,
		`DROP TABLE schema_migration`,
		`DROP TABLE "user"`,
	} {
		if _, err := database.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("cleanup %q: %v", stmt, err)
		}
	}
}
