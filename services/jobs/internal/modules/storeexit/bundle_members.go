package storeexit

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
)

type bundleCodec struct {
	name, relation string
	write          func(context.Context, *sqlc.Queries, uuid.UUID, time.Time, io.Writer) (int64, error)
	restore        func(context.Context, *exitrestore.Queries, uuid.UUID, time.Time, io.Reader, int64) error
}

var bundleCodecs = []bundleCodec{
	{"conversion-receipts.json", "commerce.conversion_receipts", writeConversions, restoreConversions},
	{"migrator-receipts.json", "commerce.migrator_receipts", writeMigratorReceipts, restoreMigratorReceipts},
	{"feed-identifiers.json", "commerce.product_feed_id_claims", writeFeedClaims, restoreFeedClaims},
	{"customer-accounts.json", "customer_account_bindings", writeAccounts, restoreAccounts},
	{"checkout-recovery.json", "commerce.recovery_generations", writeRecovery, restoreRecovery},
	{"analytics.json", "consent_daily,session_drops,commerce.analytics_session_buckets", writeAnalytics, restoreAnalytics},
	{"storefront-redirects.json", "commerce.storefront_redirect_versions,commerce.storefront_redirects", WriteRedirects, RestoreRedirects},
	{"translations.zip", "commerce.translation_fields", WriteTranslations, RestoreTranslations},
	{"custom-data.json", "commerce.metaobject_definitions,commerce.custom_field_definitions,commerce.custom_reference_targets,commerce.metaobject_entries,commerce.company_records,commerce.native_field_definitions,commerce.native_metafield_documents,commerce.custom_data_commands", writeCustomData, restoreCustomData},
	{"feed-rules.json", "feed_id_rules", writeFeedRules, restoreFeedRules},
	{"tracking-settings.json", "google_tag_containers,meta_conversion_settings,site_verification_tags", writeTrackingSettings, restoreTrackingSettings},
	{"media-storage.json", "media_storage_settings", writeMediaStorage, restoreMediaStorage},
	{"inventory.json", "commerce.stock_locations,commerce.stock_identities,commerce.stock_owners,commerce.stock_balances,commerce.stock_commands", writeInventory, restoreInventory},
	{"discounts.json", "commerce.discounts", writeDiscountDefinitions, restoreDiscountDefinitions},
	{"discount-codes.json", "commerce.discount_codes", writeDiscountCodes, restoreDiscountCodes},
	{"catalogs.json", "commerce.catalog_settings,commerce.catalogs,commerce.catalog_products,commerce.catalog_markets,commerce.catalog_exclusions,commerce.catalog_price_tiers,commerce.sale_items,commerce.catalog_prices,commerce.catalog_price_receipts,commerce.collection_publications", writeCatalogs, restoreCatalogs},
	{"price-history.json", "commerce.price_intervals", writePriceHistory, restorePriceHistory},
	{"payments.json", "store_payment_connections,commerce.payment_capture_history,commerce.payment_refund_history,commerce.payment_captures,commerce.payment_refunds,commerce.checkout_attempts,commerce.checkout_commands,commerce.checkout_cart_commits,exit_payment_facts", writePayments, restorePayments},
	{"native-commerce.json", "commerce.store_settings,commerce.tax_rates,commerce.products,commerce.product_media,commerce.product_options,commerce.product_option_values,commerce.product_variants,commerce.variant_option_values,commerce.product_brands,commerce.product_brand_links,commerce.product_tags,commerce.product_tag_links,commerce.collections,commerce.collection_products,commerce.content_entries,commerce.menus,commerce.media_files,commerce.customers,commerce.customer_addresses,commerce.stock_movements,commerce.stock_documents,commerce.stock_document_lines,commerce.orders,commerce.stock_holds,commerce.order_lines,commerce.order_shipping_lines,commerce.order_discounts,commerce.order_fulfillment_plans,commerce.stock_restock_pending,commerce.order_fulfillments,commerce.order_fulfillment_lines,commerce.order_returns,commerce.order_refunds,commerce.order_refund_allocations,commerce.order_notes,commerce.withdrawal_receipts,commerce.order_return_lines,commerce.order_attachments,commerce.digital_files,commerce.digital_product_offers,commerce.digital_item_offers,commerce.digital_product_files,commerce.digital_item_files,commerce.download_grants,commerce.download_events,commerce.purchase_plans,commerce.purchase_plan_versions,commerce.purchase_contracts,commerce.recurring_authorizations,commerce.purchase_cycles,commerce.purchase_events,commerce.support_conversations,commerce.support_files,commerce.support_messages,commerce.support_origins,commerce.support_records,commerce.support_daily,commerce.support_capacity,commerce.support_duty", writeNativeCommerce, restoreNativeCommerce},
	{"marketing-subscriptions.json", "marketing_subscriptions", writeMarketingSubscriptions, restoreMarketingSubscriptions},
	{"klaviyo-settings.json", "klaviyo_settings", writeKlaviyo, restoreKlaviyo},
	{"forms.json", "commerce.forms,commerce.form_versions", writeForms, restoreForms},
	{"form-submissions.json", "commerce.form_submissions", writeFormSubmissions, restoreFormSubmissions},

	{"shipping-labels.json", "commerce.shipping_labels", writeShippingLabels, restoreShippingLabels},
	{"shipping-connections.json", "shipping_provider_connections", writeShippingConnections, restoreShippingConnections},
	{"discount-usage.json", "commerce.discount_usage", writeDiscountUsage, restoreDiscountUsage},
	{"discount-redemptions.json", "commerce.discount_redemptions", writeDiscountRedemptions, restoreDiscountRedemptions},
	{"order-discount-allocations.json", "commerce.order_discount_allocations", writeOrderDiscountAllocations, restoreOrderDiscountAllocations},
	{"payment-reconciliation-findings.json", "commerce.payment_reconciliation_findings", writeReconciliation, restoreReconciliation},
}

