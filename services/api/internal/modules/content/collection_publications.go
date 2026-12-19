package content

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/content/command"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/nativesource"
	"tabcommerce.io/domain/platformevents"
)

func termInvalid(message string) error { return &adminerr.Error{Status: 422, Message: message} }
func catalogEntries(ctx context.Context, q *sqlc.Queries, args sqlc.ReadCatalogContentParams) (ContentList, error) {
	row, err := q.ReadCatalogContent(ctx, args)
	if err != nil {
		return ContentList{}, err
	}
	out := ContentList{Total: int(row.Total), Pages: int((row.Total + int64(args.PageSize) - 1) / int64(args.PageSize))}
	if err = json.Unmarshal(row.Entries, &out.Items); err != nil {
		return ContentList{}, err
	}
	return out, nil
}
func catalogEntry(ctx context.Context, q *sqlc.Queries, store uuid.UUID, kind string, id int64) (ContentEntry, error) {
	out, err := catalogEntries(ctx, q, sqlc.ReadCatalogContentParams{Kind: kind, EntryID: id, PageSize: 1})
	if err != nil {
		return ContentEntry{}, err
	}
	if id < 1 || len(out.Items) != 1 {
		return ContentEntry{}, &adminerr.Error{Status: 404, Message: "Entry not found."}
	}
	return out.Items[0], nil
}
func collectionConfig(ctx context.Context, q *sqlc.Queries, store uuid.UUID, in, old *CollectionSettings) ([]byte, error) {
	if in == nil {
		in = old
	}
	if in == nil {
		in = &CollectionSettings{Mode: "manual"}
	}
	c := *in
	if c.SortOrder == "" {
		c.SortOrder = "title_asc"
	}
	if !slices.Contains([]string{"title_asc", "title_desc", "newest", "oldest"}, c.SortOrder) {
		return nil, termInvalid("Invalid sort order.")
	}
	if c.Sources == nil {
		switch c.Mode {
		case "manual":
			if c.Rules != nil && len(c.Rules.Conditions) > 0 {
				return nil, termInvalid("Manual collections cannot have rules.")
			}
			if c.ProductIDs == nil && old != nil {
				if old.Mode != "manual" {
					return nil, termInvalid("Choose products for the manual collection.")
				}
				c.ProductIDs = old.ProductIDs
			}
		case "automated":
			if c.Rules == nil || len(c.Rules.Conditions) == 0 || len(c.ProductIDs) > 0 {
				return nil, termInvalid("Automated collections require rules.")
			}
		default:
			return nil, termInvalid("Invalid collection mode.")
		}
		c.Sources = []CollectionSource{{ProductIDs: c.ProductIDs, Rules: c.Rules}}
	}
	if len(c.Sources) < 1 || len(c.Sources) > 8 {
		return nil, termInvalid("Choose 1 to 8 collection sources.")
	}
	c.Mode = "manual"
	seen := map[int64]bool{}
	for i, source := range c.Sources {
		if source.Rules != nil {
			if err := source.Rules.validate(); err != nil {
				return nil, err
			}
			if err := validateProductMetafields(ctx, q, source.Rules); err != nil {
				return nil, err
			}
			if len(source.Rules.Conditions) > 0 {
				c.Mode = "automated"
			}
		}
		if source.ProductIDs == nil {
			source.ProductIDs = []int64{}
		}
		if source.ExcludedProductIDs == nil {
			source.ExcludedProductIDs = []int64{}
		}
		c.Sources[i] = source
		for _, list := range [][]int64{source.ProductIDs, source.ExcludedProductIDs} {
			if len(list) > 5000 && (old == nil || len(list) > len(old.ProductIDs)) {
				return nil, termInvalid("A collection selection is too large.")
			}
			distinct := map[int64]bool{}
			for _, id := range list {
				if id <= 0 || distinct[id] {
					return nil, termInvalid("Choose distinct existing products.")
				}
				distinct[id] = true
				seen[id] = true
			}
		}
	}
	ids := make([]int64, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	n, err := q.CountExistingNativeProducts(ctx, ids)
	if err != nil {
		return nil, err
	}
	if int(n) != len(ids) {
		return nil, termInvalid("Choose products from this store.")
	}
	return json.Marshal(c)
}
func (s *Service) saveTerm(ctx context.Context, a audit.Actor, kind string, id int64, version, key string, in ContentInput) (ContentEntry, error) {
	var out, before ContentEntry
	create := id == 0
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		receipt := command.Receipt{Store: a.StoreID, Operation: "admin." + kind + ".create", Key: key}
		if create {
			replay, err := receipt.Claim(ctx, q, in, &out)
			if err != nil || replay {
				return err
			}
		}
		if err := q.LockNativeCatalogWrites(ctx); err != nil {
			return err
		}
		var rev int64
		if !create {
			var err error
			before, err = catalogEntry(ctx, q, a.StoreID, kind, id)
			if err != nil {
				return err
			}
			if before.Version != version {
				return &adminerr.ConflictError{}
			}
			rev, err = strconv.ParseInt(version, 10, 64)
			if err != nil {
				return err
			}
		}
		in.Title = strings.TrimSpace(in.Title)
		if in.Title == "" {
			return termInvalid("Enter a title.")
		}
		term := kind == "brands" || kind == "tags"
		automaticTermSlug := term && create && strings.TrimSpace(in.Slug) == ""
		keepTermSlug := term && !create && in.Slug == before.Slug
		autoHandle := create && kind == "collections" && strings.TrimSpace(in.Slug) == ""
		if autoHandle {
			// The catalog write lock serializes handle allocation with other admin saves.
			handles, err := q.CollectionHandles(ctx)
			if err != nil {
				return err
			}
			taken := make(map[string]bool, len(handles))
			for _, h := range handles {
				taken[h] = true
			}
			base := handle(in.Title)
			if base == "" {
				base = "collection"
			}
			in.Slug = base
			for n := 2; taken[in.Slug]; n++ {
				in.Slug = base + "-" + strconv.Itoa(n)
			}
		} else if in.Slug == "" {
			in.Slug = in.Title
		}
		if keepTermSlug {
			in.Slug = before.Slug
		} else {
			in.Slug = handle(in.Slug)
		}
		if term {
			// The catalog lock also covers inline tag creation by product writes.
			// A name must resolve to a single choice, even after a rename.
			if automaticTermSlug && in.Slug == "" {
				in.Slug = strings.TrimSuffix(kind, "s")
			}
			taken, err := q.CatalogTermConflicts(ctx, sqlc.CatalogTermConflictsParams{
				Kind: kind, EntryID: id, Title: in.Title, Slug: in.Slug,
			})
			if err != nil {
				return err
			}
			if taken.NameTaken && (create || !strings.EqualFold(before.Title, in.Title)) {
				return &adminerr.Error{Status: 422, Message: "This name is already used.", Data: map[string]any{"field": "entry.title"}}
			}
			if taken.SlugTaken {
				if !automaticTermSlug {
					return termInvalid("This handle is already used.")
				}
				// The versioned content API must accept this handle on the next rename.
				base := []rune(in.Slug)
				suffix := "-" + uuid.NewString()
				in.Slug = string(base[:min(len(base), 200-len(suffix))]) + suffix
			}
		}
		if kind == "collections" && (in.Slug == "all" || before.Slug == "all") {
			return termInvalid("The all-products collection is reserved.")
		}
		if kind != "collections" && (in.SEOTitle != nil || in.SEODescription != nil || in.Collection != nil) {
			return termInvalid("Unsupported term settings.")
		}
		var err error
		if !term || create || in.Content != before.Content {
			in.Content, err = CleanRichHTML(in.Content)
			if err != nil {
				return err
			}
		}
		// Imported brand images may have a URL but no media-library ID.
		// A name-only edit keeps the original image snapshot intact.
		keepImage := kind == "brands" && !create && in.ImageID == before.ImageID
		var img []byte
		if in.ImageID > 0 && !keepImage {
			if kind == "tags" {
				return termInvalid("Tags do not have images.")
			}
			img, err = q.GetMediaImage(ctx, in.ImageID)
			if errors.Is(err, pgx.ErrNoRows) {
				return termInvalid("Choose an existing media image.")
			}
			if err != nil {
				return err
			}
		}
		var n int64
		switch kind {
		case "collections":
			cfg, e := collectionConfig(ctx, q, a.StoreID, in.Collection, before.Collection)
			if e != nil {
				return e
			}
			raw, e := json.Marshal(in)
			if e != nil {
				return e
			}
			if create {
				id, err = q.CreateAdminCollection(ctx, sqlc.CreateAdminCollectionParams{Entry: raw, Settings: cfg, Image: img})
			} else {
				n, err = q.UpdateAdminCollection(ctx, sqlc.UpdateAdminCollectionParams{ID: id, Version: rev, Entry: raw, Settings: cfg, Image: img})
			}
		case "brands":
			if create {
				id, err = q.CreateAdminBrand(ctx, sqlc.CreateAdminBrandParams{Title: in.Title, Slug: in.Slug, Description: in.Content, Image: img})
			} else {
				n, err = q.UpdateAdminBrand(ctx, sqlc.UpdateAdminBrandParams{ID: id, Version: rev, Title: in.Title, Slug: in.Slug, Description: in.Content, KeepImage: keepImage, Image: img})
			}
		case "tags":
			if create {
				id, err = q.CreateAdminTag(ctx, sqlc.CreateAdminTagParams{Title: in.Title, Slug: in.Slug, Description: in.Content})
			} else {
				n, err = q.UpdateAdminTag(ctx, sqlc.UpdateAdminTagParams{ID: id, Version: rev, Title: in.Title, Slug: in.Slug, Description: in.Content})
			}
		default:
			return termInvalid("Unknown entry type.")
		}
		if err != nil {
			var pg *pgconn.PgError
			if errors.As(err, &pg) && pg.Code == "23505" && pg.ConstraintName == "collections_store_id_slug_key" {
				return &adminerr.Error{Status: 422, Code: "slug_taken", Message: "Another collection already uses this URL handle. Choose a different one.", Data: map[string]any{"field": "entry.slug"}}
			}
			return err
		}
		if !create && n != 1 {
			return &adminerr.ConflictError{}
		}
		if kind == "collections" {
			err = RecomputeMemberships(ctx, tx, a.StoreID, id)
		} else if !create {
			// A new tag or brand is on no product yet, so it moves nothing.
			var scope termScope
			if scope, err = termRuleScope(ctx, q, kind, id, before.Title, in.Title); err == nil {
				err = scope.recompute(ctx, tx, a.StoreID)
			}
		}
		if err != nil {
			return err
		}
		out, err = catalogEntry(ctx, q, a.StoreID, kind, id)
		if err != nil {
			return err
		}
		if create {
			return receipt.Finish(ctx, q, id, 1, out)
		}
		return nil
	})
	action := "update"
	if create {
		action = "create"
	}
	s.deps.Audit.Record(ctx, a, audit.Write{Action: kind + "." + action, ResourceType: kind, ResourceID: strconv.FormatInt(id, 10), Before: summary(before), After: summary(out)}, err)
	if err != nil {
		return ContentEntry{}, err
	}
	return out, nil
}
func (s *Service) deleteTerm(ctx context.Context, a audit.Actor, kind string, id int64, version string) error {
	var old ContentEntry
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.LockNativeCatalogWrites(ctx); err != nil {
			return err
		}
		var err error
		old, err = catalogEntry(ctx, q, a.StoreID, kind, id)
		if err != nil {
			return err
		}
		if old.Version != version {
			return &adminerr.ConflictError{}
		}
		rev, err := strconv.ParseInt(version, 10, 64)
		if err != nil {
			return err
		}
		params := sqlc.DeleteAdminCollectionParams{ID: id, Version: rev}
		var n int64
		var scope termScope
		if kind != "collections" {
			// Read before the delete takes the links with it.
			if scope, err = termRuleScope(ctx, q, kind, id, old.Title); err != nil {
				return err
			}
		}
		switch kind {
		case "collections":
			if old.Slug == "all" {
				return termInvalid("The all-products collection is reserved.")
			}
			members, readErr := q.LockProductCollectionMemberships(ctx, id)
			if readErr != nil {
				return readErr
			}
			if err := platformevents.Publish(ctx, tx, "product.changed", 0, members.Members...); err != nil {
				return err
			}
			n, err = q.DeleteAdminCollection(ctx, params)
		case "tags":
			n, err = q.DeleteAdminTag(ctx, sqlc.DeleteAdminTagParams(params))
		case "brands":
			n, err = q.DeleteAdminBrand(ctx, sqlc.DeleteAdminBrandParams(params))
		default:
			return termInvalid("Unknown entry type.")
		}
		if err != nil {
			return err
		}
		if n != 1 {
			return &adminerr.ConflictError{}
		}
		if kind != "collections" {
			return scope.recompute(ctx, tx, a.StoreID)
		}
		return platformevents.Publish(ctx, tx, "collection.deleted", 0, id)
	})
	s.deps.Audit.Record(ctx, a, audit.Write{Action: kind + ".delete", ResourceType: kind, ResourceID: strconv.FormatInt(id, 10), Before: summary(old)}, err)
	return err
}

