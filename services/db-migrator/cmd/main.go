// Command db-migrator applies db/migrations to POSTGRES_DSN.
//
//	go run ./cmd up        apply all pending migrations, then the role grants of DB_ROLES
//	go run ./cmd roles     apply the role grants alone
//	go run ./cmd down 1    roll back N migrations
//	go run ./cmd force 97  mark version 97 clean after repairing a failed migration
//	go run ./cmd version   print the current version
//	go run ./cmd check-down 1  report whether rolling back N migrations loses data (exit 0, 12, 13, 14)
package main

import (
	"fmt"
	"os"

	"tabcommerce.io/db-migrator/internal/bootstrap"
	"tabcommerce.io/db-migrator/serverruntime"
)

func main() {
	if err := bootstrap.Run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "db-migrator:", err)
		if status := serverruntime.CheckDownStatus(err); status != 0 {
			os.Exit(status)
		}
		os.Exit(1)
	}
}
