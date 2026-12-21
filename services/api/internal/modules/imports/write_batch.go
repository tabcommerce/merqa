package imports

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/jackc/pgx/v5/pgconn"
	"log/slog"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/content"
	"tabcommerce.io/api/internal/modules/customers"
	"tabcommerce.io/api/internal/modules/imports/stages"
	"tabcommerce.io/api/internal/modules/orders"
	"tabcommerce.io/api/internal/modules/products"
	"tabcommerce.io/api/internal/modules/storefronturls"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/platformevents"
)

func (s *Service) StartWrite(ctx context.Context, actor audit.Actor, id uuid.UUID, revision int64) (Session, error) {
	row, session, err := s.usable(ctx, actor.StoreID, id, revision)
	if err != nil {
		return Session{}, err
	}
	if session.State != SessionConnected {
		return Session{}, ErrSessionNotConnected
	}
	if session.Job != nil && (session.Job.State == JobRunning || session.Job.State == "queued") {
		return Session{}, ErrJobState
	}
	j := &Job{ID: uuid.New(), Kind: "write", State: "queued", StartedAt: s.now().UTC(), Report: &ReconciliationReport{Counts: map[string]int64{}, Amounts: map[string]string{}}}
	for _, r := range []string{"terms", "products", "variations", "customers", "orders", "reviews", "content"} {
		j.Resources = append(j.Resources, JobResource{Resource: r, State: ResourcePending, Breakdown: map[string]int64{}, Samples: []PreviewSample{}})
	}
	if session.SourceKind == SourceShopify {
		if session.Job == nil || session.Job.Kind != JobPreview || session.Job.State != JobCompleted {
			return Session{}, ErrJobState
		}
		reader, err := s.reader(ctx, &row, session.SourceURL)
		if err != nil {
			return Session{}, err
		}
		if err := s.verifyShop(ctx, reader); err != nil {
			return Session{}, err
		}
		j.Resources = shopResources()
	} else {
		reader, err := s.reader(ctx, &row, session.SourceURL)
		if err != nil {
			return Session{}, err
		}
		if err = s.verifyWooCurrency(ctx, reader); err != nil {
			return Session{}, err
		}
	}
	session.Job = j
	return s.startWriteTx(ctx, actor, row, session)
}

func (s *Service) advanceWrite(ctx context.Context, actor audit.Actor, row sqlc.MigratorRun, session Session) (Session, error) {
	j := session.Job
	if j.State != "queued" && j.State != JobRunning {
		return Session{}, ErrJobState
	}
	r := j.current()
	if r == nil {
		return Session{}, ErrJobState
	}
	reader, err := s.reader(ctx, &row, session.SourceURL)
	var page sourcePage
	if err == nil {
		page, err = s.readPage(ctx, reader, *r, sourcePageSize)
	}
	if err == nil && r.Resource == "products" {
		err = s.importImages(ctx, actor.StoreID, session.SourceURL, page, session.SourceKind == SourceShopify)
	}
	if ctx.Err() != nil {
		return Session{}, ctx.Err()
	}
	j.State = JobRunning
	if err != nil {
		var se *SourceError
		if !errors.As(err, &se) {
			return Session{}, err
		}
		j.Retries++
		if j.Retries >= 3 || (se.Class != SourceUnavailable && se.Class != SourceUnreachable && se.Class != SourceTimeout) {
			j.State = JobFailed
			j.ErrorClass = se.Class
		}
		return s.saveWriteRetry(ctx, actor, row, session)
	}
	var saved sqlc.MigratorRun
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.LockImportSessionPage(ctx, sqlc.LockImportSessionPageParams{RunID: row.ID, ExpectedRevision: row.Revision}); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrSessionConflict
			}
			return err
		}
		if err := q.SuppressImportPagePurge(ctx); err != nil {
			return err
		}
		if err := applyWritePage(ctx, tx, actor.StoreID, session, r.Resource, page); err != nil {
			return err
		}
		j.Retries = 0
		r.After = page.After
		r.MenuOrder = page.MenuOrder
		r.Cursor, r.Count, r.State = page.Cursor, r.Count+int64(len(page.Items)), ResourceRunning
		if page.Done {
			r.State = ResourceCompleted
		}
		if j.current() == nil {
			if err := q.EnableImportCompletionPurge(ctx); err != nil {
				return err
			}
			if err := recomputeImported(ctx, tx, actor.StoreID, row.ID); err != nil {
				return err
			}
			now := s.now().UTC()
			j.State, j.FinishedAt, j.Terms = JobCompleted, &now, nil
			if err := q.InvalidateVerificationPages(ctx); err != nil {
				return err
			}
		}
		var err error
		saved, err = saveSessionTx(ctx, tx, actor, row, session, "")
		if err == nil && j.State == JobRunning {
			return s.queuePage(ctx, tx, actor, session, saved.Revision)
		}
		return err
	})
	if err != nil {
		if errors.Is(err, ErrSessionConflict) || ctx.Err() != nil {
			return Session{}, err
		}
		if session.SourceKind == SourceShopify {
			slog.ErrorContext(ctx, "Shopify import page failed", "session", session.ID, "resource", r.Resource)
		} else {
			slog.ErrorContext(ctx, "Woo import page failed", "session", session.ID, "resource", r.Resource)
		}
		// Restore only the last committed status. A failed transaction contributes no counts or cursor.
		prior, e := exposeSession(row)
		if e != nil {
			return Session{}, e
		}
		prior.Job.State, prior.Job.ErrorClass = JobFailed, "target_write_failed"
		if failed, e := s.saveWriteRetry(ctx, actor, row, prior); e == nil {
			return failed, nil
		}
		// The recompute may be what failed; the failure is recorded either way.
		return s.saveSession(ctx, actor, row, prior, "")
	}
	return exposeSession(saved)
}

