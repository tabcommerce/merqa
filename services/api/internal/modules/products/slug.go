package products

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// slugSeparator is every run of characters a handle cannot carry.
var slugSeparator = regexp.MustCompile(`[^\pL\pN]+`)

// nextFreeSlug is base, or base-1, base-2… the first one no product holds (Shopify's rule for a handle
// made from a title). A name with nothing a handle can carry makes "product".
func nextFreeSlug(base string, taken []string) string {
	if base == "" {
		base = "product"
	}
	held := make(map[string]bool, len(taken))
	for _, s := range taken {
		held[s] = true
	}
	slug := base
	for n := 1; held[slug]; n++ {
		slug = base + "-" + strconv.Itoa(n)
	}
	return slug
}

// generatedSlug is the handle a new product gets from its name. The caller holds the catalog write lock,
// so no other product write takes the same handle before this one is stored.
func generatedSlug(ctx context.Context, q *sqlc.Queries, name string) (string, error) {
	base := strings.Trim(slugSeparator.ReplaceAllString(strings.ToLower(name), "-"), "-")
	lookup := base
	if lookup == "" {
		lookup = "product"
	}
	taken, err := q.ProductSlugsFrom(ctx, lookup)
	if err != nil {
		return "", err
	}
	return nextFreeSlug(base, taken), nil
}

// slugTakenError: products_store_id_slug_key refused a handle the caller chose. It answers as the
// merchant's 422 slug_taken and still unwraps to the PostgreSQL error, which an import reads to skip
// the record.
type slugTakenError struct {
	refusal *adminerr.Error
	cause   error
}

func (e *slugTakenError) Error() string   { return e.refusal.Error() }
func (e *slugTakenError) Unwrap() []error { return []error{e.refusal, e.cause} }

// slugRefusal turns the products handle constraint into slug_taken; any other error passes through.
func slugRefusal(err error) error {
	var pg *pgconn.PgError
	if !errors.As(err, &pg) || pg.Code != "23505" || pg.ConstraintName != "products_store_id_slug_key" {
		return err
	}
	return &slugTakenError{cause: err, refusal: &adminerr.Error{Status: 422, Code: "slug_taken",
		Message: "Another product already uses this URL handle. Choose a different one.", Data: map[string]any{"field": "slug"}}}
}
