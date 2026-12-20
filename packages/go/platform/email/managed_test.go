package email

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestManagedRelay(t *testing.T) {
	code := 200
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer shop-token" {
			t.Error("missing authentication")
		}
		if r.Method == "GET" {
			w.Write([]byte(`{"from":"orders@shop.test"}`))
			return
		}
		var m map[string]any
		if json.NewDecoder(r.Body).Decode(&m) != nil || m["key"] != "id1" || m["from"] != "orders@shop.test" || m["text"] != "Hello\n" {
			t.Error(m)
		}
		w.WriteHeader(code)
		w.Write([]byte(`{"status":"accepted","id":"msg"}`))
	}))
	defer s.Close()
	t.Setenv("MERQA_HOST_MAIL_URL", s.URL)
	t.Setenv("MERQA_HOST_EDGE_TOKEN", "shop-token")
	c := Client{HTTP: s.Client()}
	cfg, err := c.ManagedConfig(t.Context())
	if err != nil || cfg.Provider != "managed" || !cfg.Configured() {
		t.Fatal(cfg, err)
	}
	msg := Message{Key: "id1", From: cfg.From, To: []string{"buyer@example.org"}, Subject: "Hello", HTML: "<p>Hello</p>"}
	for status, want := range map[int]string{200: "accepted", 503: "unknown", 307: "unknown", 403: "failed"} {
		code = status
		got, e := c.Send(t.Context(), cfg, msg)
		if e != nil || got.Status != want {
			t.Fatal(status, got, e)
		}
	}
	t.Setenv("MERQA_HOST_EDGE_TOKEN", "")
	if _, err := c.ManagedConfig(t.Context()); err == nil {
		t.Fatal("missing token accepted")
	}
}

func TestManagedIdentityOnWire(t *testing.T) {
	var actual Message
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&actual); err != nil {
			t.Error(err)
		}
		w.Write([]byte(`{"status":"accepted","id":"receipt"}`))
	}))
	defer server.Close()
	t.Setenv("MERQA_HOST_MAIL_URL", server.URL)
	t.Setenv("MERQA_HOST_EDGE_TOKEN", "shop-token")
	c := Client{HTTP: server.Client()}
	for _, tc := range []struct{ profile, from, name, reply string }{
		{`{}`, "hello@store.test", "商店", "help@store.test"},
		{`{"name":"Acme","domain":"store.test","local_part":"care","reply_to":"team@store.test"}`, "care@store.test", "Acme", "team@store.test"},
		{`{"domain":"previous.test","local_part":"care"}`, "hello@store.test", "商店", "help@store.test"},
	} {
		cfg := Config{managed: true, Provider: "managed", From: "hello@store.test", customDomain: "store.test"}
		if _, _, _, err := cfg.ApplySender([]byte(tc.profile), "商店", "help@store.test"); err != nil {
			t.Fatal(err)
		}
		_, err := c.Send(t.Context(), cfg, Message{Key: "test", From: cfg.From, Subject: "Order", Text: "Thank you", To: []string{"buyer@example.org"}})
		if err != nil || actual.SenderName != tc.name || actual.From != tc.from || actual.ReplyTo != tc.reply {
			t.Fatal(err, actual)
		}
	}
	for _, p := range []SenderProfile{{Name: "a\r\nBcc: b"}, {Name: "=?UTF-8?Q?bad?="}, {ReplyTo: "bad@example.org,other@example.org"}, {LocalPart: "other"}, {Domain: "store.test", LocalPart: "other@example.org"}} {
		if p.Valid() {
			t.Fatal("accepted unsafe identity", p)
		}
	}
}

func TestManagedPreflightFailure(t *testing.T) {
	s := httptest.NewTLSServer(http.NotFoundHandler())
	t.Setenv("MERQA_HOST_MAIL_URL", s.URL)
	t.Setenv("MERQA_HOST_EDGE_TOKEN", "test")
	c := Client{HTTP: s.Client()}
	s.Close()
	if _, e := c.sendManaged(t.Context(), Message{}); e != ErrTemporary {
		t.Fatal("dial failure", e)
	}
	t.Setenv("MERQA_HOST_EDGE_TOKEN", "")
	if _, e := c.sendManaged(t.Context(), Message{}); e != ErrConfiguration {
		t.Fatal("missing credentials", e)
	}
}