// recomputeImported places the products a run wrote in the automated
// collections, once for the run: the page writers leave membership alone.
func recomputeImported(ctx context.Context, tx pgx.Tx, store, run uuid.UUID) error {
	written, err := sqlc.New(tx).ImportedRunProducts(ctx, run)
	if err != nil {
		return err
	}
	return content.RecomputeProductMemberships(platformevents.WithImportContext(ctx), tx, store, written...)
}

func applyWritePage(ctx context.Context, tx pgx.Tx, store uuid.UUID, session Session, resource string, page sourcePage) error {
	j := session.Job
	// Use the canonical site address across new pairings for category conversion receipts.
	site := uuid.NewSHA1(uuid.NameSpaceURL, []byte(session.SourceURL))
	lookup := func(resource string, id int64) (int64, error) {
		row, err := sqlc.New(tx).FindImportedObject(ctx, sqlc.FindImportedObjectParams{SourceKind: session.receiptKind(), SourceKey: sourceObjectKey(session.SourceURL, resource, id), TargetType: resource})
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, nil
		}
		return row.TargetID, err
	}
	members := map[int64][]int64{}
	for _, raw := range page.Items {
		var item struct {
			PostStatus                                                    string  `json:"post_status"`
			ImageIDs                                                      []int64 `json:"image_ids"`
			Translated                                                    bool
			Skip                                                          string
			ID                                                            json.Number
			ParentID                                                      json.Number `json:"parent_id"`
			CustomerID                                                    json.Number `json:"customer_id"`
			ProductID                                                     json.Number `json:"product_id"`
			Path, Type, Title, Slug, Content, Excerpt, Taxonomy, Currency string
			Total                                                         json.Number
			Terms, SEO                                                    json.RawMessage
		}
		if err := json.Unmarshal(raw, &item); err != nil {
			return err
		}
		if item.Skip != "" {
			j.Report.skip(resource, item.ID.String(), item.Skip, "")
			continue
		}
		if item.Translated {
			continue
		}
		if resource == "redirection" {
			var rule struct{ From, To string }
			if err := json.Unmarshal(raw, &rule); err != nil {
				return err
			}
			_, err := writeObject(ctx, tx, session, resource, "redirect", raw, func(target int64) (int64, error) {
				return storefronturls.ImportRedirect(ctx, tx, store, target, session.SourceURL, rule.From, rule.To)
			})
			if session.SourceKind == SourceShopify && (errors.Is(err, storefronturls.ErrRedirectChain) || errors.Is(err, storefronturls.ErrRedirectOccupied) || errors.Is(err, storefronturls.ErrRedirectInvalid)) {
				j.Report.Counts["redirects_skipped"]++
				j.Report.URLs++
				continue
			}
			if err != nil {
				return err
			}
			j.Report.Counts["redirects"]++
			j.Report.URLs++
			j.Report.Covered++
			continue
		}
		if resource == "terms" {
			if item.Taxonomy == "product_brand" || item.Taxonomy == "product_tag" {
				var term stages.SourceTerm
				if err := json.Unmarshal(raw, &term); err != nil {
					return err
				}
				_, err := writeObject(ctx, tx, session, term.Taxonomy, term.Taxonomy, raw, func(target int64) (int64, error) {
					return writeSlugRecord(ctx, tx, func(child pgx.Tx) (int64, error) {
						return products.ImportTerm(ctx, child, target, term.Taxonomy, term.Name, term.Slug, term.Description)
					})
				})
				if errors.Is(err, errImportSlugTaken) {
					j.Report.skip(term.Taxonomy, item.ID.String(), "slug_exists", term.Slug)
					continue
				}
				if err != nil {
					return err
				}
				j.Report.Counts[term.Taxonomy]++
			} else if strings.HasPrefix(item.Taxonomy, "pa_") {
				if err := j.indexTerm(raw); err != nil {
					return err
				}
				if item.Path != "" {
					j.Report.URLs++
				}
			} else if item.Taxonomy == "product_cat" {
				j.Terms = append(j.Terms, raw)
			}
			continue
		}
		parentKey := ""
		reportID := item.ID.String()
		switch resource {
		case "reviews":
			parentKey = "products/" + item.ProductID.String()
		case "variations":
			parentKey = "products/" + item.ParentID.String()
		case "translations":
			var original struct {
				Kind, Locale string
				Original     json.Number
			}
			if err := json.Unmarshal(raw, &original); err != nil {
				return err
			}
			parentKey = map[string]string{"product": "products", "product_variant": "variations", "page": "content"}[original.Kind] + "/" + original.Original.String()
			if reportID == "" {
				reportID = parentKey + "/" + original.Locale
			}
		}
		if j.Report.Skipped[parentKey].Reason != "" {
			j.Report.skip(resource, reportID, "parent_skipped", parentKey)
			continue
		}
		if resource == "translations" {
			if err := writeTranslation(ctx, tx, site, session.SourceURL, raw, lookup); err != nil {
				return err
			}
			j.Report.Counts[resource]++
			continue
		}
		if resource == "reviews" && session.SourceKind != SourceShopify {
			id, err := item.ProductID.Int64()
			if err != nil {
				return err
			}
			target, err := lookup("products", id)
			if err != nil {
				return err
			}
			if target == 0 {
				j.Report.skip(resource, reportID, "parent_skipped", parentKey)
				continue
			}
		}
		if resource == "variations" {
			if err := writeVariations(ctx, tx, store, session, item.ParentID, item.ID, raw, lookup); err != nil {
				return err
			}
			continue
		}
		var attrs productAttributes
		if resource == "products" {
			var err error
			attrs, err = j.classify(raw)
			if err != nil {
				return err
			}
			// Include resolved names in the receipt digest when a source term changes.
			var fields map[string]json.RawMessage
			if err = json.Unmarshal(raw, &fields); err != nil {
				return err
			}
			fields["resolved_attributes"], err = json.Marshal(attrs)
			if err != nil {
				return err
			}
			if attrs.Reason != "" {
				fields["post_status"] = json.RawMessage(`"draft"`)
			}
			raw, err = json.Marshal(fields)
			if err != nil {
				return err
			}
		}
		receipt := resource
		if session.SourceKind == SourceShopify && resource == "content" {
			receipt = "content_" + item.Type
			if item.Type == "post" && j.Report.Skipped["content_blog/"+item.ParentID.String()].Reason != "" {
				j.Report.skip(receipt, reportID, "parent_skipped", "content_blog/"+item.ParentID.String())
				continue
			}
		}
		native, err := writeObject(ctx, tx, session, receipt, receipt, raw, func(target int64) (int64, error) {
			switch resource {
			case "products":
				product, err := writeSlugRecord(ctx, tx, func(child pgx.Tx) (int64, error) { return stages.WriteProduct(ctx, child, store, target, raw) })
				if err != nil {
					return 0, err
				}
				if plan := j.OptionPlans[item.ID.String()]; plan != nil && target == 0 {
					plan.DraftOnOverflow = true
				}
				return product, attrs.assign(ctx, tx, session, product, item.Terms, lookup, func(taxonomy string, id int64) bool {
					return j.Report.Skipped[taxonomy+"/"+strconv.FormatInt(id, 10)].Reason != ""
				})
			case "menus":
				var menu content.MenuInput
				if err := json.Unmarshal(raw, &menu); err != nil {
					return 0, err
				}
				return writeSlugRecord(ctx, tx, func(child pgx.Tx) (int64, error) { return content.ImportMenu(ctx, child, store, target, menu) })
			case "customers":
				// A customer who registered in the store is adopted; one an earlier record of this import
				// already became is another person in the source.
				return stages.WriteCustomer(ctx, tx, target, raw, unclaimedTarget(ctx, tx, resource))
			case "reviews":
				id, err := item.ProductID.Int64()
				if err != nil {
					return 0, err
				}
				parent, err := lookup("products", id)
				if err != nil {
					return 0, err
				}
				if parent == 0 {
					return 0, errors.New("missing product receipt")
				}
				return stages.WriteReview(ctx, tx, store, target, parent, raw)
			case "orders":
				var customer int64
				if item.CustomerID != "" && item.CustomerID != "0" {
					id, err := item.CustomerID.Int64()
					if err != nil {
						return 0, err
					}
					customer, err = lookup("customers", id)
					if err != nil {
						return 0, err
					}
				}
				if session.SourceKind == SourceShopify {
					return stages.WriteShopifyOrder(ctx, tx, target, customer, raw, lookup)
				}
				return stages.WriteOrder(ctx, tx, target, customer, raw, lookup)
			case "content":
				kind := "page"
				input := content.ContentInput{Title: item.Title, Slug: item.Slug, Content: item.Content, Excerpt: item.Excerpt, Status: "publish"}
				if session.SourceKind == SourceShopify || item.PostStatus == "draft" {
					input.Status = item.PostStatus
				}
				seoTitle, seoDescription, err := stages.SEOMetadata(item.SEO)
				input.SEOTitle, input.SEODescription = seoTitle, seoDescription
				if err != nil {
					return 0, err
				}
				if session.SourceKind == SourceShopify && item.Type == "blog" {
					kind = "blog"
				} else if session.SourceKind == SourceShopify && item.Type == "post" {
					parent, err := item.ParentID.Int64()
					if err != nil {
						return 0, err
					}
					blog, err := lookup("content_blog", parent)
					if err != nil {
						return 0, err
					}
					if blog == 0 {
						return 0, errors.New("missing blog receipt")
					}
					input.BlogID, kind = &blog, "article"
				} else if item.Type == "post" {
					blog, err := writeObject(ctx, tx, session, "blogs", "blog", json.RawMessage(`{"id":1}`), func(target int64) (int64, error) {
						return content.ImportEntry(ctx, tx, "blog", target, content.ContentInput{Title: "Blog", Slug: "blog", Status: "publish"})
					})
					if err != nil {
						return 0, err
					}
					input.BlogID = &blog
					kind = "article"
				} else if item.Type != "page" {
					return 0, errors.New("unknown source content type")
				}
				return content.ImportEntry(ctx, tx, kind, target, input)
			}
			return 0, errors.New("invalid write stage")
		})
		if errors.Is(err, errImportSlugTaken) {
			j.Report.skip(resource, item.ID.String(), "slug_exists", item.Slug)
			continue
		}
		if errors.Is(err, content.ErrImportSlugTaken) {
			j.Report.skip(receipt, item.ID.String(), "slug_exists", item.Slug)
			continue
		}
		if errors.Is(err, customers.ErrImportEmailTaken) {
			// The record names the customer; the report does not repeat their address.
			j.Report.skip(resource, item.ID.String(), "email_exists", "")
			continue
		}
		if err != nil {
			return err
		}
		j.Report.Counts[resource]++
		if resource == "products" {
			if len(item.ImageIDs) > 0 {
				j.Report.Counts["media"] += int64(len(item.ImageIDs))
			}
			attrs.counts(j.Report.Counts)
			if attrs.Reason != "" {
				j.Report.skip("options", item.ID.String(), attrs.Reason, attrs.names())
				j.Report.Counts[attrs.Reason]++
			}
			for _, spec := range attrs.Specifications {
				if spec.Unmapped > 0 {
					j.Report.Counts["specification_labels_unmapped"] += int64(spec.Unmapped)
				}
			}
		}
		if resource == "orders" {
			j.Report.Amounts[item.Currency] = orders.SumDecimal(j.Report.Amounts[item.Currency], item.Total.String())
		}
		if resource == "products" && len(item.Terms) > 0 && item.Terms[0] == '{' {
			var terms map[string][]int64
			if err = json.Unmarshal(item.Terms, &terms); err != nil {
				return err
			}
			for _, id := range terms["product_cat"] {
				members[id] = append(members[id], native)
			}
		}
		if (resource == "products" || resource == "content") && item.Path != "" && attrs.Reason == "" {
			kind := "product"
			if resource == "content" {
				kind = item.Type
				if kind == "blog" {
					kind = "page"
				}
			}
			j.Report.URLs++
			covered, err := storefronturls.ImportAlias(ctx, tx, store, item.Path, kind, native)
			if err != nil {
				return err
			}
			if covered {
				j.Report.Covered++
			}
			if plan := j.OptionPlans[item.ID.String()]; resource == "products" && plan != nil {
				plan.URLCounted, plan.URLCovered = true, covered
			}
		}
	}
	if resource == "terms" && page.Done || resource == "products" && len(members) > 0 {
		rows, err := stages.WriteCategories(ctx, tx, store, site, j.Terms, members)
		if err != nil {
			return err
		}
		if resource == "terms" {
			j.Report.Counts["collections"] = int64(len(rows))
			j.Report.URLs += int64(len(rows))
			j.Report.Covered += int64(len(rows))
		}
	}
	if resource == "variations" && page.Done {
		j.OptionPlans = nil
	}
	if resource == "products" && len(j.CreatedSpecifications) > 0 {
		// Publish the order in the page transaction, including on partial or stopped imports.
		raw, err := json.Marshal(j.CreatedSpecifications)
		if err != nil {
			return err
		}
		changed, err := sqlc.New(tx).PositionImportedSpecifications(ctx, raw)
		if err != nil {
			return err
		}
		for _, d := range changed {
			j.CreatedSpecifications[d.ID] = d.Revision
		}
	}
	if resource == "products" && page.Done {
		j.Terms = nil
		j.AttributeTerms = nil
		j.CreatedSpecifications = nil
	}
	return nil
}

