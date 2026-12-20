package translations

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/richtext"
)

var (
	ErrFieldConflict = errors.New("translation revision, source or slug occupancy changed")
	ErrInvalidField  = errors.New("invalid translation field")
	// ErrCategoryUnmapped reports a source category that never became a collection.
	ErrCategoryUnmapped = errors.New("source category has no collection")
	marketKey           = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
	slugSegment         = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N}_-]*$`)
)

// FieldTarget is constructed by the authorized caller, not decoded from an
// HTTP edit. StoreID identifies the store that owns the field.
type FieldTarget struct {
	StoreID                 uuid.UUID
	ObjectType              string
	ObjectID                int64
	MarketID, Locale, Field string
}

var fieldsByType = map[string][]string{
	"product":          {"title", "description", "short_description", "slug", "seo_title", "seo_description"},
	"product_variant":  {"title", "description"},
	"merqa_collection": {"title", "description", "slug"},
	"page":             {"title", "content", "slug"}, "post": {"title", "content", "excerpt", "slug"},
	"menu_item": {"title"}, "product_option": {"name"}, "product_option_value": {"name"}, "metafield_definition": {"name"}, "metafield_value": {"label"}, "image": {"alt"},
}

// CollectionField returns where a source category's translation is stored: the
// same field of the collection the category became
// (packages/contracts/catalog-collections.md §2.4). k names the category by its
// ID in the source and any object type; a category without a conversion receipt
// has no destination, and the caller reports its fields instead of storing them.
func CollectionField(ctx context.Context, db sqlc.DBTX, source uuid.UUID, k FieldTarget) (FieldTarget, error) {
	id, err := sqlc.New(db).ConversionCollection(ctx, sqlc.ConversionCollectionParams{SourceID: source, CategoryID: k.ObjectID})
	if errors.Is(err, pgx.ErrNoRows) {
		return FieldTarget{}, ErrCategoryUnmapped
	}
	if err != nil {
		return FieldTarget{}, err
	}
	k.ObjectType, k.ObjectID = "merqa_collection", id
	if !k.valid() {
		return FieldTarget{}, ErrInvalidField
	}
	return k, nil
}

func (k FieldTarget) valid() bool {
	if k.ObjectType == "checkout" {
		return k.StoreID != uuid.Nil && k.ObjectID == 1 && k.MarketID == "" && localePattern.MatchString(k.Locale) && checkoutKey(k.Field)
	}
	return k.StoreID != uuid.Nil && k.ObjectID > 0 &&
		slices.Contains(fieldsByType[k.ObjectType], k.Field) && (k.MarketID != "" || k.Locale != "") &&
		(k.MarketID == "" || marketKey.MatchString(k.MarketID)) && (k.Locale == "" || localePattern.MatchString(k.Locale))
}

// An absent override has no row to supply a revision. Bind its comparison
// token to the whole key: a stale first edit must not apply after a switch
// to a different source with the same object number and identical text.
func (k FieldTarget) missingRevision() uuid.UUID {
	key, _ := json.Marshal([]any{"translation-field/v1", k.ObjectType, k.ObjectID, k.MarketID, k.Locale, k.Field})
	return uuid.NewHash(sha256.New(), k.StoreID, key, 8)
}

// SourceField comes from the caller's pinned source field, including the
// effective market source if applicable. For a slug set, FreeSlug is the
// exact candidate confirmed available to this object in the affected routes.
// Unknown occupancy is not a free route. Neither value comes from the client.
type SourceField struct{ Text, FreeSlug string }

type FieldEdit struct {
	ExpectedRevision uuid.UUID
	SourceDigest     string
	Value            *string
}

type FieldState struct {
	Value        *string
	Revision     uuid.UUID
	SourceDigest string // current source for a subsequent edit, not the baseline
	Outdated     bool
}

// ReadField reads the exact editor scope. It does not turn inherited display
// values into explicit overrides or invent a baseline for an absent row.
func ReadField(ctx context.Context, db sqlc.DBTX, k FieldTarget, source SourceField) (FieldState, error) {
	if !k.valid() {
		return FieldState{}, ErrInvalidField
	}
	digest := sourceDigest(source.Text)
	r, err := sqlc.New(db).GetTranslationField(ctx, sqlc.GetTranslationFieldParams{ObjectType: k.ObjectType, ObjectID: k.ObjectID, MarketID: k.MarketID, Locale: k.Locale, Field: k.Field})
	if errors.Is(err, pgx.ErrNoRows) {
		return FieldState{SourceDigest: digest, Revision: k.missingRevision()}, nil
	}
	if err != nil {
		return FieldState{}, err
	}
	if r.Value == "" {
		return FieldState{SourceDigest: digest, Revision: r.Revision}, nil
	}
	return FieldState{Value: &r.Value, Revision: r.Revision, SourceDigest: digest, Outdated: digest != r.SourceDigest}, nil
}

func fieldValue(k FieldTarget, raw string) (string, error) {
	if !utf8.ValidString(raw) || strings.ContainsRune(raw, 0) || len(raw) > 200000 {
		return "", ErrInvalidField
	}
	v := strings.TrimSpace(raw)
	switch k.Field {
	case "slug":
		if len(v) > 200 || v != strings.ToLower(v) || !slugSegment.MatchString(v) || (k.ObjectType == "merqa_collection" && v == "all") {
			return "", ErrInvalidField
		}
	case "description", "short_description", "content":
		// These edits are HTML, not classic WP source requiring autop. Use the
		// catalog renderer's HTML-block input so sanitization does not invent
		// paragraphs around an inline element when restoring a saved value.
		v = strings.TrimSpace(richtext.RenderHTML("<!-- wp:html -->"+v, nil))
	}
	if v == "" || len(v) > 200000 {
		return "", ErrInvalidField
	}
	return v, nil
}

// WriteField is the PG-only, pre-cutover writer. The caller owns the short
// read-committed transaction and pins source/route facts through its commit;
// rollback on error when editing multiple fields of an object atomically.
func WriteField(ctx context.Context, tx pgx.Tx, k FieldTarget, source SourceField, edit FieldEdit) (uuid.UUID, error) {
	if !k.valid() || !digestPattern.MatchString(edit.SourceDigest) {
		return uuid.Nil, ErrInvalidField
	}
	q := sqlc.New(tx)
	if err := q.LockTranslationFields(ctx); err != nil {
		return uuid.Nil, err
	}
	state, err := ReadField(ctx, tx, k, source)
	if err != nil {
		return uuid.Nil, err
	}
	if state.Revision != edit.ExpectedRevision || state.SourceDigest != edit.SourceDigest {
		return uuid.Nil, ErrFieldConflict
	}
	var v string
	if edit.Value == nil {
		if state.Value == nil {
			return state.Revision, nil
		}
		// Record absence without reissuing the original never-written revision.
	} else {
		v, err = fieldValue(k, *edit.Value)
		if err != nil {
			return uuid.Nil, err
		}
	}
	if k.Field == "slug" && v != "" {
		if source.FreeSlug != v {
			return uuid.Nil, ErrFieldConflict
		}
		taken, err := q.TranslationSlugClaimed(ctx, sqlc.TranslationSlugClaimedParams{ObjectType: k.ObjectType, ObjectID: k.ObjectID, MarketID: k.MarketID, Locale: k.Locale, Value: v})
		if err != nil {
			return uuid.Nil, err
		}
		if taken {
			return uuid.Nil, ErrFieldConflict
		}
	}
	if state.Value != nil && *state.Value == v && !state.Outdated {
		return state.Revision, nil
	}
	rev := uuid.New()
	err = q.PutTranslationField(ctx, sqlc.PutTranslationFieldParams{ObjectType: k.ObjectType, ObjectID: k.ObjectID, MarketID: k.MarketID, Locale: k.Locale, Field: k.Field, Value: v, SourceDigest: state.SourceDigest, Revision: rev})
	if err != nil {
		return uuid.Nil, err
	}
	return rev, nil
}
