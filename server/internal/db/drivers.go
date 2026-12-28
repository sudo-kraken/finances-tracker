// Driver registration for database/sql. Blank imports so every driver
// supported by ResolveDSN is registered exactly once.
package db

import (
	_ "github.com/go-sql-driver/mysql"
	_ "github.com/lib/pq"
	_ "modernc.org/sqlite"
)