// RecomputeMemberships updates the stored membership and announces affected collections.
// Editing a single collection also changes which collections its affected products belong to.
// Collection 0 is every collection, for a change to something any rule may read.
func RecomputeMemberships(ctx context.Context, tx pgx.Tx, store uuid.UUID, collection int64) error {
	rows, err := sqlc.New(tx).RecomputeCollectionMembers(ctx, sqlc.RecomputeCollectionMembersParams{Collections: []int64{collection}, Products: []int64{0}, NativeSource: nativesource.ID(store)})
	if err != nil {
		return err
	}
	var collections, products []int64
	if collection != 0 {
		collections = append(collections, collection)
	}
	for _, row := range rows {
		collections = append(collections, row.CollectionID)
		if collection != 0 {
			products = append(products, row.ProductID)
		}
	}
	if err := platformevents.Publish(ctx, tx, "collection.changed", 0, collections...); err != nil {
		return err
	}
	return platformevents.Publish(ctx, tx, "product.changed", 0, products...)
}

// RecomputeProductMemberships updates the membership of the written products in
// every collection and announces the collections whose rows changed. The
// writer announces the products itself.
func RecomputeProductMemberships(ctx context.Context, tx pgx.Tx, store uuid.UUID, products ...int64) error {
	products = slices.DeleteFunc(slices.Clone(products), func(id int64) bool { return id < 1 })
	if len(products) == 0 {
		return nil
	}
	rows, err := sqlc.New(tx).RecomputeCollectionMembers(ctx, sqlc.RecomputeCollectionMembersParams{Collections: []int64{0}, Products: products, NativeSource: nativesource.ID(store)})
	if err != nil {
		return err
	}
	collections := make([]int64, 0, len(rows))
	for _, row := range rows {
		collections = append(collections, row.CollectionID)
	}
	return platformevents.Publish(ctx, tx, "collection.changed", 0, collections...)
}

