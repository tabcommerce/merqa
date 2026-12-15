package storeexit

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
)

func TestExitRedirectsPristineRoundTrip(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	a, b, other := pgtest.Store(t, db), uuid.New(), uuid.New()
	old := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	empty := uuid.MustParse("00000000-0000-0000-0000-000000000002")
	const lastID = 9007199254740997
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	{
		store := a
		exec(`INSERT INTO commerce.storefront_redirect_versions(source_id,revision,last_id) VALUES ($1, 27, $3), ($2, 17, 91)`, old, empty, int64(lastID))
		exec(`INSERT INTO commerce.storefront_redirects(source_id,id,source_path,target,kind,resource_id) SELECT $1, n, '/old-'||n, '/landing?shop='||$2::text, 'manual', 0 FROM generate_series(1,250) n`, old, store.String())
		exec(`INSERT INTO commerce.storefront_redirects(source_id,id,source_path,target,kind,resource_id) VALUES ($1, 9007199254740993, '/retired', '', 'product', 9007199254740995)`, old)
		exec(`INSERT INTO commerce.storefront_redirect_receipts(source_id,key,intent,response,expires_at) VALUES ($1, 'not-for-export', sha256('secret'), '{}', now())`, old)
	}
	export := func(store uuid.UUID) ([]byte, int64) {
		t.Helper()
		var buf bytes.Buffer
		n, err := WriteRedirects(ctx, sqlc.New(db), store, time.Time{}, &buf)
		if err != nil {
			t.Fatal(err)
		}
		return buf.Bytes(), n
	}
	raw, n := export(a)

	var doc struct {
		Version int       `json:"version"`
		Store   uuid.UUID `json:"store_id"`
		Scopes  []struct {
			Source   uuid.UUID           `json:"source_id"`
			Revision int64               `json:"revision"`
			LastID   int64               `json:"last_id"`
			Rows     []map[string]string `json:"rows"`
		} `json:"scopes"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if n != 253 || doc.Version != 1 || doc.Store != uuid.Nil || len(doc.Scopes) != 2 || bytes.Contains(raw, []byte(b.String())) || bytes.Contains(raw, []byte("not-for-export")) {
		t.Fatal("wrong redirect envelope, tenant, count or replay receipt exported")
	}
	s, e := doc.Scopes[0], doc.Scopes[1]
	if s.Source != old || s.Revision != 27 || s.LastID != lastID || len(s.Rows) != 251 || e.Source != empty || e.Revision != 17 || e.LastID != 91 || e.Rows == nil || len(e.Rows) != 0 {
		t.Fatal("lost historical rows, deleted-empty scope or allocation state")
	}
	alias := s.Rows[250]
	if len(alias) != 5 || alias["id"] != "9007199254740993" || alias["source"] != "/retired" || alias["target"] != "" || alias["kind"] != "product" || alias["resource_id"] != "9007199254740995" {
		t.Fatal("lost identity-only alias", alias)
	}
	restore := func(store uuid.UUID, data []byte, want int64) error {
		return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			return RestoreRedirects(ctx, exitrestore.New(tx), store, time.Time{}, bytes.NewReader(data), want)
		})
	}
	if err := restore(other, raw, n); err == nil {
		t.Fatal("restored another store's member")
	}
	exec(`DELETE FROM commerce.storefront_redirect_versions`)
	// A disjoint, existing scope makes the entire redirect namespace nonpristine.
	foreignScope := uuid.New()
	exec(`INSERT INTO commerce.storefront_redirect_versions(source_id) VALUES ($1)`, foreignScope)
	if err := restore(a, raw, n); err == nil {
		t.Fatal("merged into nonpristine namespace")
	}
	exec(`DELETE FROM commerce.storefront_redirect_versions WHERE source_id=$1`, foreignScope)
	for _, tc := range []struct {
		name string
		data []byte
		want int64
	}{
		{"malformed tail", append(bytes.Clone(raw), '{'), n},
		{"trailing document after oversized whitespace", append(bytes.Clone(raw), strings.Repeat(" ", 1<<16)+"{}"...), n},
		{"wrong count", raw, n - 1},
		{"cross-page chain", bytes.Replace(raw, []byte("/landing?shop="+a.String()), []byte("/retired?sale=yes"), 1), n},
		{"noncanonical source", bytes.Replace(raw, []byte(`"/retired"`), []byte(`"/retired/"`), 1), n},
		{"reserved source", bytes.Replace(raw, []byte(`"/retired"`), []byte(`"/collections/all"`), 1), n},
		{"noncanonical target", bytes.Replace(raw, []byte("/landing?shop="), []byte("/landing/?shop="), 1), n},
		{"alias with cached URL", bytes.Replace(raw, []byte(`"target":""`), []byte(`"target":"/cached/"`), 1), n},
		{"allocation overrun", bytes.Replace(raw, []byte(`"9007199254740993"`), []byte(`"9007199254740998"`), 1), n},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := restore(a, tc.data, tc.want); err == nil {
				t.Fatal("accepted invalid member")
			}
			var state int
			if err := db.QueryRow(ctx, `SELECT count(*) FROM commerce.storefront_redirect_versions`).Scan(&state); err != nil || state != 0 {
				t.Fatalf("late failure left scope(s): %d, %v", state, err)
			}
		})
	}
	if err := restore(a, raw, n); err != nil {
		t.Fatal(err)
	}
	restored, count := export(a)
	if n != count || !bytes.Equal(raw, restored) {
		t.Fatal("redirect member did not re-export losslessly")
	}

	var receipts int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM commerce.storefront_redirect_receipts`).Scan(&receipts); err != nil || receipts != 0 {
		t.Fatal("restored replay receipts", receipts, err)
	}
}
