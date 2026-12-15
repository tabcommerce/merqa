// Package sourcetest is a read-only WooCommerce sample for tests: a stand-in for the Merqa
// Migrator reader (apps/merqa-migrator) that serves a recorded store over the reader's signed
// export routes. It verifies requests the way the plugin's Pairing and Export classes do.
package sourcetest

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

//go:embed sample/*.json
var sample embed.FS

// Totals are the record counts of the embedded sample, by resource.
var Totals = map[string]int64{"terms": 11, "products": 4, "variations": 2, "media": 3, "customers": 2, "orders": 3, "reviews": 2, "content": 2}

// Reader is the sample site.
type Reader struct {
	*httptest.Server
	mu sync.Mutex
	// PublicKey is the site's MERQA_MIGRATOR_PUBLIC_KEY: the standard Base64 of the raw key.
	publicKey string
	nonces    map[string]bool
	requests  []string
	refuse    http.HandlerFunc
	items     map[string][]json.RawMessage
}

var nonce = regexp.MustCompile(`^[a-f0-9]{32}$`)

// New starts the sample site. extraCustomers adds that many generated customers after the
// recorded ones, for reads that span several pages.
func New(t testing.TB, extraCustomers int) *Reader {
	t.Helper()
	r := &Reader{nonces: map[string]bool{}, items: map[string][]json.RawMessage{}}
	for resource := range Totals {
		raw, err := sample.ReadFile("sample/" + resource + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var items []json.RawMessage
		if err = json.Unmarshal(raw, &items); err != nil {
			t.Fatal(resource, err)
		}
		r.items[resource] = items
	}
	r.items["redirection"] = []json.RawMessage{json.RawMessage(`{"id":11,"from":"/legacy-sale/","to":"/sale/"}`)}
	r.items["rankmath_redirects"] = []json.RawMessage{}
	r.items["translations"] = []json.RawMessage{json.RawMessage(`{"id":7,"kind":"product","original":201,"locale":"fr_FR","fields":[{"name":"title","source":"Oxford shirt","value":"Chemise Oxford"}]}`)}
	for i := range extraCustomers {
		r.items["customers"] = append(r.items["customers"], json.RawMessage(fmt.Sprintf(
			`{"id":"%d","email":"buyer%d@example.test","display_name":"Buyer","registered_at":"2025-04-01 00:00:00","accepts_marketing":false}`, 1000+i, i)))
	}
	r.Server = httptest.NewServer(http.HandlerFunc(r.serve))
	t.Cleanup(r.Close)
	return r
}

// UseRecording serves pages exported by the PHP reader through the same signature-checking transport.
// Configure the sample before opening a session.
func (r *Reader) UseRecording(t testing.TB, items map[string][]json.RawMessage) {
	t.Helper()
	for resource := range r.items {
		rows, ok := items[resource]
		if !ok {
			t.Fatal("missing recorded resource", resource)
		}
		if rows == nil {
			rows = []json.RawMessage{}
		}
		r.items[resource] = rows
	}
}

// Pair configures the key the owner copied from the Admin.
func (r *Reader) Pair(publicKey string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.publicKey = publicKey
}

// Refuse answers every request with h instead of the sample; nil restores the sample.
func (r *Reader) Refuse(h http.HandlerFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.refuse = h
}

// Requests lists the "METHOD path" of every request received.
func (r *Reader) Requests() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.requests...)
}

func refuse(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"code": code, "message": "Refused.", "data": map[string]int{"status": status}})
}

func (r *Reader) serve(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	r.requests = append(r.requests, req.Method+" "+req.URL.Path)
	key, override := r.publicKey, r.refuse
	r.mu.Unlock()
	if override != nil {
		override(w, req)
		return
	}
	const prefix = "/wp-json"
	route := strings.TrimPrefix(req.URL.Path, prefix)
	resource := strings.TrimPrefix(route, "/merqa-migrator/v1/export/")
	if !strings.HasPrefix(req.URL.Path, prefix) || r.items[resource] == nil {
		refuse(w, 404, "rest_no_route")
		return
	}
	body, _ := io.ReadAll(req.Body)
	// Pairing::verify.
	stamp, _ := strconv.ParseInt(req.Header.Get("X-Merqa-Timestamp"), 10, 64)
	public, _ := base64.StdEncoding.DecodeString(key)
	signature, _ := base64.StdEncoding.DecodeString(req.Header.Get("X-Merqa-Signature"))
	digest := sha256.Sum256(body)
	signed := strings.Join([]string{"merqa-migrator-v1", "POST", route, req.Header.Get("X-Merqa-Timestamp"), req.Header.Get("X-Merqa-Nonce"), hex.EncodeToString(digest[:])}, "\n")
	skew := time.Now().Unix() - stamp
	if req.URL.RawQuery != "" || req.Method != http.MethodPost || !strings.HasPrefix(req.Header.Get("Content-Type"), "application/json") ||
		skew > 300 || skew < -300 || !nonce.MatchString(req.Header.Get("X-Merqa-Nonce")) || len(public) != ed25519.PublicKeySize ||
		len(signature) != ed25519.SignatureSize || !ed25519.Verify(public, []byte(signed), signature) {
		refuse(w, 401, "invalid_signature")
		return
	}
	// Pairing::claim.
	r.mu.Lock()
	replayed := r.nonces[req.Header.Get("X-Merqa-Nonce")]
	r.nonces[req.Header.Get("X-Merqa-Nonce")] = true
	r.mu.Unlock()
	if replayed {
		refuse(w, 409, "nonce_rejected")
		return
	}
	// Export::handle.
	var in map[string]json.Number
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	cursor, size := int64(-1), int64(0)
	if decoder.Decode(&in) == nil && len(in) == 2 {
		if n, err := in["cursor"].Int64(); err == nil {
			cursor = n
		}
		size, _ = in["page_size"].Int64()
	}
	if cursor < 0 || size < 1 || size > 50 {
		refuse(w, 422, "invalid_page")
		return
	}
	page := []json.RawMessage{}
	last := cursor
	// Recordings follow export order. Variation IDs can decrease across pages.
	after := cursor == 0
	for _, item := range r.items[resource] {
		var head struct {
			ID json.Number `json:"id"`
		}
		_ = json.Unmarshal(item, &head)
		id, _ := head.ID.Int64()
		if resource == "variations" && !after {
			after = id == cursor
			continue
		}
		if (resource == "variations" || id > cursor) && int64(len(page)) < size {
			page, last = append(page, item), id
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{"items": page, "cursor": last, "done": int64(len(page)) < size})
}

// SetOrders supplies a multi-page historical-order recording before pairing.
func (r *Reader) SetOrders(rows []json.RawMessage) { r.items["orders"] = rows }
