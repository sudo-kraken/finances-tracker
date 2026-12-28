package db

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/sudo-kraken/finances-tracker/server/internal/models"
)

// MigrationFunc is a single migration step running inside the migration
// transaction.
type MigrationFunc func(ctx context.Context, conn *dialectConn) error

type migration struct {
	version int
	fn      MigrationFunc
}

// migrations is the port of schema_migrations._MIGRATIONS (same numbering).
var migrations = []migration{
	{1, addMonthOwner},
	{2, normalizeAccountGeometry},
	{3, addTransferDestination},
	{4, widenPasswordHash},
	{5, enforceMonthOwnerConstraints},
	{6, seedRegistrationGate},
	{7, addOidcIdentityTable},
}

// executor abstracts *sql.Conn (SQLite/MySQL) and *sql.Tx (Postgres).
type executor interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// dialectConn carries the dialect alongside an executor so migrations stay
// dialect-aware without globals.
type dialectConn struct {
	executor
	dialect string
}

func wrapConn(conn executor, dialect string) *dialectConn {
	return &dialectConn{executor: conn, dialect: dialect}
}

// UpgradeSchema creates a fresh schema or upgrades an existing one in place.
// Port of schema_migrations.upgrade_schema: it takes a dialect-appropriate
// database-wide lock first, creates the application tables with create_all
// (checkfirst) semantics, then applies every migration not yet recorded in
// schema_migration.
func UpgradeSchema(ctx context.Context, database *sql.DB, dialect string) error {
	switch dialect {
	case SQLite:
		return upgradeSQLite(ctx, database)
	case Postgres:
		return upgradePostgres(ctx, database)
	case MySQL:
		return upgradeMySQL(ctx, database)
	default:
		return fmt.Errorf("db: unknown dialect %q", dialect)
	}
}

func upgradeSQLite(ctx context.Context, database *sql.DB) error {
	conn, err := database.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	// SQLite locks are database-wide. BEGIN IMMEDIATE serialises startup
	// migrations before any worker inspects or alters the schema.
	if _, err := conn.ExecContext(ctx, "PRAGMA busy_timeout = 30000"); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return err
	}
	if err := runUpgrades(ctx, wrapConn(conn, SQLite)); err != nil {
		if _, rollbackErr := conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK"); rollbackErr != nil {
			err = fmt.Errorf("%w (rollback also failed: %v)", err, rollbackErr)
		}
		return err
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return err
	}
	return nil
}

func upgradePostgres(ctx context.Context, database *sql.DB) error {
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock($1)", PostgresLockNamespace); err != nil {
		return err
	}
	if err := runUpgrades(ctx, wrapConn(tx, Postgres)); err != nil {
		return err
	}
	return tx.Commit()
}

func upgradeMySQL(ctx context.Context, database *sql.DB) error {
	// MySQL named locks survive the implicit commits caused by DDL.
	conn, err := database.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	var acquired int64
	if err := conn.QueryRowContext(ctx, "SELECT GET_LOCK(?, 30)", MySQLLockName).Scan(&acquired); err != nil {
		return err
	}
	if acquired != 1 {
		return fmt.Errorf("could not acquire the database migration lock")
	}
	if err := runUpgrades(ctx, wrapConn(conn, MySQL)); err != nil {
		_, _ = conn.ExecContext(context.WithoutCancel(ctx), "SELECT RELEASE_LOCK(?)", MySQLLockName)
		return err
	}
	if _, err := conn.ExecContext(ctx, "SELECT RELEASE_LOCK(?)", MySQLLockName); err != nil {
		return err
	}
	return nil
}

// runUpgrades is the port of schema_migrations._run_upgrades.
func runUpgrades(ctx context.Context, conn *dialectConn) error {
	if err := createAll(ctx, conn); err != nil {
		return fmt.Errorf("create_all: %w", err)
	}
	if err := createSchemaMigrationTable(ctx, conn); err != nil {
		return fmt.Errorf("schema_migration create: %w", err)
	}

	applied, err := appliedVersions(ctx, conn)
	if err != nil {
		return err
	}

	for _, m := range migrations {
		if applied[m.version] {
			continue
		}
		if err := m.fn(ctx, conn); err != nil {
			return fmt.Errorf("migration %d: %w", m.version, err)
		}
		if _, err := conn.ExecContext(ctx,
			"INSERT INTO schema_migration (version, applied_at) VALUES (?, ?)",
			m.version, appliedAtValue(conn.dialect),
		); err != nil {
			return fmt.Errorf("migration %d: record version: %w", m.version, err)
		}
	}
	return nil
}

// appliedAtValue formats the applied_at timestamp. App tables store naive
// UTC; schema_migration.applied_at is timestamptz (pysqlite renders the
// "+00:00" offset, matching the Python app's storage).
func appliedAtValue(dialect string) string {
	now := models.NaiveUTCNow()
	if dialect == SQLite {
		return now.Format("2006-01-02 15:04:05.000000+00:00")
	}
	return now.Format("2006-01-02 15:04:05.000000")
}

