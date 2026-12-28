// Command werkzeug-crosscheck prints a Werkzeug-format scrypt hash for the
// given password. Documented in internal/auth/password_test.go:
//
//	go run ./scripts/werkzeug-crosscheck "go generated password"
//
// Prints a Werkzeug-format scrypt hash; verify it with Werkzeug:
//
//	python -c "from werkzeug.security import check_password_hash as c; \
//	import sys; print(c(sys.argv[1], 'go generated password'))" <hash>
package main

import (
	"fmt"
	"os"

	"github.com/sudo-kraken/finances-tracker/server/internal/auth"
)

func main() {
	password := "go generated password"
	if len(os.Args) > 1 {
		password = os.Args[1]
	}
	fmt.Println(auth.GeneratePasswordHash(password))
}
