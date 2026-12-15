// Package commercepreview reads the commerce sample of a theme preview: which of the store's own products,
// content and navigation the preview can show for the resources its template names. The rows stay where
// they live in PostgreSQL; nothing is copied, cached or fetched from another system.
package commercepreview

import (
	"context"
	"errors"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	themerefs "tabcommerce.io/themeproto/refs"
)

// MaxRefs bounds the template resources one sample looks up. The sample has at most 500 rows; with this
// bound only variants can fall outside it, never a resource the template names.
const MaxRefs = 200

// ErrNotAdmitted: the session is not a live preview of this store, or the store is paused or leaving.
var ErrNotAdmitted = errors.New("commerce preview unavailable for this store or session")

type Service struct {
	DB *pgxpool.Pool
}

// Entry is one row of the store the preview can show. Kind is product, variation, content (a page, blog or
// article), category, collection or menu. Parent is a variation's product, an article's blog or a
// category's parent, else 0. Handle is the slug, or a menu's handle.
type Entry struct {
	Kind   string `json:"kind"`
	ID     int64  `json:"id"`
	Parent int64  `json:"parent_id,omitempty"`
	Title  string `json:"title"`
	Handle string `json:"handle,omitempty"`
}

// Sample is what one preview draws on, ordered by kind and id.
type Sample struct {
	Entries []Entry `json:"entries"`
	// Discovered: the template names no product, so the products are the store's newest ones.
	Discovered bool `json:"discovered"`
	// Missing are the template's references a shopper cannot see: deleted, unpublished or hidden.
	Missing []themerefs.Ref `json:"missing"`
}

// Empty reports a store without any visible product: the preview then renders the theme's own empty states.
func (s Sample) Empty() bool {
	for _, e := range s.Entries {
		if e.Kind == "product" {
			return false
		}
	}
	return true
}

type key struct {
	kind string
	id   int64
}

// keyOf is the sampled row a template reference names. Images and identities that are not row ids
// (handles, sample data) name none.
func keyOf(ref themerefs.Ref) (key, bool) {
	id, err := strconv.ParseInt(ref.ID, 10, 64)
	if err != nil || id < 1 {
		return key{}, false
	}
	switch ref.Kind {
	case "product", "collection", "menu":
		return key{ref.Kind, id}, true
	case "page", "blog", "article":
		return key{"content", id}, true
	}
	return key{}, false
}

// Open answers the sample of a committed preview session from the store's own rows. refs are the resources
// the previewed template names (themes.Service.PreviewRefs), of which the first MaxRefs distinct ones are
// looked up. A store with an empty catalog is not an error: its sample has no product.
func (s *Service) Open(ctx context.Context, store, session uuid.UUID, refs []themerefs.Ref) (Sample, error) {
	q := sqlc.New(s.DB)
	admitted, err := q.CommercePreviewAdmitted(ctx, session)
	if err != nil {
		return Sample{}, err
	}
	if !admitted {
		return Sample{}, ErrNotAdmitted
	}
	ids := map[string][]int64{"product": {}, "content": {}, "collection": {}, "menu": {}}
	var asked []themerefs.Ref
	seen := map[key]bool{}
	for _, ref := range refs {
		k, ok := keyOf(ref)
		if !ok || seen[k] {
			continue
		}
		if len(asked) == MaxRefs {
			break
		}
		seen[k] = true
		asked = append(asked, ref)
		ids[k.kind] = append(ids[k.kind], k.id)
	}
	rows, err := q.CommercePreviewSample(ctx, sqlc.CommercePreviewSampleParams{ProductIds: ids["product"], ContentIds: ids["content"],
		CollectionIds: ids["collection"], MenuIds: ids["menu"]})
	if err != nil {
		return Sample{}, err
	}
	out := Sample{Entries: make([]Entry, 0, len(rows)), Discovered: len(ids["product"]) == 0, Missing: []themerefs.Ref{}}
	found := map[key]bool{}
	for _, r := range rows {
		out.Entries = append(out.Entries, Entry{Kind: r.Kind, ID: r.ID, Parent: r.ParentID, Title: r.Title, Handle: r.Handle})
		found[key{r.Kind, r.ID}] = true
	}
	for _, ref := range asked {
		if k, _ := keyOf(ref); !found[k] {
			out.Missing = append(out.Missing, themerefs.Ref{Kind: ref.Kind, ID: ref.ID})
		}
	}
	return out, nil
}