func appliedVersions(ctx context.Context, conn *dialectConn) (map[int]bool, error) {
	rows, err := conn.QueryContext(ctx, "SELECT version FROM schema_migration")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	applied := map[int]bool{}
	for rows.Next() {
		var version int
		if err := rows.Scan(&version); err != nil {
			return nil, err
		}
		applied[version] = true
	}
	return applied, rows.Err()
}

// ---------------------------------------------------------------------------
// schema introspection helpers
// ---------------------------------------------------------------------------

type columnInfo struct {
	name     string
	nullable bool
	length   int
}

func tableExists(ctx context.Context, conn *dialectConn, table string) (bool, error) {
	var (
		query string
		args  []any
	)
	if conn.dialect == SQLite {
		query = "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?"
		args = []any{table}
	} else {
		query = "SELECT COUNT(*) FROM information_schema.tables WHERE table_name = ?"
		args = []any{table}
	}
	var count int
	if err := conn.QueryRowContext(ctx, query, args...).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

func indexExists(ctx context.Context, conn *dialectConn, index, table string) (bool, error) {
	var (
		query string
		args  []any
	)
	switch conn.dialect {
	case SQLite:
		query = "SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = ?"
		args = []any{index}
	case Postgres:
		query = "SELECT COUNT(*) FROM pg_indexes WHERE indexname = ?"
		args = []any{index}
	default:
		query = "SELECT COUNT(*) FROM information_schema.statistics WHERE table_name = ? AND index_name = ?"
		args = []any{table, index}
	}
	var count int
	if err := conn.QueryRowContext(ctx, query, args...).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

// columnsOf returns the table's columns with nullability and declared
// VARCHAR length (0 when not length-limited).
func columnsOf(ctx context.Context, conn *dialectConn, table string) (map[string]columnInfo, error) {
	columns := map[string]columnInfo{}
	if conn.dialect == SQLite {
		rows, err := conn.QueryContext(ctx, "PRAGMA table_info("+quoteIdent(conn.dialect, table)+")")
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var cid int
			var name, colType string
			var notNull int
			var dflt sql.NullString
			var pk int
			if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
				return nil, err
			}
			columns[name] = columnInfo{
				name:     name,
				nullable: notNull == 0,
				length:   parseVarcharLength(colType),
			}
		}
		return columns, rows.Err()
	}

	rows, err := conn.QueryContext(ctx, `
		SELECT column_name, is_nullable, COALESCE(character_maximum_length, 0)
		FROM information_schema.columns
		WHERE table_name = ?`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var name, isNullable string
		var length int
		if err := rows.Scan(&name, &isNullable, &length); err != nil {
			return nil, err
		}
		columns[name] = columnInfo{
			name:     name,
			nullable: isNullable == "YES",
			length:   length,
		}
	}
	return columns, rows.Err()
}

func parseVarcharLength(colType string) int {
	upper := strings.ToUpper(colType)
	if idx := strings.Index(upper, "VARCHAR("); idx >= 0 {
		rest := upper[idx+len("VARCHAR("):]
		if closeIdx := strings.Index(rest, ")"); closeIdx >= 0 {
			return atoiSafe(rest[:closeIdx])
		}
	}
	return 0
}

func atoiSafe(value string) int {
	n := 0
	for _, r := range strings.TrimSpace(value) {
		if r < '0' || r > '9' {
			return 0
		}
		n = n*10 + int(r-'0')
	}
	return n
}

func quoteIdent(dialect, name string) string {
	if dialect == MySQL {
		return "`" + name + "`"
	}
	return "\"" + name + "\""
}

// hasForeignKey reports whether table.column already references referredTable.
func hasForeignKey(ctx context.Context, conn *dialectConn, table, referredTable, column string) (bool, error) {
	if conn.dialect == SQLite {
		rows, err := conn.QueryContext(ctx, "PRAGMA foreign_key_list("+quoteIdent(conn.dialect, table)+")")
		if err != nil {
			return false, err
		}
		defer rows.Close()
		// PRAGMA foreign_key_list columns:
		// id, seq, table, from, to, on_update, on_delete, match
		for rows.Next() {
			var id, seq int
			var refTable string
			var from, to, onUpdate, onDelete, onMatch sql.NullString
			if err := rows.Scan(&id, &seq, &refTable, &from, &to, &onUpdate, &onDelete, &onMatch); err != nil {
				return false, err
			}
			if refTable == referredTable && from.Valid && from.String == column {
				return true, nil
			}
		}
		return false, rows.Err()
	}

	var count int
	err := conn.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM information_schema.key_column_usage kcu
		JOIN information_schema.table_constraints tc
		  ON tc.constraint_name = kcu.constraint_name
		 AND tc.table_schema = kcu.table_schema
		WHERE tc.table_name = ?
		  AND tc.constraint_type = 'FOREIGN KEY'
		  AND kcu.column_name = ?
		  AND kcu.referenced_table_name = ?`, table, column, referredTable).Scan(&count)
	return count > 0, err
}

func appliedAtNowUTC() time.Time { return models.NaiveUTCNow() }
