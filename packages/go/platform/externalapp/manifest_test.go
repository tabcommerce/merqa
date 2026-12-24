package externalapp

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

const valid = `{"client_id":"https://example.com/client.json","client_name":"Hello","redirect_uris":["https://example.com/cb"],"scope":"orders.read products.read","merqa":{"manifest_version":1}}`

var scopes = []string{"products.read", "orders.read"}

func TestManifestValidation(t *testing.T) {
	for _, s := range []string{
		valid,
		strings.Replace(valid, `"manifest_version":1`, `"manifest_version":1,"handle":"hello_1","app_url":"https://example.com/app","webhook_hosts":["api.example.org"]`, 1),
		valid[:len(valid)-1] + `,"client_uri":"https://example.com","grant_types":["refresh_token","authorization_code"],"response_types":["code"],"token_endpoint_auth_method":"none"}`,
	} {
		if _, err := ParseManifest(id, []byte(s), scopes, false); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range []string{
		"[]",
		"null",
		"{",
		valid + "{}",
		strings.Replace(valid, "Hello", "\xff", 1),
		strings.Replace(valid, "Hello", "", 1),
		strings.Replace(valid, "Hello", strings.Repeat("a", 81), 1),
		strings.Replace(valid, "Hello", `hi\n`, 1),
		strings.Replace(valid, "client.json", "other", 1),
		strings.Replace(valid, "/cb", "/cb#", 1),
		strings.Replace(valid, "example.com/cb", "evil.example.com/cb", 1),
		strings.Replace(valid, "https://example.com/cb", "http://example.com/cb", 1),
		strings.Replace(valid, "example.com/cb", "evil.com@example.com/cb", 1),
		strings.Replace(valid, `["https://example.com/cb"]`, "[]", 1),
		strings.Replace(valid, `"https://example.com/cb"`, strings.Repeat(`"https://example.com/cb",`, 5)+`"https://example.com/end"`, 1),
		strings.Replace(valid, "products.read", "orders.read", 1),
		strings.Replace(valid, "products.read", "*", 1),
		strings.Replace(valid, "products.read", "", 1),
		strings.Replace(valid, "manifest_version", "Manifest_version", 1),
		strings.Replace(valid, ":1", ":2", 1),
		strings.Replace(valid, ":1", `:1,"handle":"A"`, 1),
		strings.Replace(valid, ":1", `:1,"app_url":"https://attacker.org"`, 1),
		strings.Replace(valid, ":1", `:1,"webhook_hosts":["127.0.0.1"]`, 1),
		strings.Replace(valid, ":1", `:1,"webhook_hosts":["X.y"]`, 1),
		strings.Replace(valid, ":1", `:1,"webhook_hosts":["a.b","b.c","c.d","d.e","e.f","g.h"]`, 1),
		strings.Replace(valid, ":1", `:1,"handle":null`, 1),
	} {
		if _, err := ParseManifest(id, []byte(s), scopes, false); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
	for _, extra := range []string{
		`"client_uri":"https://other.example.com/"`,
		`"client_uri":null`,
		`"client_name":"duplicate"`,
		`"clien\u0074_name":"escaped"`,
		`"unknown":[{"a":1,"a":2}]`,
		`"grant_types":["refresh_token"]`,
		`"response_types":["token"]`,
		`"token_endpoint_auth_method":"secret"`,
	} {
		if _, err := ParseManifest(id, []byte(valid[:len(valid)-1]+","+extra+"}"), scopes, false); err == nil {
			t.Error(extra)
		}
	}
}
func TestManifestSnapshotAndDigest(t *testing.T) {
	raw := []byte(strings.Replace(valid, ":1}", `:1,"unknown":"ignored"},"jwks":{}`, 1))
	doc, err := ParseManifest(id, raw, scopes, false)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Digest != sha256.Sum256(raw) || bytes.Contains(doc.Snapshot, []byte("unknown")) || bytes.Contains(doc.Snapshot, []byte("jwks")) || !json.Valid(doc.Snapshot) {
		t.Fatal("snapshot or digest")
	}
	again, err := ParseManifest(id, doc.Snapshot, scopes, false)
	if err != nil || !bytes.Equal(again.Snapshot, doc.Snapshot) {
		t.Fatal("unstable snapshot", err)
	}
}

func TestDevelopmentWebhookHosts(t *testing.T) {
	parse := func(local, development bool, host string) error {
		body := strings.Replace(valid, `"manifest_version":1`, `"manifest_version":1,"webhook_hosts":["`+host+`"]`, 1)
		client := id
		if local {
			client = "http://localhost:3000/client"
			body = strings.Replace(body, id, client, 1)
			body = strings.Replace(body, "https://example.com/cb", "https://localhost/cb", 1)
		}
		_, err := ParseManifest(client, []byte(body), scopes, development)
		return err
	}
	for _, host := range []string{"localhost", "localhost:8080", "127.0.0.1", "127.0.0.1:65535"} {
		if err := parse(true, true, host); err != nil {
			t.Errorf("%s: %v", host, err)
		}
		if parse(false, true, host) == nil || parse(false, false, host) == nil || parse(true, false, host) == nil {
			t.Errorf("accepted %s outside local development", host)
		}
	}
	for _, host := range []string{"[::1]:8000", "127.0.0.2", "localhost:", "localhost:0", "localhost:0001", "localhost:65536", "localhost:8080/", "localhost?x", "localhost@localhost", "localhost#x", "localhost.", "LOCALHOST", "[localhost]", "http://localhost:3000", "example.com:1234", "10.0.0.1"} {
		if parse(true, true, host) == nil {
			t.Errorf("accepted %s", host)
		}
	}
}

func TestManifestProblem(t *testing.T) {
	for _, tc := range []struct{ old, replacement, field, reason string }{
		{valid, "[]", "$", "invalid_type"},
		{valid, "{", "$", "invalid_json"},
		{valid, valid + "{}", "$", "invalid_json"},
		{valid, "\xff", "$", "invalid_json"},
		{valid, strings.Repeat("x", MaxMetadataBytes+1), "$", "too_long"},
		{`"Hello"`, `"Hello","secret":1,"secret":2`, "$", "invalid_json"},
		{id, "secret", "client_id", "mismatch"},
		{`"client_id"`, `"other"`, "client_id", "missing"},
		{`"Hello"`, "null", "client_name", "invalid_type"},
		{"Hello", strings.Repeat("é", 81), "client_name", "too_long"},
		{"Hello", " ", "client_name", "invalid_format"},
		{"manifest_version", "other", "merqa.manifest_version", "missing"},
		{":1}", ":2}", "merqa.manifest_version", "unsupported"},
		{":1}", `:1,"handle":"secret!"}`, "merqa.handle", "invalid_format"},
		{":1}", `:1,"webhook_hosts":["example.com","secret"]}`, "merqa.webhook_hosts[1]", "invalid_host"},
		{"redirect_uris", "other", "redirect_uris", "missing"},
		{`"https://example.com/cb"`, "", "redirect_uris", "missing"},
		{`"https://example.com/cb"`, `"","","","","",""`, "redirect_uris", "too_many"},
		{"https://example.com/cb", "http://example.com/cb", "redirect_uris[0]", "not_https"},
		{"https://example.com/cb", "https://secret.org/cb", "redirect_uris[0]", "host_mismatch"},
		{`"Hello"`, `"Hello","client_uri":"secret"`, "client_uri", "invalid_url"},
		{`"Hello"`, `"Hello","grant_types":["secret"]`, "grant_types", "unsupported"},
		{`"Hello"`, `"Hello","response_types":false`, "response_types", "invalid_type"},
		{`"Hello"`, `"Hello","token_endpoint_auth_method":"secret"`, "token_endpoint_auth_method", "unsupported"},
		{"products.read", "secret", "scope", "unsupported"},
		{"products.read", "orders.read", "scope", "duplicate"},
		{"products.read", "", "scope", "invalid_format"},
	} {
		raw := strings.Replace(valid, tc.old, tc.replacement, 1)
		_, err := ParseManifest(id, []byte(raw), scopes, false)
		var problem *ManifestError
		if !errors.Is(err, ErrManifest) || !errors.As(err, &problem) || problem.Field != tc.field || problem.Reason != tc.reason || strings.Contains(err.Error(), "secret") {
			t.Errorf("want %s %s, got %v", tc.field, tc.reason, err)
		}
	}
}

func TestManifestDepth(t *testing.T) {
	for _, depth := range []int{16, 17} {
		raw := valid[:len(valid)-1] + `,"unknown":` + strings.Repeat("[", depth-1) + "0" + strings.Repeat("]", depth-1) + "}"
		_, err := ParseManifest(id, []byte(raw), scopes, false)
		var issue *ManifestError
		if depth == 16 && err != nil || depth == 17 && (!errors.As(err, &issue) || issue.Reason != "invalid_json") {
			t.Errorf("depth %d: %v", depth, err)
		}
	}
}

func TestMCPClientMetadata(t *testing.T) {
	const id = "https://example.com/oauth/client.json"
	const raw = `{"client_id":"https://example.com/oauth/client.json","client_name":"Client","redirect_uris":["https://example.com/callback"],"grant_types":["authorization_code","refresh_token","urn:ietf:params:oauth:grant-type:jwt-bearer"],"token_endpoint_auth_method":"private_key_jwt","token_endpoint_auth_methods_supported":["none","private_key_jwt"]}`
	d, err := ParseClient(id, []byte(raw), scopes, false)
	if err != nil || d.Resource != "mcp" || d.TokenEndpointAuthMethod != "none" || d.Scope != "products.read orders.read" || len(d.Merqa.WebhookHosts) != 1 || d.Merqa.WebhookHosts[0] != "example.com" {
		t.Fatal(d, err)
	}
	for _, invalid := range []string{strings.Replace(raw, `"none"`, `"secret"`, 1), strings.Replace(raw, "example.com/callback", "other.com/callback", 1), strings.Replace(raw, `"client_name"`, `"merqa":{},"client_name"`, 1)} {
		if _, err := ParseClient(id, []byte(invalid), scopes, false); err == nil {
			t.Fatal("accepted invalid client")
		}
	}
}
