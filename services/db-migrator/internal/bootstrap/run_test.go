package bootstrap

import "testing"

func TestMigrateURL(t *testing.T) {
	cases := map[string]string{
		"postgres://u:p@h:5432/db?sslmode=disable":   "pgx5://u:p@h:5432/db?sslmode=disable",
		"postgresql://u:p@h:5432/db?sslmode=disable": "pgx5://u:p@h:5432/db?sslmode=disable",
		"pgx5://u:p@h/db": "pgx5://u:p@h/db",
	}
	for input, want := range cases {
		if got := MigrateURL(input, ""); got != want {
			t.Errorf("MigrateURL(%q) = %q, want %q", input, got, want)
		}
	}
}

// A migration waiting for a lock behind a long query would block every later query on that
// table, so the migrator gives up after lock_timeout unless the DSN already sets one.
func TestMigrateURLAddsLockTimeout(t *testing.T) {
	cases := []struct{ dsn, timeout, want string }{
		{"postgres://u:p@h:5432/db?sslmode=disable", "10s", "pgx5://u:p@h:5432/db?lock_timeout=10s&sslmode=disable"},
		{"postgres://u:p@h:5432/db", "1min", "pgx5://u:p@h:5432/db?lock_timeout=1min"},
		{"postgres://u:p@h:5432/db?lock_timeout=2s", "10s", "pgx5://u:p@h:5432/db?lock_timeout=2s"},
		{"postgres://u:p@h:5432/db?sslmode=disable", "", "pgx5://u:p@h:5432/db?sslmode=disable"},
	}
	for _, c := range cases {
		if got := MigrateURL(c.dsn, c.timeout); got != c.want {
			t.Errorf("MigrateURL(%q, %q) = %q, want %q", c.dsn, c.timeout, got, c.want)
		}
	}
}

// force marks a version clean after an operator repaired a failed migration by hand.
func TestForceNeedsAVersion(t *testing.T) {
	for _, args := range [][]string{{"force"}, {"force", "x"}, {"force", "-2"}, {"down"}, {"down", "0"}, {"sideways"}, {}} {
		if _, err := parseCommand(args); err == nil {
			t.Errorf("parseCommand(%q) accepted", args)
		}
	}
	for args, want := range map[string]command{"force 97": {name: "force", n: 97}, "force -1": {name: "force", n: -1}, "down 2": {name: "down", n: 2}, "up": {name: "up"}, "version": {name: "version"}} {
		got, err := parseCommand(splitArgs(args))
		if err != nil || got != want {
			t.Errorf("parseCommand(%q) = %+v, %v; want %+v", args, got, err, want)
		}
	}
}

func splitArgs(s string) []string {
	var out []string
	start := 0
	for i := 0; i <= len(s); i++ {
		if i == len(s) || s[i] == ' ' {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return out
}