type conversion struct {
	SourceID     uuid.UUID `json:"source_id"`
	CategoryID   int64     `json:"category_id"`
	CollectionID int64     `json:"collection_id"`
	OriginalPath string    `json:"original_path"`
}

type feedClaim struct {
	SourceID  uuid.UUID `json:"source_id"`
	RuleKey   string    `json:"rule_key"`
	ClaimKind string    `json:"claim_kind"`
	OwnerID   int64     `json:"owner_id"`
	Preferred string    `json:"preferred"`
	OfferID   string    `json:"offer_id"`
}

type feedRule struct {
	Destination      string          `json:"destination"`
	Base             string          `json:"base"`
	Prefix           string          `json:"prefix"`
	Suffix           string          `json:"suffix"`
	MetaKey          string          `json:"meta_key"`
	Inherit          bool            `json:"inherit"`
	FallbackPrefix   string          `json:"fallback_prefix"`
	Plugin           string          `json:"plugin"`
	Evidence         string          `json:"evidence"`
	Choice           string          `json:"choice"`
	MerchantSelected bool            `json:"merchant_selected"`
	Revision         int64           `json:"revision"`
	AppliedAt        time.Time       `json:"applied_at"`
	ImportedRule     json.RawMessage `json:"imported_rule"`
	ImportedPlugin   string          `json:"imported_plugin"`
}

type trackingSetting struct {
	Kind         string    `json:"kind"`
	Name         string    `json:"name"`
	Value        string    `json:"value"`
	ID           uuid.UUID `json:"id"`
	FunnelEvents []string  `json:"funnel_events"`
}

type account struct {
	SourceID   uuid.UUID `json:"source_id"`
	CustomerID int64     `json:"customer_id"`
	Wishlist   []int64   `json:"wishlist"`
}

type historicalRecovery struct {
	SourceID  uuid.UUID       `json:"source_id"`
	ID        uuid.UUID       `json:"id"`
	Email     string          `json:"email"`
	Lines     json.RawMessage `json:"lines"`
	State     string          `json:"state"`
	Version   int64           `json:"version"`
	CreatedAt time.Time       `json:"created_at"`
	MutatedAt time.Time       `json:"mutated_at"`
	ExpiresAt time.Time       `json:"expires_at"`
}

