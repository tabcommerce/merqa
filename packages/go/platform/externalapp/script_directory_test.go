package externalapp

import "testing"

func TestScriptDirectory(t *testing.T) {
	for _, tc := range []struct {
		url  string
		dev  bool
		want string
	}{
		{"https://cdn.example.org:443/a~b/x+v.2-3_4", false, "https://cdn.example.org:443/a~b/x+v.2-3_4/"},
		{"http://localhost:8080/app/", false, ""},
		{"http://localhost:8080/app/", true, "http://localhost:8080/app/"},
		{"http://127.0.0.1:8080/app", true, "http://127.0.0.1:8080/app/"},
		{"http://192.168.0.1/app", true, ""},
		{"https://cdn.example.org/app/./", false, ""},
		{"https://cdn.example.org/app/%20", false, ""},
	} {
		got, ok := ScriptDirectory(tc.url, tc.dev)
		if ok != (tc.want != "") || got != tc.want {
			t.Errorf("%s: got %q, %t", tc.url, got, ok)
		}
	}
}
