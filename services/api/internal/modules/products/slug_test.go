package products

import (
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"tabcommerce.io/api/internal/adminerr"
)

func refusedAsSlugTaken(t *testing.T, err error) {
	t.Helper()
	var e *adminerr.Error
	if !errors.As(err, &e) || e.Status != 422 || e.Code != "slug_taken" || e.Data["field"] != "slug" {
		t.Fatalf("want 422 slug_taken on slug, got %v", err)
	}
}

func TestNextFreeSlug(t *testing.T) {
	for _, c := range []struct {
		base  string
		taken []string
		want  string
	}{
		{"t-shirt", nil, "t-shirt"},
		{"t-shirt", []string{"t-shirt"}, "t-shirt-1"},
		{"t-shirt", []string{"t-shirt", "t-shirt-1", "t-shirt-3"}, "t-shirt-2"},
		{"t-shirt", []string{"t-shirt-1"}, "t-shirt"},
		{"t-shirt", []string{"t-shirt", "t-shirt-blue"}, "t-shirt-1"},
		{"", nil, "product"},
		{"", []string{"product"}, "product-1"},
	} {
		if got := nextFreeSlug(c.base, c.taken); got != c.want {
			t.Errorf("%q %v: got %q, want %q", c.base, c.taken, got, c.want)
		}
	}
}

// A handle made from the name never collides: a second "T-Shirt" saves as t-shirt-1, like Shopify. A handle
// the caller chose is theirs to change, so a taken one is refused with slug_taken on the slug field.
func TestProductHandles(t *testing.T) {
	s, a := catalogFixture(t)
	ctx := t.Context()
	name := "Dup Slug Probe"
	var got []string
	for range 3 {
		p, err := s.Create(ctx, a, ProductInput{Name: &name})
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, p.Slug)
	}
	if !slices.Equal(got, []string{"dup-slug-probe", "dup-slug-probe-1", "dup-slug-probe-2"}) {
		t.Fatalf("generated handles %v", got)
	}

	t.Run("an empty handle is generated too", func(t *testing.T) {
		empty := ""
		p, err := s.Create(ctx, a, ProductInput{Name: &name, Slug: &empty})
		if err != nil || p.Slug != "dup-slug-probe-3" {
			t.Fatal(p.Slug, err)
		}
	})

	t.Run("a chosen handle that is taken is refused on create", func(t *testing.T) {
		other, slug := "Other Name", "dup-slug-probe"
		_, err := s.Create(ctx, a, ProductInput{Name: &other, Slug: &slug})
		refusedAsSlugTaken(t, err)
	})

	t.Run("a chosen handle that is taken is refused on update", func(t *testing.T) {
		other := "Renamed"
		p, err := s.Create(ctx, a, ProductInput{Name: &other})
		if err != nil {
			t.Fatal(err)
		}
		slug := "dup-slug-probe-1"
		_, err = s.Update(ctx, a, p.ID, ProductInput{Slug: &slug})
		refusedAsSlugTaken(t, err)
		// Its own handle is not a conflict.
		own := p.Slug
		if _, err := s.Update(ctx, a, p.ID, ProductInput{Slug: &own}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("an import still sees the constraint", func(t *testing.T) {
		other, slug := "Imported", "dup-slug-probe"
		err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
			_, err := ImportProduct(ctx, tx, a.StoreID, 0, ProductInput{Name: &other, Slug: &slug})
			return err
		})
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.ConstraintName != "products_store_id_slug_key" {
			t.Fatalf("want the unique violation, got %v", err)
		}
	})
}
