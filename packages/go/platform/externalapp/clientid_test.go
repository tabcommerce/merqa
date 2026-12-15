package externalapp

import (
	"strings"
	"testing"
)

const id = "https://example.com/client.json"

func TestClientIDShape(t *testing.T) {
	for _, s := range []string{
		"http://example.com/a",
		"https://example.com",
		"https://example.com/",
		"https://example.com:8443/x",
		"https://example.com:/x",
		"https://EXAMPLE.com/x",
		"https://user@example.com/x",
		id + "?",
		id + "#",
		id + "?q",
		id + "#f",
		id + "/.",
		id + "/%2e%2E",
		id + "/%2f../a",
		id + "/a b",
		id + "/a\\b",
		"https://-example.org/path",
		"https://a..org/path",
		"https://127.0.0.1/x",
		"https://8.8.8.8/x",
		"https://[::1]/x",
		"https://2130706433/x",
		"https://0x7f.1/x",
		id + strings.Repeat("x", 2049-len(id)),
	} {
		if _, err := ParseClientID(s, false); err == nil {
			t.Errorf("accepted %.80s", s)
		}
	}
	for _, s := range []string{id, "https://example.com:443/x", id + strings.Repeat("x", 2048-len(id))} {
		if _, err := ParseClientID(s, false); err != nil {
			t.Errorf("rejected %.80s", s)
		}
	}
	for _, s := range []string{"http://127.0.0.1:8000/x", "http://[::1]/x", "http://localhost:3000/x"} {
		if _, err := ParseClientID(s, true); err != nil {
			t.Errorf("development rejected %s", s)
		}
		if _, err := ParseClientID(s, false); err == nil {
			t.Errorf("production accepted %s", s)
		}
	}
	for _, s := range []string{"http://10.0.0.1/x", "http://localhost.example.com/x", "http://example.com/x", "http://localhost:65536/x"} {
		if _, err := ParseClientID(s, true); err == nil {
			t.Errorf("development accepted %s", s)
		}
	}
}