func writeFeedRules(ctx context.Context, q *sqlc.Queries, id uuid.UUID, _ time.Time, w io.Writer) (int64, error) {
	rows, err := q.ExitFeedRules(ctx)
	if err != nil {
		return 0, err
	}
	rules := make([]feedRule, len(rows))
	for i, r := range rows {
		rules[i] = feedRule{r.Destination, r.Base, r.Prefix, r.Suffix, r.MetaKey, r.Inherit, r.FallbackPrefix, r.Plugin,
			r.Evidence, r.Choice, r.MerchantSelected, r.Revision, r.AppliedAt.UTC(), r.ImportedRule, r.ImportedPlugin}
	}
	return writeRows(w, func() ([]feedRule, error) {
		page := rules
		rules = nil
		return page, nil
	})
}

func restoreFeedRules(ctx context.Context, q *exitrestore.Queries, id uuid.UUID, _ time.Time, r io.Reader, n int64) error {
	if n > 3 { // The default and the two supported explicit destinations.
		return ErrInvalidBundle
	}
	return restoreRows(r, n, func(row feedRule) bool { return true }, func(batch []byte, _ int) error {
		return q.RestoreExitFeedRules(ctx, batch)
	})
}

func writeTrackingSettings(ctx context.Context, q *sqlc.Queries, id uuid.UUID, _ time.Time, w io.Writer) (int64, error) {
	rows, err := q.ExitTrackingSettings(ctx)
	if err != nil {
		return 0, err
	}
	settings := make([]trackingSetting, len(rows))
	for i, r := range rows {
		settings[i] = trackingSetting{r.SettingsKind, r.SettingsName, r.SettingsValue, r.SettingsID, r.SettingsFunnelEvents}
	}
	return writeRows(w, func() ([]trackingSetting, error) {
		page := settings
		settings = nil
		return page, nil
	})
}

func restoreTrackingSettings(ctx context.Context, q *exitrestore.Queries, id uuid.UUID, _ time.Time, r io.Reader, n int64) error {
	return restoreRows(r, n, func(row trackingSetting) bool {
		return (row.Kind == "container" || row.Kind == "meta" || row.Kind == "verification")
	}, func(batch []byte, _ int) error {
		return q.RestoreExitTrackingSettings(ctx, batch)
	})
}

func writeAccounts(ctx context.Context, q *sqlc.Queries, id uuid.UUID, _ time.Time, w io.Writer) (int64, error) {
	p := sqlc.ExportCustomerAccountsPageParams{FirstPage: true, PageSize: 256}
	return writeRows(w, func() ([]account, error) {
		rows, err := q.ExportCustomerAccountsPage(ctx, p)
		if err != nil {
			return nil, err
		}
		page := make([]account, len(rows))
		for i, row := range rows {
			page[i] = account{row.SourceID, row.CustomerID, row.Wishlist}
			p.FirstPage, p.AfterSource, p.AfterCustomer = false, row.SourceID, row.CustomerID
		}
		return page, nil
	})
}

func writeRecovery(ctx context.Context, q *sqlc.Queries, id uuid.UUID, _ time.Time, w io.Writer) (int64, error) {
	p := sqlc.ExportCheckoutRecoveryPageParams{FirstPage: true, PageSize: 32}
	return writeRows(w, func() ([]historicalRecovery, error) {
		rows, err := q.ExportCheckoutRecoveryPage(ctx, p)
		if err != nil {
			return nil, err
		}
		page := make([]historicalRecovery, len(rows))
		for i, r := range rows {
			page[i] = historicalRecovery{r.SourceID, r.ID, r.Email, r.Lines, r.State, r.Version, r.CreatedAt.UTC(), r.MutatedAt.UTC(), r.ExpiresAt.UTC()}
			p.FirstPage, p.AfterSource, p.AfterID = false, r.SourceID, r.ID
		}
		return page, nil
	})
}