// termScope is what a tag or brand change can move: rules match these terms by
// name, so only collections with a rule on the term's old or new name can
// change, and only for the products carrying the term.
type termScope struct{ collections, products []int64 }

// termRuleScope reads the scope of a tag or brand; names are its names before and after the change.
func termRuleScope(ctx context.Context, q *sqlc.Queries, kind string, id int64, names ...string) (termScope, error) {
	lowered := make([]string, 0, len(names))
	for _, name := range names {
		lowered = append(lowered, strings.ToLower(strings.TrimSpace(name)))
	}
	if len(lowered) == 2 && lowered[0] == lowered[1] {
		return termScope{}, nil // not renamed: rules compare names without case
	}
	row, err := q.TermRuleScope(ctx, sqlc.TermRuleScopeParams{Field: strings.TrimSuffix(kind, "s"), Names: lowered, TermID: id})
	return termScope{collections: row.Collections, products: row.Products}, err
}

func (s termScope) recompute(ctx context.Context, tx pgx.Tx, store uuid.UUID) error {
	if len(s.collections) == 0 || len(s.products) == 0 {
		return nil
	}
	rows, err := sqlc.New(tx).RecomputeCollectionMembers(ctx, sqlc.RecomputeCollectionMembersParams{Collections: s.collections, Products: s.products, NativeSource: nativesource.ID(store)})
	if err != nil {
		return err
	}
	changed := make([]int64, 0, len(rows))
	for _, row := range rows {
		changed = append(changed, row.CollectionID)
	}
	return platformevents.Publish(ctx, tx, "collection.changed", 0, changed...)
}
