package externalapp

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"
)

const registryMetadata = `"registry":{"url":"https://releases.example.org/latest.json","public_key":"11qYAYKxCrfVS_7TyWQHOg7hcvPapiMlrwIaaPcHURo"}`

func withCapabilities(members string) []byte {
	return []byte(strings.Replace(valid, `"manifest_version":1`, `"manifest_version":1,`+members, 1))
}

func TestApprovedCapabilities(t *testing.T) {
	raw := withCapabilities(`"embed":{"url":"https://example.com:443/app","protocol":1},` + registryMetadata + `,"ignored":true`)
	doc, err := ParseManifest(id, raw, scopes, false)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Capabilities(id, doc.Snapshot, false)
	if err != nil || !reflect.DeepEqual(got, doc.Merqa) || bytes.Contains(doc.Snapshot, []byte("ignored")) {
		t.Fatalf("snapshot %s gave %+v, %v", doc.Snapshot, got, err)
	}
	if got.Embed == nil || got.Embed.Protocol != 1 || got.Embed.URL != "https://example.com:443/app" || got.Registry == nil || got.Registry.URL != "https://releases.example.org/latest.json" {
		t.Fatalf("lost capabilities %+v", got)
	}
	if _, err := Capabilities(id+"2", doc.Snapshot, false); !errors.Is(err, ErrManifest) {
		t.Errorf("wrong client accepted %v", err)
	}
	legacy, err := Capabilities(id, withCapabilities(`"app_url":"https://example.com/app","Embed":{"protocol":1}`), false)
	if err != nil || legacy.Embed != nil || legacy.Registry != nil {
		t.Fatalf("legacy metadata %+v, %v", legacy, err)
	}
}

func TestEmbedOrigin(t *testing.T) {
	for _, dest := range []string{
		"https://example.com:8443/app", "https://evil.example.com/app", "http://example.com/app",
		"https://user@example.com/app", "https://example.com/path?token=secret", "https://example.com?",
		"https://example.com/#secret", "https://example.com/%2e%2e/app", "https://example.com/%5c",
	} {
		raw := withCapabilities(`"embed":{"url":"` + dest + `","protocol":1}`)
		if _, err := ParseManifest(id, raw, scopes, false); !errors.Is(err, ErrManifest) || strings.Contains(err.Error(), "secret") {
			t.Errorf("invalid URL %q returned %v", dest, err)
		}
	}
	for _, dest := range []string{"https://example.com", "https://example.com/"} {
		if _, err := ParseManifest(id, withCapabilities(`"embed":{"url":"`+dest+`","protocol":1}`), scopes, false); err != nil {
			t.Error(err)
		}
	}
	const local = "http://localhost:3000/client.json"
	raw := withCapabilities(`"embed":{"url":"http://localhost:3000/app","protocol":1}`)
	raw = bytes.ReplaceAll(raw, []byte(id), []byte(local))
	raw = bytes.ReplaceAll(raw, []byte("https://example.com/cb"), []byte("https://localhost/cb"))
	if _, err := ParseManifest(local, raw, scopes, true); err != nil {
		t.Error(err)
	}
	if _, err := Capabilities(local, raw, false); err == nil {
		t.Error("production loopback accepted")
	}
	if _, err := Capabilities(local, bytes.ReplaceAll(raw, []byte("3000/app"), []byte("3001/app")), true); err == nil {
		t.Error("cross-port loopback accepted")
	}
}

func TestRejectInvalidCapabilities(t *testing.T) {
	cases := []string{
		`"embed":null`, `"embed":{"protocol":1}`, `"embed":{"url":"https://example.com"}`,
		`"embed":{"url":"https://example.com","protocol":"1"}`, `"embed":{"url":"https://example.com","protocol":2}`,
		`"embed":{"url":"https://example.com","protocol":1,"secret":true}`,
		`"registry":null`, `"registry":{}`, `"registry":{"url":"https://example.com"}`,
		strings.Replace(registryMetadata, "https:", "http:", 1),
		strings.Replace(registryMetadata, "https://", "https://secret@", 1),
		strings.Replace(registryMetadata, "latest.json", "latest.json?secret", 1),
		strings.Replace(registryMetadata, "11qY", "", 1),
		strings.Replace(registryMetadata, "11qY", "!1qY", 1),
		strings.Replace(registryMetadata, "public_key", "Public_key", 1),
		strings.Replace(registryMetadata, `"public_key"`, `"secret":true,"public_key"`, 1),
	}
	for _, members := range cases {
		raw := withCapabilities(members)
		if _, err := ParseManifest(id, raw, scopes, false); !errors.Is(err, ErrManifest) || strings.Contains(err.Error(), "secret") {
			t.Errorf("manifest %s returned %v", members, err)
		}
		if _, err := Capabilities(id, raw, false); !errors.Is(err, ErrManifest) {
			t.Errorf("snapshot %s returned %v", members, err)
		}
	}
}

func TestCloneCapabilities(t *testing.T) {
	cfg, err := Capabilities(id, withCapabilities(`"webhook_hosts":["api.example.com"],"embed":{"url":"https://example.com","protocol":1},`+registryMetadata), false)
	if err != nil {
		t.Fatal(err)
	}
	clone := cfg.Clone()
	clone.Embed.URL = ""
	clone.WebhookHosts[0] = ""
	clone.Registry.URL = ""
	if cfg.Embed.URL == "" || cfg.WebhookHosts[0] == "" || cfg.Registry.URL == "" {
		t.Error("shared mutable state")
	}
}