func writeConversions(ctx context.Context, q *sqlc.Queries, id uuid.UUID, _ time.Time, w io.Writer) (int64, error) {
	p := sqlc.ExitConversionsParams{}
	return writeRows(w, func() ([]conversion, error) {
		rows, err := q.ExitConversions(ctx, p)
		if err != nil {
			return nil, err
		}
		page := make([]conversion, len(rows))
		for i, r := range rows {
			page[i] = conversion{r.SourceID, r.CategoryID, r.CollectionID, r.OriginalPath}
			p.AfterSource, p.AfterCategory = r.SourceID, r.CategoryID
		}
		return page, nil
	})
}

func writeFeedClaims(ctx context.Context, q *sqlc.Queries, id uuid.UUID, _ time.Time, w io.Writer) (int64, error) {
	p := sqlc.ExitFeedClaimsParams{}
	return writeRows(w, func() ([]feedClaim, error) {
		rows, err := q.ExitFeedClaims(ctx, p)
		if err != nil {
			return nil, err
		}
		page := make([]feedClaim, len(rows))
		for i, r := range rows {
			page[i] = feedClaim{r.SourceID, r.RuleKey, r.ClaimKind, r.OwnerID, r.Preferred, r.OfferID}
			p.AfterSource, p.AfterRule, p.AfterKind, p.AfterOwner = r.SourceID, r.RuleKey, r.ClaimKind, r.OwnerID
		}
		return page, nil
	})
}

// Line-framed JSON arrays are valid JSON, with independently bounded records.
// No member needs to be buffered in memory to decode, validate or count it.
func writeRows[T any](w io.Writer, next func() ([]T, error)) (int64, error) {
	if _, err := io.WriteString(w, "[\n"); err != nil {
		return 0, err
	}
	enc := json.NewEncoder(w)
	var n int64
	for {
		page, err := next()
		if err != nil {
			return 0, err
		}
		if len(page) == 0 {
			break
		}
		for _, r := range page {
			if n > 0 {
				if _, err := io.WriteString(w, ","); err != nil {
					return 0, err
				}
			}
			if err := enc.Encode(r); err != nil {
				return 0, err
			}
			n++
		}
	}
	_, err := io.WriteString(w, "]\n")
	return n, err
}

func restoreConversions(ctx context.Context, q *exitrestore.Queries, id uuid.UUID, _ time.Time, r io.Reader, n int64) error {
	return restoreRows(r, n, func(row conversion) bool { return true }, func(batch []byte, _ int) error {
		return q.RestoreExitConversions(ctx, batch)
	})
}

func restoreFeedClaims(ctx context.Context, q *exitrestore.Queries, id uuid.UUID, _ time.Time, r io.Reader, n int64) error {
	return restoreRows(r, n, func(row feedClaim) bool { return true }, func(batch []byte, _ int) error {
		return q.RestoreExitFeedClaims(ctx, batch)
	})
}

func restoreAccounts(ctx context.Context, q *exitrestore.Queries, id uuid.UUID, _ time.Time, r io.Reader, n int64) error {
	return restoreRows(r, n, func(row account) bool { return true }, func(batch []byte, count int) error {
		wrote, err := q.RestoreCustomerAccountsBatch(ctx, batch)
		if err == nil && wrote != int64(count) {
			return ErrInvalidBundle
		}
		return err
	})
}

func restoreRecovery(ctx context.Context, q *exitrestore.Queries, id uuid.UUID, _ time.Time, r io.Reader, n int64) error {
	return restoreRows(r, n, func(row historicalRecovery) bool { return true }, func(batch []byte, count int) error {
		wrote, err := q.RestoreCheckoutRecoveryBatch(ctx, batch)
		if err == nil && wrote != int64(count) {
			return ErrInvalidBundle
		}
		return err
	})
}

func restoreRows[T any](r io.Reader, want int64, valid func(T) bool, insert func([]byte, int) error) error {
	return restoreGroupedRows(r, want, valid, nil, insert)
}

