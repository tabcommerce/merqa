package translations

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Exercise the actual Storefront SQL without importing another service's
// internal package or duplicating the read-side precedence rules in Go.
func storefrontQuery(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("../../../../storefront/internal/persistence/postgres/queries/translations.sql")
	if err != nil {
		t.Fatal(err)
	}
	_, body, ok := strings.Cut(string(b), "-- name: "+name+" :")
	if !ok {
		t.Fatalf("missing storefront query %s", name)
	}
	_, body, _ = strings.Cut(body, "\n")
	query, _, _ := strings.Cut(body, "-- name:")
	return strings.NewReplacer("@object_type", "$1", "@value", "$2", "@column_2", "$2", "@market_id", "$3", "@locale", "$4").Replace(query)
}

func TestTranslationMarketProjectionAndScopedSlugs(t *testing.T) {
	tx, store := fieldTx(t)
	ctx := t.Context()
	k := FieldTarget{StoreID: store, ObjectType: "product", ObjectID: 17}
	put := func(k FieldTarget, v, clearance string) error {
		snapshot := SourceField{Text: "Original", FreeSlug: clearance}
		_, err := WriteField(ctx, tx, k, snapshot, emptyEdit(t, tx, k, snapshot, &v))
		return err
	}
	save := func(market, locale, field, value string) {
		t.Helper()
		k.MarketID, k.Locale, k.Field = market, locale, field
		if err := put(k, value, value); err != nil {
			t.Fatal(err)
		}
	}
	save("ca", "", "title", "Market")
	save("", "fr_FR", "title", "Global")
	save("ca", "fr_FR", "title", "Specific")
	save("", "fr_FR", "slug", "tasse")
	save("ca", "fr_FR", "slug", "tasse-ca")
	other := k
	other.ObjectID++
	if err := put(other, "tasse", "tasse"); !errors.Is(err, ErrFieldConflict) {
		t.Fatalf("overlapping inherited slug: %v", err)
	}
	if err := put(other, "x", ""); !errors.Is(err, ErrFieldConflict) {
		t.Fatalf("unconfirmed canonical occupancy: %v", err)
	}
	for _, bad := range []string{"../x", "foo/bar", "a%2fb", "https://x", "UPPER"} {
		if err := put(other, bad, bad); !errors.Is(err, ErrInvalidField) {
			t.Fatalf("unsafe slug %q: %v", bad, err)
		}
	}
	other.MarketID = "fr"
	if err := put(other, "tasse-ca", "tasse-ca"); err != nil {
		t.Fatalf("disjoint markets: %v", err)
	}
	other.MarketID = "ca"
	other.ObjectType = "merqa_collection"
	if err := put(other, "all", "all"); !errors.Is(err, ErrInvalidField) {
		t.Fatalf("reserved: %v", err)
	}
	peer, b := fieldTx(t)
	// The Storefront reads a store's translations whatever source wrote them: only the store separates them.
	sk := k
	sk.StoreID, sk.Field = b, "title"
	value := "Other tenant"
	snap := SourceField{Text: "Original"}
	if _, err := WriteField(ctx, peer, sk, snap, emptyEdit(t, peer, sk, snap, &value)); err != nil {
		t.Fatal(err)
	}
	q := storefrontQuery(t, "ProjectTranslationFields")
	for _, c := range []struct {
		store             uuid.UUID
		m, l, title, slug string
	}{{store, "ca", "fr_FR", "Specific", "tasse-ca"}, {store, "fr", "fr_FR", "Global", "tasse"}, {store, "ca", "en_US", "Market", ""}, {store, "fr", "en_US", "", ""}, {b, "ca", "fr_FR", "Other tenant", ""}, {b, "fr", "en_US", "", ""}} {
		reader := tx
		if c.store == b {
			reader = peer
		}
		rows, err := reader.Query(ctx, q, "product", []int64{17}, c.m, c.l)
		if err != nil {
			t.Fatal(err)
		}
		values := map[string]string{}
		for rows.Next() {
			var id int64
			var field, value string
			if err := rows.Scan(&id, &field, &value); err != nil {
				t.Fatal(err)
			}
			if id != 17 {
				t.Fatal(id)
			}
			values[field] = value
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if values["title"] != c.title || values["slug"] != c.slug {
			t.Fatalf("%s/%s %v want %q/%q", c.m, c.l, values, c.title, c.slug)
		}
	}
	reverse := storefrontQuery(t, "FindTranslatedSlug")
	for _, c := range []struct {
		market, slug string
		want         int64
	}{{"ca", "tasse", 0}, {"ca", "tasse-ca", 17}, {"fr", "tasse", 17}, {"fr", "tasse-ca", 18}} {
		var id int64
		err := tx.QueryRow(ctx, reverse, "product", c.slug, c.market, "fr_FR").Scan(&id)
		if c.want == 0 && errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil || id != c.want {
			t.Fatalf("reverse %v: %d %v", c, id, err)
		}
	}
}
