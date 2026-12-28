package db

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/sudo-kraken/finances-tracker/server/internal/models"
)

// This file ports app/schema_migrations.py migrations 1-7 with identical
// SQL semantics. Every migration is guarded by table/column inspection so
// it is a no-op when the schema is already up to date.

// addMonthOwner is _add_month_owner: add month.user_id, index, backfill
// unowned months with the lowest user id (creating the legacy owner when no
// user exists at all).
func addMonthOwner(ctx context.Context, conn *dialectConn) error {
	tableNames, err := existingTables(ctx, conn)
	if err != nil {
		return err
	}
	if !tableNames["month"] || !tableNames["user"] {
		return nil
	}

	monthTable := quoteIdent(conn.dialect, "month")
	userTable := quoteIdent(conn.dialect, "user")
	userIDColumn := quoteIdent(conn.dialect, "user_id")
	idColumn := quoteIdent(conn.dialect, "id")

	columns, err := columnsOf(ctx, conn, "month")
	if err != nil {
		return err
	}
	if _, ok := columns["user_id"]; !ok {
		if _, err := conn.ExecContext(ctx,
			fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s INTEGER", monthTable, userIDColumn),
		); err != nil {
			return err
		}
	}

	if err := createIndexCheckfirst(ctx, conn, "ix_month_user_id", "month", "user_id"); err != nil {
		return err
	}

	var unowned int
	if err := conn.QueryRowContext(ctx,
		fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE %s IS NULL", monthTable, userIDColumn),
	).Scan(&unowned); err != nil {
		return err
	}
	if unowned == 0 {
		return nil
	}

	var ownerID sql.NullInt64
	if err := conn.QueryRowContext(ctx,
		fmt.Sprintf("SELECT %s FROM %s ORDER BY %s LIMIT 1", idColumn, userTable, idColumn),
	).Scan(&ownerID); err != nil && err != sql.ErrNoRows {
		return err
	}

	if !ownerID.Valid {
		usernameColumn := quoteIdent(conn.dialect, "username")
		passwordHashColumn := quoteIdent(conn.dialect, "password_hash")
		if _, err := conn.ExecContext(ctx,
			fmt.Sprintf("INSERT INTO %s (%s, %s) VALUES (?, ?)", userTable, usernameColumn, passwordHashColumn),
			models.LegacyOwnerUsername, models.LegacyOwnerPasswordHash,
		); err != nil {
			return err
		}
		if err := conn.QueryRowContext(ctx,
			fmt.Sprintf("SELECT %s FROM %s WHERE %s = ? LIMIT 1", idColumn, userTable, usernameColumn),
			models.LegacyOwnerUsername,
		).Scan(&ownerID); err != nil {
			return err
		}
	}

	if _, err := conn.ExecContext(ctx,
		fmt.Sprintf("UPDATE %s SET %s = ? WHERE %s IS NULL", monthTable, userIDColumn, userIDColumn),
		ownerID.Int64,
	); err != nil {
		return err
	}
	return nil
}

// normalizeAccountGeometry is _normalize_account_geometry: clamp account
// width/height/positions to the persistence safety bounds.
func normalizeAccountGeometry(ctx context.Context, conn *dialectConn) error {
	tableNames, err := existingTables(ctx, conn)
	if err != nil {
		return err
	}
	if !tableNames["account"] {
		return nil
	}

	columns, err := columnsOf(ctx, conn, "account")
	if err != nil {
		return err
	}
	for _, required := range []string{"width", "height", "pos_x", "pos_y"} {
		if _, ok := columns[required]; !ok {
			return nil
		}
	}

	accountTable := quoteIdent(conn.dialect, "account")
	width := quoteIdent(conn.dialect, "width")
	height := quoteIdent(conn.dialect, "height")
	posX := quoteIdent(conn.dialect, "pos_x")
	posY := quoteIdent(conn.dialect, "pos_y")

	if _, err := conn.ExecContext(ctx, fmt.Sprintf(`
		UPDATE %s
		SET
			%s = CASE
				WHEN %s IS NULL OR %s < ? THEN ?
				WHEN %s > ? THEN ?
				ELSE %s
			END,
			%s = CASE
				WHEN %s IS NULL OR %s < ? THEN ?
				WHEN %s > ? THEN ?
				ELSE %s
			END,
			%s = CASE
				WHEN %s IS NULL OR %s < 0 THEN 0
				ELSE %s
			END,
			%s = CASE
				WHEN %s IS NULL OR %s < 0 THEN 0
				ELSE %s
			END`,
		accountTable,
		width, width, width, width, width,
		height, height, height, height, height,
		posX, posX, posX, posX,
		posY, posY, posY, posY,
	),
		400, 400,
		1200, 1200,
		350, 350,
		1200, 1200,
	); err != nil {
		return err
	}

	if _, err := conn.ExecContext(ctx, fmt.Sprintf(`
		UPDATE %s
		SET %s = ? - %s
		WHERE %s + %s > ?`,
		accountTable, posX, width, posX, width,
	), 1200, 1200); err != nil {
		return err
	}
	return nil
}

