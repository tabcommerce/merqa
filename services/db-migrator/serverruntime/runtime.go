package serverruntime

import (
	"errors"
	"os"
	"tabcommerce.io/db-migrator/internal/bootstrap"
)

func Run(args []string) error { // A unified binary is commonly launched from the repository or image root.
	if os.Getenv("MIGRATIONS_DIR") == "" {
		if stat, err := os.Stat("db/migrations"); err == nil && stat.IsDir() {
			if err := os.Setenv("MIGRATIONS_DIR", "db/migrations"); err != nil {
				return err
			}
		}
	}
	return bootstrap.Run(args)
}

// CheckDownStatus is the exit status of a `migrate check-down` finding, 0 for any other error.
func CheckDownStatus(err error) int {
	switch {
	case errors.Is(err, bootstrap.ErrCheckDownArgument):
		return 2
	case errors.Is(err, bootstrap.ErrDownLosesData):
		return 12
	case errors.Is(err, bootstrap.ErrNoDown):
		return 13
	case errors.Is(err, bootstrap.ErrUnknownMigration):
		return 14
	}
	return 0
}
