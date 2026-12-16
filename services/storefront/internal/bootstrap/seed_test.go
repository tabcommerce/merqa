package bootstrap

import (
	"context"
	"crypto/sha256"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/storeidentity"
	"tabcommerce.io/starter"
	"tabcommerce.io/themeproto"
)

// seedStore writes a store named name that answers host with the starter as
// its live theme, the way the API does, and returns the store and theme ids.
// The store sells from its own commerce tables; it has no other origin.
func seedStore(t *testing.T, pool *pgxpool.Pool, host, name string, configure ...func(map[string][]byte)) (uuid.UUID, uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	var store, themeID uuid.UUID
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	store = uuid.New()
	must(storeidentity.Init(ctx, pool, store, name))
	_, err := pool.Exec(ctx, "UPDATE stores SET password_enabled=false")
	must(err)
	_, err = pool.Exec(ctx, `INSERT INTO domains (host, kind) VALUES ($1, 'custom')`, host)
	must(err)
	must(pool.QueryRow(ctx, `INSERT INTO themes (name, role) VALUES ('Atelier', 'main') RETURNING id`).Scan(&themeID))
	files, err := starter.Files()
	must(err)
	for _, apply := range configure {
		apply(files)
	}
	for p, body := range files {
		sum := sha256.Sum256(body)
		if !themeproto.IsAsset(p) {
			_, err = pool.Exec(ctx, `INSERT INTO theme_blobs (sha256, body) VALUES ($1, $2) ON CONFLICT DO NOTHING`, sum[:], body)
			must(err)
		}
		_, err = pool.Exec(ctx, `INSERT INTO theme_files (theme_id, path, sha256, size) VALUES ($1, $2, $3, $4)`, themeID, p, sum[:], len(body))
		must(err)
	}
	recordThemeSnapshot(t, pool, themeID)
	return store, themeID
}

// seedMarkets saves the store's markets document, as the admin does.
func seedMarkets(t *testing.T, pool *pgxpool.Pool, store uuid.UUID, document string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `INSERT INTO store_markets(markets) VALUES ($1::jsonb)
		ON CONFLICT (singleton) DO UPDATE SET markets = EXCLUDED.markets, version = store_markets.version + 1`, document); err != nil {
		t.Fatal(err)
	}
}

// Raw database fixtures observe the same sealed-revision boundary as API writers.
func recordThemeSnapshot(t *testing.T, db interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}, id uuid.UUID) {
	t.Helper()
	_, e := db.Exec(context.Background(), `WITH r AS (
 INSERT INTO theme_revisions(theme_id,theme_version,source,digest)
 SELECT t.id,t.version,'baseline',sha256(COALESCE((SELECT string_agg(convert_to(f.path,'UTF8')||decode('00','hex')||f.sha256,''::bytea ORDER BY f.path COLLATE "C") FROM theme_files f WHERE f.theme_id=t.id),''::bytea))
 FROM themes t WHERE t.id=$1 RETURNING id,theme_id
 ) INSERT INTO theme_revision_files(revision_id,path,sha256,size)
 SELECT r.id,f.path,f.sha256,f.size FROM r JOIN theme_files f ON f.theme_id=r.theme_id`, id)
	if e != nil {
		t.Fatal(e)
	}
}
