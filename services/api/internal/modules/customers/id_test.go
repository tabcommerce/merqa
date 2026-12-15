package customers

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"
)

func testIDs(t *testing.T, seed byte) *IDs {
	t.Helper()
	ids, err := NewIDs(bytes.Repeat([]byte{seed}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

// API3-05: a customer id in a URL or an audit row does not reveal the email; only the API opens it.
func TestCustomerIDIsOpaqueAndRoundTrips(t *testing.T) {
	ids := testIDs(t, 1)
	id := ids.ID("Ann@Example.test")
	if !strings.HasPrefix(id, "c1_") || strings.Contains(strings.ToLower(id), "ann") {
		t.Fatalf("id %q is not opaque", id)
	}
	legacy := base64.RawURLEncoding.EncodeToString([]byte("ann@example.test"))
	if strings.Contains(id, legacy) {
		t.Fatalf("id %q carries the base64 email", id)
	}
	if again := ids.ID("ann@example.test"); again != id {
		t.Fatalf("ids differ by case or call: %q vs %q", id, again)
	}
	if other := ids.ID("bob@example.test"); other == id {
		t.Fatal("two emails share an id")
	}
	email, ok := ids.Email(id)
	if !ok || email != "ann@example.test" {
		t.Fatalf("Email(%q) = %q, %t", id, email, ok)
	}
	long := strings.Repeat("a", 64) + "@" + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." + strings.Repeat("d", 61)
	if len(long) != 254 || len(ids.ID(long)) > 400 {
		t.Fatalf("a 254-character email gives a %d-character id; routes accept 400", len(ids.ID(long)))
	}
}

func TestCustomerIDRefusesLegacyTamperedAndForeignIDs(t *testing.T) {
	ids := testIDs(t, 1)
	id := ids.ID("ann@example.test")
	raw, _ := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(id, "c1_"))
	raw[len(raw)-1] ^= 1
	tampered := "c1_" + base64.RawURLEncoding.EncodeToString(raw)
	for name, candidate := range map[string]string{
		"legacy base64 email": base64.RawURLEncoding.EncodeToString([]byte("ann@example.test")),
		"tampered":            tampered,
		"other key":           testIDs(t, 2).ID("ann@example.test"),
		"padding":             id + "=",
		"empty":               "c1_",
		"garbage":             "c1_!!!!",
	} {
		if email, ok := ids.Email(candidate); ok {
			t.Errorf("%s: Email(%q) = %q, want refused", name, candidate, email)
		}
	}
	if _, err := NewIDs([]byte("short")); err == nil {
		t.Error("a short key was accepted")
	}
}