// addTransferDestination is _add_transfer_destination: persist transfer
// intent independently of a generated paid income.
func addTransferDestination(ctx context.Context, conn *dialectConn) error {
	tableNames, err := existingTables(ctx, conn)
	if err != nil {
		return err
	}
	if !tableNames["account"] || !tableNames["bill"] || !tableNames["income"] {
		return nil
	}

	billTable := quoteIdent(conn.dialect, "bill")
	accountTable := quoteIdent(conn.dialect, "account")
	incomeTable := quoteIdent(conn.dialect, "income")
	transferAccountID := quoteIdent(conn.dialect, "transfer_account_id")
	linkedIncomeID := quoteIdent(conn.dialect, "linked_income_id")
	accountID := quoteIdent(conn.dialect, "account_id")
	idColumn := quoteIdent(conn.dialect, "id")

	columns, err := columnsOf(ctx, conn, "bill")
	if err != nil {
		return err
	}
	if _, ok := columns["transfer_account_id"]; !ok {
		reference := ""
		if conn.dialect == SQLite {
			reference = fmt.Sprintf(" REFERENCES %s (%s)", accountTable, idColumn)
		}
		if _, err := conn.ExecContext(ctx,
			fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s INTEGER%s", billTable, transferAccountID, reference),
		); err != nil {
			return err
		}
	}

	if err := createIndexCheckfirst(ctx, conn, "ix_bill_transfer_account_id", "bill", "transfer_account_id"); err != nil {
		return err
	}

	if _, err := conn.ExecContext(ctx, fmt.Sprintf(`
		UPDATE %s
		SET %s = (
			SELECT %s
			FROM %s
			WHERE %s.%s = %s.%s
		)
		WHERE %s IS NOT NULL
		  AND %s IS NULL`,
		billTable,
		transferAccountID,
		accountID,
		incomeTable,
		incomeTable, idColumn, billTable, linkedIncomeID,
		linkedIncomeID,
		transferAccountID,
	)); err != nil {
		return err
	}

	if conn.dialect != "postgresql" && conn.dialect != "mysql" {
		return nil
	}

	hasFK, err := hasForeignKey(ctx, conn, "bill", "account", "transfer_account_id")
	if err != nil {
		return err
	}
	if !hasFK {
		constraint := quoteIdent(conn.dialect, "fk_bill_transfer_account_id_account")
		if _, err := conn.ExecContext(ctx,
			fmt.Sprintf("ALTER TABLE %s ADD CONSTRAINT %s FOREIGN KEY (%s) REFERENCES %s (%s)",
				billTable, constraint, transferAccountID, accountTable, idColumn),
		); err != nil {
			return err
		}
	}
	return nil
}

