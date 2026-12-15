package email

import (
	"errors"
	"testing"
)

func TestPlatform(t *testing.T) {
	open := func(b []byte) ([]byte, error) {
		if string(b) == "bad" {
			return nil, errors.New("cannot open")
		}
		return b, nil
	}
	row := []byte(`{"from":"Merqa <hello@merqa.test>","key_hint":"1234"}`)
	cases := []struct {
		name           string
		value, sealed  []byte
		envKey, envFrm string
		source, from   string
	}{
		{"console wins", row, []byte("re_console"), "re_env", "Env <env@merqa.test>", "console", "Merqa <hello@merqa.test>"},
		{"environment when no row", nil, nil, "re_env", "Env <env@merqa.test>", "environment", "Env <env@merqa.test>"},
		{"environment when the row does not open", row, []byte("bad"), "re_env", "env@merqa.test", "environment", "env@merqa.test"},
		{"environment when the key is invalid", row, []byte("sk_wrong"), "re_env", "env@merqa.test", "environment", "env@merqa.test"},
		{"none", nil, nil, "", "", "none", ""},
		{"none with half an environment", nil, nil, "re_env", "", "none", ""},
	}
	for _, c := range cases {
		cfg, source, ok := Platform(c.value, c.sealed, open, c.envKey, c.envFrm)
		if source != c.source || cfg.From != c.from || ok != (c.source != "none") || (ok && cfg.Validate() != nil) {
			t.Errorf("%s: %q %q %v", c.name, source, cfg.From, ok)
		}
	}
}
