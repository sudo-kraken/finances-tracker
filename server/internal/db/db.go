// Package db selects the database driver from the SQLAlchemy-style URI and
// provides the migration engine (port of app/schema_migrations.py).
package db

import (
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// Dialect names match SQLAlchemy engine names.
const (
	SQLite                = "sqlite"
	Postgres              = "postgresql"
	MySQL                 = "mysql"
	PostgresLockNamespace = 1179535694
	MySQLLockName         = "finances_tracker_schema_migrations"
)

// Connect resolves the database URI (SQLALCHEMY_DATABASE_URI or the bundled
// SQLite default at $DATABASE_FOLDER/finances.db), opens a connection pool
// and verifies it with a ping.
func Connect(databaseFolder, databaseURI string) (*sql.DB, string, error) {
	dialect, dsn, memory, err := ResolveDSN(databaseFolder, databaseURI)
	if err != nil {
		return nil, "", err
	}

	db, err := sql.Open(driverName(dialect), dsn)
	if err != nil {
		return nil, "", err
	}
	if memory {
		db.SetMaxOpenConns(1)
	}
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, "", err
	}
	return db, dialect, nil
}

func driverName(dialect string) string {
	switch dialect {
	case SQLite:
		return "sqlite"
	case Postgres:
		return "postgres"
	case MySQL:
		return "mysql"
	default:
		panic("db: unknown dialect " + dialect)
	}
}

// ResolveDSN maps the SQLAlchemy URI to a Go driver DSN.
//
// Recognised forms (see REWRITE_SPEC.md section 4):
//
//	sqlite:////absolute/path/finances.db
//	sqlite:///relative/path/finances.db
//	sqlite:// (in-memory)
//	postgresql://… / postgresql+psycopg://… / postgres://…
//	mysql://… / mysql+pymysql://…
func ResolveDSN(databaseFolder, databaseURI string) (dialect, dsn string, memory bool, err error) {
	uri := strings.TrimSpace(databaseURI)
	if uri == "" {
		path := filepath.Join(databaseFolder, "finances.db")
		return SQLite, sqliteDSN(path, false), false, nil
	}

	switch {
	case uri == "sqlite://" || uri == "sqlite:":
		return SQLite, sqliteDSN(":memory:", true), true, nil
	case strings.HasPrefix(uri, "sqlite://"):
		path := strings.TrimPrefix(uri, "sqlite://")
		if strings.HasPrefix(path, "/:memory:") {
			return SQLite, sqliteDSN(":memory:", true), true, nil
		}
		if strings.HasPrefix(path, "/") {
			// sqlite:////absolute → path is "/absolute"
			return SQLite, sqliteDSN(path, false), false, nil
		}
		// sqlite:///relative → relative path "relative"
		return SQLite, sqliteDSN(path, false), false, nil
	}

	for _, prefix := range []string{"postgresql+psycopg://", "postgresql+psycopg2://", "postgresql+pg8000://", "postgres://", "postgresql://"} {
		if strings.HasPrefix(uri, prefix) {
			rest := strings.TrimPrefix(uri, prefix)
			return Postgres, "postgresql://" + rest, false, nil
		}
	}

	for _, prefix := range []string{"mysql+pymysql://", "mysql+mysqldb://", "mysql+mysqlconnector://", "mysql://"} {
		if strings.HasPrefix(uri, prefix) {
			dsn, err := mysqlDSN(strings.TrimPrefix(uri, prefix))
			if err != nil {
				return "", "", false, err
			}
			return MySQL, dsn, false, nil
		}
	}

	return "", "", false, fmt.Errorf("unsupported SQLALCHEMY_DATABASE_URI: %s", uri)
}

// sqliteDSN appends the per-connection pragmas required by the app
// (foreign_keys = ON, busy_timeout = 30000) as modernc.org/sqlite DSN
// parameters.
func sqliteDSN(path string, _ bool) string {
	if strings.HasPrefix(path, "file:") {
		return path + "&_pragma=busy_timeout(30000)&_pragma=foreign_keys(1)"
	}
	if strings.Contains(path, "?") {
		return strings.Replace(path, "?", "?_pragma=busy_timeout(30000)&_pragma=foreign_keys(1)&", 1)
	}
	// Escape the path for the query string when using file: form; plain
	// paths are also accepted by the driver.
	if strings.ContainsAny(path, " ?#") {
		return "file:" + url.QueryEscape(path) + "?_pragma=busy_timeout(30000)&_pragma=foreign_keys(1)"
	}
	return path + "?_pragma=busy_timeout(30000)&_pragma=foreign_keys(1)"
}

// mysqlDSN converts a plain mysql URL to go-sql-driver DSN form.
func mysqlDSN(rawURL string) (string, error) {
	parsed, err := url.Parse("mysql://" + rawURL)
	if err != nil {
		return "", fmt.Errorf("invalid mysql database URI: %w", err)
	}
	user := parsed.User
	username := ""
	password := ""
	if user != nil {
		username = user.Username()
		password, _ = user.Password()
	}
	host := parsed.Hostname()
	if host == "" {
		host = "localhost"
	}
	port := parsed.Port()
	if port == "" {
		port = "3306"
	}
	database := strings.TrimPrefix(parsed.Path, "/")
	query := url.Values{}
	for key, values := range parsed.Query() {
		query[key] = values
	}
	if query.Get("parseTime") == "" {
		query.Set("parseTime", "true")
	}
	return fmt.Sprintf("%s:%s@tcp(%s:%s)/%s?%s", username, password, host, port, database, query.Encode()), nil
}

// DefaultSQLitePath returns $DATABASE_FOLDER/finances.db.
func DefaultSQLitePath(databaseFolder string) string {
	return filepath.Join(databaseFolder, "finances.db")
}

// EnsureFolder creates the SQLite storage folder when it is missing.
func EnsureFolder(databaseFolder string) error {
	return os.MkdirAll(databaseFolder, 0o755)
}