// widenPasswordHash is _widen_password_hash: widen user.password_hash to
// VARCHAR(512) on PostgreSQL/MySQL. SQLite does not enforce the declared
// VARCHAR length, so existing tables already accept current hashes without
// a risky table rebuild.
func widenPasswordHash(ctx context.Context, conn *dialectConn) error {
	tableNames, err := existingTables(ctx, conn)
	if err != nil {
		return err
	}
	if !tableNames["user"] {
		return nil
	}

	columns, err := columnsOf(ctx, conn, "user")
	if err != nil {
		return err
	}
	column, ok := columns["password_hash"]
	if !ok {
		return nil
	}
	if column.length == 0 || column.length >= 512 {
		return nil
	}

	userTable := quoteIdent(conn.dialect, "user")
	passwordHash := quoteIdent(conn.dialect, "password_hash")

	switch conn.dialect {
	case "postgresql":
		_, err = conn.ExecContext(ctx,
			fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s TYPE VARCHAR(512)", userTable, passwordHash))
	case "mysql":
		nullability := "NULL"
		if !column.nullable {
			nullability = "NOT NULL"
		}
		_, err = conn.ExecContext(ctx,
			fmt.Sprintf("ALTER TABLE %s MODIFY COLUMN %s VARCHAR(512) %s", userTable, passwordHash, nullability))
	default:
		err = nil
	}
	return err
}

// enforceMonthOwnerConstraints is _enforce_month_owner_constraints: make the
// month.user_id column mandatory on every supported dialect (SQLite uses
// triggers because it cannot add NOT NULL/FK constraints in place).
func enforceMonthOwnerConstraints(ctx context.Context, conn *dialectConn) error {
	tableNames, err := existingTables(ctx, conn)
	if err != nil {
		return err
	}
	if !tableNames["month"] || !tableNames["user"] {
		return nil
	}

	columns, err := columnsOf(ctx, conn, "month")
	if err != nil {
		return err
	}
	userID, ok := columns["user_id"]
	if !ok {
		return nil
	}

	monthTable := quoteIdent(conn.dialect, "month")
	userTable := quoteIdent(conn.dialect, "user")
	userIDColumn := quoteIdent(conn.dialect, "user_id")
	idColumn := quoteIdent(conn.dialect, "id")

	if conn.dialect == SQLite {
		hasFK, err := hasForeignKey(ctx, conn, "month", "user", "user_id")
		if err != nil {
			return err
		}
		return addSQLiteMonthOwnerTriggers(ctx, conn, userID.nullable, !hasFK)
	}

	if conn.dialect == "postgresql" && userID.nullable {
		if _, err := conn.ExecContext(ctx,
			fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s SET NOT NULL", monthTable, userIDColumn),
		); err != nil {
			return err
		}
	} else if conn.dialect == "mysql" && userID.nullable {
		if _, err := conn.ExecContext(ctx,
			fmt.Sprintf("ALTER TABLE %s MODIFY COLUMN %s INTEGER NOT NULL", monthTable, userIDColumn),
		); err != nil {
			return err
		}
	}

	if conn.dialect == "postgresql" || conn.dialect == "mysql" {
		hasFK, err := hasForeignKey(ctx, conn, "month", "user", "user_id")
		if err != nil {
			return err
		}
		if !hasFK {
			constraint := quoteIdent(conn.dialect, "fk_month_user_id_user")
			if _, err := conn.ExecContext(ctx,
				fmt.Sprintf("ALTER TABLE %s ADD CONSTRAINT %s FOREIGN KEY (%s) REFERENCES %s (%s)",
					monthTable, constraint, userIDColumn, userTable, idColumn),
			); err != nil {
				return err
			}
		}
	}
	return nil
}

// addSQLiteMonthOwnerTriggers is _add_sqlite_month_owner_triggers.
func addSQLiteMonthOwnerTriggers(ctx context.Context, conn *dialectConn, requireNotNull, requireForeignKey bool) error {
	if !requireNotNull && !requireForeignKey {
		return nil
	}

	monthTable := quoteIdent(conn.dialect, "month")
	userTable := quoteIdent(conn.dialect, "user")
	insertTrigger := quoteIdent(conn.dialect, "finances_tracker_month_owner_insert")
	updateTrigger := quoteIdent(conn.dialect, "finances_tracker_month_owner_update")
	deleteTrigger := quoteIdent(conn.dialect, "finances_tracker_month_owner_user_delete")

	invalidReference := fmt.Sprintf(
		`NEW."user_id" IS NULL OR NOT EXISTS (SELECT 1 FROM %s WHERE %s."id" = NEW."user_id")`,
		userTable, userTable,
	)
	statements := []string{
		fmt.Sprintf(`
		CREATE TRIGGER IF NOT EXISTS %s
		BEFORE INSERT ON %s
		FOR EACH ROW WHEN %s
		BEGIN
			SELECT RAISE(ABORT, 'month.user_id must reference user');
		END`, insertTrigger, monthTable, invalidReference),
		fmt.Sprintf(`
		CREATE TRIGGER IF NOT EXISTS %s
		BEFORE UPDATE OF "user_id" ON %s
		FOR EACH ROW WHEN %s
		BEGIN
			SELECT RAISE(ABORT, 'month.user_id must reference user');
		END`, updateTrigger, monthTable, invalidReference),
	}
	for _, statement := range statements {
		if _, err := conn.ExecContext(ctx, statement); err != nil {
			return err
		}
	}

	if requireForeignKey {
		if _, err := conn.ExecContext(ctx, fmt.Sprintf(`
		CREATE TRIGGER IF NOT EXISTS %s
		BEFORE DELETE ON %s
		FOR EACH ROW WHEN EXISTS (
			SELECT 1 FROM %s WHERE %s."user_id" = OLD."id"
		)
		BEGIN
			SELECT RAISE(ABORT, 'user is referenced by month');
		END`, deleteTrigger, userTable, monthTable, monthTable)); err != nil {
			return err
		}
	}
	return nil
}

// seedRegistrationGate is _seed_registration_gate: close first-user
// registration for databases that already have a real (non-legacy) user.
func seedRegistrationGate(ctx context.Context, conn *dialectConn) error {
	tableNames, err := existingTables(ctx, conn)
	if err != nil {
		return err
	}
	if !tableNames["user"] {
		return nil
	}

	var gateCount int
	if err := conn.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM registration_gate LIMIT 1",
	).Scan(&gateCount); err != nil {
		return err
	}
	if gateCount > 0 {
		return nil
	}

	rows, err := conn.QueryContext(ctx,
		fmt.Sprintf("SELECT %s, %s FROM %s",
			quoteIdent(conn.dialect, "username"),
			quoteIdent(conn.dialect, "password_hash"),
			quoteIdent(conn.dialect, "user")),
	)
	if err != nil {
		return err
	}
	hasRealUser := false
	for rows.Next() {
		var username, passwordHash string
		if err := rows.Scan(&username, &passwordHash); err != nil {
			rows.Close()
			return err
		}
		if !models.IsLegacyOwner(username, passwordHash) {
			hasRealUser = true
			break
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if !hasRealUser {
		return nil
	}

	_, err = conn.ExecContext(ctx,
		"INSERT INTO registration_gate (id, claimed_at) VALUES (1, ?)",
		models.NaiveUTCNow().Format("2006-01-02 15:04:05.000000"),
	)
	return err
}

// addOidcIdentityTable is _add_oidc_identity_table: add optional external
// identities without changing existing users.
func addOidcIdentityTable(ctx context.Context, conn *dialectConn) error {
	tableNames, err := existingTables(ctx, conn)
	if err != nil {
		return err
	}
	if !tableNames["user"] {
		return nil
	}
	return createAll(ctx, conn)
}

// createIndexCheckfirst creates a named single-column index when it does not
// exist yet.
func createIndexCheckfirst(ctx context.Context, conn *dialectConn, index, table, column string) error {
	exists, err := indexExists(ctx, conn, index, table)
	if err != nil {
		return err
	}
	if exists {
		return nil
	}
	_, err = conn.ExecContext(ctx, fmt.Sprintf("CREATE INDEX %s ON %s (%s)",
		quoteIdent(conn.dialect, index), quoteIdent(conn.dialect, table), quoteIdent(conn.dialect, column)))
	return err
}

func existingTables(ctx context.Context, conn *dialectConn) (map[string]bool, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if conn.dialect == SQLite {
		rows, err = conn.QueryContext(ctx, "SELECT name FROM sqlite_master WHERE type = 'table'")
	} else {
		rows, err = conn.QueryContext(ctx, "SELECT table_name FROM information_schema.tables")
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names[name] = true
	}
	return names, rows.Err()
}