func restoreGroupedRows[T any](r io.Reader, want int64, valid func(T) bool, group func(T) string, insert func([]byte, int) error) error {
	if _, check := r.(checkOnly); check {
		insert = func([]byte, int) error { return nil }
	}
	s := bufio.NewScanner(r)
	// Recovery line arrays can exceed a volume. Read one verified PG row,
	// not the entire member; flush large rows without retaining a full batch.
	s.Buffer(make([]byte, 4096), 1<<30)
	if !s.Scan() || s.Text() != "[" {
		return rowError(1, "the member does not open a row list")
	}
	batch := make([]T, 0, 256)
	batchBytes := 0
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		raw, err := json.Marshal(batch)
		if err != nil {
			return err
		}
		n := len(batch)
		clear(batch)
		batch = batch[:0]
		batchBytes = 0
		return insert(raw, n)
	}
	var count int64
	// The opening bracket is line 1, so row n is line n+1.
	for s.Scan() {
		line := s.Bytes()
		number := count + 2
		if bytes.Equal(line, []byte("]")) {
			if count != want {
				return rowError(number, "the row list ends at another count than the manifest states")
			}
			if s.Scan() || s.Err() != nil {
				return rowError(number+1, "the member continues after its row list")
			}
			return flush()
		}
		if count >= want {
			return rowError(number, "the member holds more rows than the manifest states")
		}
		if count > 0 {
			var ok bool
			line, ok = bytes.CutPrefix(line, []byte(","))
			if !ok {
				return rowError(number, "the row is not separated from the previous one")
			}
		}
		var row T
		if err := json.Unmarshal(line, &row); err != nil {
			return rowError(number, "the row is not a record of this member")
		}
		if !valid(row) {
			return rowError(number, "the row breaks a rule of this member")
		}
		wire, _ := json.Marshal(row)
		if !bytes.Equal(wire, line) {
			return rowError(number, "the row is not written in canonical form")
		}
		if group != nil && len(batch) > 0 && group(batch[0]) != group(row) {
			if err := flush(); err != nil {
				return err
			}
		}
		count++
		batch = append(batch, row)
		batchBytes += len(line)
		if len(batch) == cap(batch) || batchBytes >= 1<<20 {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	if err := s.Err(); err != nil {
		return err
	}
	return rowError(count+2, "the member ends before its row list is closed")
}

func writeMediaStorage(ctx context.Context, q *sqlc.Queries, _ uuid.UUID, _ time.Time, w io.Writer) (int64, error) {
	records, err := q.ExitMediaStorage(ctx)
	if err != nil {
		return 0, err
	}
	return writeRows(w, func() ([]json.RawMessage, error) {
		var rows []json.RawMessage
		for _, record := range records {
			rows = append(rows, json.RawMessage(record))
		}
		records = nil
		return rows, nil
	})
}
func restoreMediaStorage(ctx context.Context, q *exitrestore.Queries, _ uuid.UUID, _ time.Time, r io.Reader, n int64) error {
	if n > 1 {
		return ErrInvalidBundle
	}
	return restoreRows(r, n, func(row json.RawMessage) bool { return len(row) > 0 && row[0] == '{' }, func(batch []byte, _ int) error { return q.RestoreMediaStorage(ctx, batch) })
}

func writeFormSubmissions(ctx context.Context, q *sqlc.Queries, _ uuid.UUID, _ time.Time, w io.Writer) (int64, error) {
	return writeFormRows(w, func(cursor int64) ([][]byte, error) { return q.ExitFormSubmissionsPage(ctx, cursor) })
}
func restoreFormSubmissions(ctx context.Context, q *exitrestore.Queries, _ uuid.UUID, _ time.Time, r io.Reader, n int64) error {
	if err := restoreFormRows(r, n, func(batch []byte) error { return q.RestoreFormSubmissions(ctx, batch) }); err != nil || checking(r) {
		return err
	}
	return q.ResetFormSubmissionsSequence(ctx)
}

func writeForms(ctx context.Context, q *sqlc.Queries, _ uuid.UUID, _ time.Time, w io.Writer) (int64, error) {
	return writeFormRows(w, func(cursor int64) ([][]byte, error) { return q.ExitFormsPage(ctx, cursor) })
}
func restoreForms(ctx context.Context, q *exitrestore.Queries, _ uuid.UUID, _ time.Time, r io.Reader, n int64) error {
	if err := restoreFormRows(r, n, func(batch []byte) error { return q.RestoreForms(ctx, batch) }); err != nil || checking(r) {
		return err
	}
	return q.ResetFormsSequence(ctx)
}

func writeShippingLabels(ctx context.Context, q *sqlc.Queries, _ uuid.UUID, _ time.Time, w io.Writer) (int64, error) {
	var after int64
	return writeRows(w, func() ([]json.RawMessage, error) {
		rows, err := q.ExportShippingLabels(ctx, after)
		if err != nil {
			return nil, err
		}
		out := make([]json.RawMessage, 0, len(rows))
		for _, row := range rows {
			out = append(out, row.Data)
			after = row.ID
		}
		return out, nil
	})
}
func restoreShippingLabels(ctx context.Context, q *exitrestore.Queries, _ uuid.UUID, _ time.Time, r io.Reader, n int64) error {
	err := restoreRows(r, n, func(row json.RawMessage) bool { return json.Valid(row) }, func(batch []byte, _ int) error { return q.RestoreShippingLabels(ctx, batch) })
	if err != nil || checking(r) {
		return err
	}
	return q.ReseedShippingLabels(ctx)
}

func writeKlaviyo(ctx context.Context, q *sqlc.Queries, _ uuid.UUID, _ time.Time, w io.Writer) (int64, error) {
	rows, err := q.ExitKlaviyoSettings(ctx)
	if err != nil {
		return 0, err
	}
	return writeRows(w, func() ([]klaviyoArchiveRow, error) {
		if len(rows) == 0 {
			return nil, nil
		}
		r := rows[0]
		rows = nil
		return []klaviyoArchiveRow{{r.SealedApiKey, r.List, r.AccountName, r.Enabled, r.VerifiedAt.UTC()}}, nil
	})
}

func restoreKlaviyo(ctx context.Context, q *exitrestore.Queries, _ uuid.UUID, _ time.Time, r io.Reader, n int64) error {
	if n > 1 {
		return ErrInvalidBundle
	}
	return restoreRows(r, n, func(row klaviyoArchiveRow) bool { return len(row.Key) > 0 && !row.Verified.IsZero() }, func(batch []byte, _ int) error {
		var rows []klaviyoArchiveRow
		if err := json.Unmarshal(batch, &rows); err != nil {
			return err
		}
		params, err := rows[0].reseal(ctx)
		if err != nil {
			return err
		}
		return q.RestoreKlaviyoSettings(ctx, params)
	})
}

type marketingSubscriber struct {
	ID        int64     `json:"id"`
	Email     string    `json:"email"`
	Confirmed time.Time `json:"confirmed"`
	Digest    string    `json:"digest"`
}

func writeMarketingSubscriptions(ctx context.Context, q *sqlc.Queries, _ uuid.UUID, _ time.Time, w io.Writer) (int64, error) {
	var after int64
	return writeRows(w, func() ([]marketingSubscriber, error) {
		rows, err := q.ExportMarketingSubscriptions(ctx, after)
		if err != nil {
			return nil, err
		}
		out := make([]marketingSubscriber, 0, len(rows))
		for _, m := range rows {
			out = append(out, marketingSubscriber{m.ID, m.Email, m.Confirmed.Time.UTC(), hex.EncodeToString(m.UnsubscribeDigest)})
			after = m.ID
		}
		return out, nil
	})
}
func restoreMarketingSubscriptions(ctx context.Context, q *exitrestore.Queries, _ uuid.UUID, _ time.Time, r io.Reader, n int64) error {
	err := restoreRows(r, n, func(m marketingSubscriber) bool {
		digest, err := hex.DecodeString(m.Digest)
		return m.ID > 0 && len(m.Email) <= 254 && m.Email != "" && !m.Confirmed.IsZero() && err == nil && len(digest) == 32
	}, func(batch []byte, count int) error {
		wrote, err := q.RestoreMarketingSubscriptions(ctx, batch)
		if err == nil && wrote != int64(count) {
			return ErrInvalidBundle
		}
		return err
	})
	if err != nil || n == 0 || checking(r) {
		return err
	}
	return q.AdvanceMarketingSubscriptionSequence(ctx)
}

// The pairing session is ephemeral. Restore only durable identities and their last content digest.
type migratorReceipt struct {
	SourceKind string    `json:"source_kind"`
	SourceID   string    `json:"source_id"`
	TargetType string    `json:"target_type"`
	TargetID   int64     `json:"target_id"`
	Digest     string    `json:"digest"`
	UpdatedAt  time.Time `json:"updated_at"`
}

func writeMigratorReceipts(ctx context.Context, q *sqlc.Queries, _ uuid.UUID, _ time.Time, w io.Writer) (int64, error) {
	var cursor sqlc.ExitMigratorReceiptsParams
	return writeRows(w, func() ([]migratorReceipt, error) {
		rows, err := q.ExitMigratorReceipts(ctx, cursor)
		if err != nil {
			return nil, err
		}
		page := make([]migratorReceipt, len(rows))
		for i, r := range rows {
			page[i] = migratorReceipt{r.SourceKind, r.SourceID, r.TargetType, r.TargetID, r.Digest, r.UpdatedAt}
			cursor.AfterKind, cursor.AfterSource, cursor.AfterType = r.SourceKind, r.SourceID, r.TargetType
		}
		return page, nil
	})
}

func restoreMigratorReceipts(ctx context.Context, q *exitrestore.Queries, _ uuid.UUID, _ time.Time, r io.Reader, n int64) error {
	return restoreRows(r, n, func(row migratorReceipt) bool {
		return row.TargetID > 0 && len(row.Digest) == 64 && !row.UpdatedAt.IsZero()
	}, func(batch []byte, _ int) error { return q.RestoreMigratorReceipts(ctx, batch) })
}

func writeDiscountUsage(ctx context.Context, q *sqlc.Queries, _ uuid.UUID, _ time.Time, w io.Writer) (int64, error) {
	return writeDiscountSection(ctx, q, "discount_usage", w)
}
func restoreDiscountUsage(ctx context.Context, q *exitrestore.Queries, _ uuid.UUID, _ time.Time, r io.Reader, n int64) error {
	return restoreDiscountSection(ctx, q, "discount_usage", r, n)
}

func writeDiscountRedemptions(ctx context.Context, q *sqlc.Queries, _ uuid.UUID, _ time.Time, w io.Writer) (int64, error) {
	return writeDiscountSection(ctx, q, "discount_redemptions", w)
}
func restoreDiscountRedemptions(ctx context.Context, q *exitrestore.Queries, _ uuid.UUID, _ time.Time, r io.Reader, n int64) error {
	if err := restoreDiscountSection(ctx, q, "discount_redemptions", r, n); err != nil {
		return err
	}
	if _, check := r.(checkOnly); check {
		return nil
	}
	ok, err := q.DiscountUsageReconciles(ctx)
	if err != nil {
		return err
	}
	if !ok.Valid || !ok.Bool {
		return ErrInvalidBundle
	}
	return nil
}

func writeOrderDiscountAllocations(ctx context.Context, q *sqlc.Queries, _ uuid.UUID, _ time.Time, w io.Writer) (int64, error) {
	return writeDiscountSection(ctx, q, "order_discount_allocations", w)
}
func restoreOrderDiscountAllocations(ctx context.Context, q *exitrestore.Queries, _ uuid.UUID, _ time.Time, r io.Reader, n int64) error {
	return restoreDiscountSection(ctx, q, "order_discount_allocations", r, n)
}

func writeReconciliation(ctx context.Context, q *sqlc.Queries, _ uuid.UUID, _ time.Time, w io.Writer) (int64, error) {
	return writeCommerceSections(w, []string{"findings"}, func(section string, after json.RawMessage) ([]commerceRow, error) {
		rows, err := q.ExitReconciliationPage(ctx, after)
		page := make([]commerceRow, len(rows))
		for i, r := range rows {
			page[i] = commerceRow{section, r.RowKey, r.Fact}
		}
		return page, err
	})
}
func restoreReconciliation(ctx context.Context, q *exitrestore.Queries, _ uuid.UUID, _ time.Time, r io.Reader, n int64) error {
	return restoreCommerceRows(r, n, func(entries []byte) (int64, error) { return q.RestoreExitReconciliation(ctx, entries) })
}