var errImportSlugTaken = errors.New("import slug already exists")

// A slug collision aborts the row savepoint. Other writes on this page can still commit.
func writeSlugRecord(ctx context.Context, tx pgx.Tx, write func(pgx.Tx) (int64, error)) (int64, error) {
	var id int64
	err := pgx.BeginFunc(ctx, tx, func(child pgx.Tx) error {
		var err error
		id, err = write(child)
		return err
	})
	var duplicate *pgconn.PgError
	if errors.As(err, &duplicate) && duplicate.Code == "23505" {
		switch duplicate.ConstraintName {
		case "menus_store_id_handle_key", "products_store_id_slug_key", "product_brands_store_id_slug_key", "product_tags_store_id_slug_key":
			return 0, errImportSlugTaken
		}
	}
	return id, err
}

// unclaimedTarget reports whether a target the import met is free to adopt: no source record of an
// import already became it. WriteCustomer asks only when a customer holds the address it is about
// to write, so the receipt is read for that one collision.
func unclaimedTarget(ctx context.Context, tx pgx.Tx, resource string) func(held int64) (bool, error) {
	return func(held int64) (bool, error) {
		claimed, err := sqlc.New(tx).ImportedTargetClaimed(ctx, sqlc.ImportedTargetClaimedParams{TargetType: resource, TargetID: held})
		return !claimed, err
	}
}
