package customdata

import (
	"bytes"
	"context"
	"crypto/hmac"
	"encoding/json"
	"errors"
	"net/mail"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"tabcommerce.io/themeproto/refs"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"tabcommerce.io/api/internal/modules/integrations"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/nativesource"
)

type nativeID struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

var nativeOwners = []string{"product", "variant", "page", "article", "shop", "order", "collection", "file", "customer", "location", "transfer", "market", "blog", "draft_order", "company", "company_location"}

func nativeOwner(owner string) bool { return slices.Contains(nativeOwners, owner) }

// Only catalog and content records may be reference targets.
func referableKind(kind string) bool {
	switch kind {
	case "page", "article", "product", "variant":
		return true
	}
	return false
}

func catalogField(owner string) bool { return owner == "product" || owner == "variant" }
func catalogValue(owner, typ string, list bool) bool {
	return catalogField(owner) && nativeScalarType(typ, list)
}
func nativeSettings(owner, typ string, list, public, filterable bool, position *int) (pgtype.Int4, error) {
	var ordinal pgtype.Int4
	if public && privateFieldType(typ) {
		return ordinal, ErrUnsupported
	}
	if owner == "customer" && public && (typ != "single_line_text_field" || list) {
		return ordinal, ErrUnsupported
	}
	if filterable && (!public || !catalogValue(owner, typ, list) || !(typ == "single_line_text_field" || !list && (typ == "number_integer" || typ == "number_decimal" || typ == "boolean"))) {
		return ordinal, ErrUnsupported
	}
	if position != nil {
		if !catalogField(owner) || *position < 0 || *position > 65535 {
			return ordinal, ErrUnsupported
		}
		ordinal = pgtype.Int4{Int32: int32(*position), Valid: true}
	}
	return ordinal, nil
}

func (w Metaobjects) createNativeField(ctx context.Context, store uuid.UUID, f CDFieldsCreateRequest) error {
	ns := value(f.Namespace, "")

	if !nativeOwner(f.OwnerType) || f.CopyToOrder && f.OwnerType != "order" && f.OwnerType != "draft_order" {
		return ErrUnsupported
	}
	_, isReference := strings.CutSuffix(f.ValueType, "_reference")
	scalar := nativeScalarType(f.ValueType, value(f.IsList, false))
	if !scalar && (!isReference || !slices.Contains(nativeReferenceTypes, f.ValueType) && f.ValueType != "metaobject_reference" && f.ValueType != "mixed_reference") {
		return ErrUnsupported
	}
	if !identifier.MatchString(ns) || !identifier.MatchString(f.Key) || !validName(f.Name) || strings.HasPrefix(ns, "app_") || ns == "system" || f.Key == "system" || value(f.OwnerDefinitionID, "0") != "0" {
		return ErrInvalidEntry
	}
	if value(f.Description, "") != "" || !storefrontReadable(f.OwnerType) && value(f.Public, false) || value(f.Required, false) || value(f.CollectionCondition, false) || value(f.Translatable, false) || value(f.MarketLocalizable, false) || value(f.Sortable, false) || value(f.Searchable, false) {
		return ErrUnsupported
	}
	targets, choices, err := nativeConstraints(f)
	if err != nil {
		return err
	}
	ordinal, err := nativeSettings(f.OwnerType, f.ValueType, value(f.IsList, false), value(f.Public, false), value(f.Filterable, false), f.Position)
	if err != nil {
		return err
	}
	_, err = w.command(ctx, store, "field.create", f.IdempotencyKey, nil, func(_ pgx.Tx, q *sqlc.Queries) (Version, error) {
		if len(targets) > 0 {
			count, e := q.NativeTargetDefinitions(ctx, targets)
			if e != nil {
				return Version{}, e
			}
			if count != int64(len(targets)) {
				return Version{}, ErrInvalidEntry
			}
		}
		id, err := q.CreateNativeCustomField(ctx, sqlc.CreateNativeCustomFieldParams{CopyToOrder: f.CopyToOrder, Targets: targets, Choices: choices, OwnerType: f.OwnerType, Namespace: ns, Key: f.Key, Name: f.Name, ValueType: f.ValueType, IsList: value(f.IsList, false), PublicRead: value(f.Public, false), Filterable: value(f.Filterable, false), Ordinal: ordinal})
		if errors.Is(err, pgx.ErrNoRows) {
			return Version{}, ErrInvalidEntry
		}
		if err == nil && f.CopyToOrder {
			err = pairFields(ctx, q, id, true)
		}
		return Version{id, 1}, err
	})
	return err
}

// storefrontReadable: owners whose fields the merchant may open to the online store. Customer
// fields then show to that customer only; product and variant fields on catalog pages.
func storefrontReadable(owner string) bool {
	return owner == "customer" || owner == "product" || owner == "variant"
}

func (w Metaobjects) updateNativeFieldSettings(ctx context.Context, store uuid.UUID, id int64, f CDFieldsUpdateRequest, setPosition bool) error {
	revision := decimal(f.ExpectedRevision)
	if id <= 0 || revision < 0 {
		return ErrInvalidEntry
	}
	if (f.CopyToOrder == nil && f.Public == nil && !setPosition && f.Filterable == nil) || value(f.Description, "") != "" || value(f.Required, false) || value(f.CollectionCondition, false) || value(f.Translatable, false) || value(f.MarketLocalizable, false) || value(f.Sortable, false) || value(f.Searchable, false) || len(f.TargetDefinitionIDS) > 0 || !reflect.DeepEqual(f.Validations, CDFieldsUpdateRequestValidations{}) {
		return ErrUnsupported
	}
	_, err := w.command(ctx, store, "field.update", f.IdempotencyKey, nil, func(_ pgx.Tx, q *sqlc.Queries) (Version, error) {
		field, err := q.NativeCustomField(ctx, id)
		if err != nil {
			return Version{}, err
		}
		if f.CopyToOrder != nil {
			if setPosition || f.Public != nil || f.Filterable != nil || value(f.Name, field.Name) != field.Name || (field.OwnerType != "draft_order" && field.OwnerType != "order") {
				return Version{}, ErrUnsupported
			}
			next, e := q.SetOrderCopy(ctx, sqlc.SetOrderCopyParams{ID: id, Revision: revision, Enabled: *f.CopyToOrder})
			if errors.Is(e, pgx.ErrNoRows) {
				return Version{}, ErrEditConflict
			}
			if e != nil {
				return Version{}, e
			}
			return Version(next), pairFields(ctx, q, id, *f.CopyToOrder)
		}
		if !storefrontReadable(field.OwnerType) || (setPosition && !catalogField(field.OwnerType)) || value(f.Name, field.Name) != field.Name {
			return Version{}, ErrUnsupported
		}
		public := value(f.Public, field.PublicRead)
		filterable := value(f.Filterable, public && field.Filterable)
		ordinal, err := nativeSettings(field.OwnerType, field.ValueType, field.IsList, public, filterable, f.Position)
		if err != nil {
			return Version{}, err
		}
		next, err := q.UpdateNativeFieldSettings(ctx, sqlc.UpdateNativeFieldSettingsParams{ID: id, Revision: revision, PublicRead: public, Filterable: filterable, SetPosition: setPosition, Ordinal: ordinal})
		if errors.Is(err, pgx.ErrNoRows) {
			return Version{}, ErrEditConflict
		}
		return Version(next), err
	})
	return err
}

// knownNative checks numbered resources and the shop in one query.
// knownNative maps existing identities to the entry definition ID, or zero for non-entries.
func knownNative(ctx context.Context, q *sqlc.Queries, ids []nativeID) (map[nativeID]int64, error) {
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := q.KnownNativeCustomIdentities(ctx, raw)
	if err != nil {
		return nil, err
	}
	known := make(map[nativeID]int64, len(rows))
	for _, r := range rows {
		known[nativeID{r.Kind, number(r.ID)}] = r.DefinitionID
	}
	return known, nil
}

// nativeDocument reads the owner's document under the store's one source (nativesource.ID): the value
// Storefront reads customer fields under and privacy erasure deletes by. The owner must be a row of the
// store's own tables; a customer document also needs the key its edit token is signed with.
func (w Metaobjects) nativeDocument(ctx context.Context, q *sqlc.Queries, p sqlc.NativeCustomDocumentParams, raw bool) (CDMetafieldsGetResult, error) {
	doc := CDMetafieldsGetResult{OwnerType: p.OwnerType, OwnerID: p.OwnerID, Revision: "0", Values: map[string]map[string]json.RawMessage{}}
	switch {
	case p.OwnerType == "customer" || p.OwnerType == "market":
		if w.CursorRoot == "" {
			return doc, ErrCustomerAuthority
		}
	case !nativeOwner(p.OwnerType):
		return doc, ErrUnsupported
	}
	var emptyGeneration int64
	if p.OwnerType == "market" {
		// A newly created market may reuse a deleted market's key. Fence a first
		// write with the version that established the empty document.
		version, err := q.MetafieldMarketVersion(ctx, p.OwnerID)
		if err != nil {
			return doc, err
		}
		emptyGeneration = -version
	} else {
		if decimal(p.OwnerID) < 0 {
			return doc, ErrInvalidEntry
		}
		owner := nativeID{p.OwnerType, p.OwnerID}
		known, err := knownNative(ctx, q, []nativeID{owner})
		if err != nil {
			return doc, err
		}
		if _, ok := known[owner]; !ok {
			return doc, pgx.ErrNoRows
		}
	}
	schema, err := q.CustomSchemaRevision(ctx)
	if err != nil {
		return doc, err
	}
	doc.SchemaRevision = number(schema)
	r, err := q.NativeCustomDocument(ctx, p)
	if errors.Is(err, pgx.ErrNoRows) {
		if p.OwnerType == "customer" || p.OwnerType == "market" {
			doc.EditToken = w.ownerEditToken(p, emptyGeneration)
		}
		return doc, nil
	}
	if err != nil {
		return doc, err
	}
	id, created, updated := number(r.ID), timestamp(r.CreatedAt), timestamp(r.UpdatedAt)
	doc.ID, doc.Revision, doc.CreatedAt, doc.UpdatedAt = &id, number(r.Revision), &created, &updated
	if p.OwnerType == "customer" || p.OwnerType == "market" {
		doc.EditToken = w.ownerEditToken(p, r.ID)
	}
	if err = json.Unmarshal(r.ValuesJson, &doc.Values); err != nil {
		return doc, err
	}
	if raw {
		return doc, nil
	}
	fields, err := q.NativeCustomFields(ctx, p.OwnerType)
	if err != nil {
		return doc, err
	}
	for _, f := range fields {
		if f.Expired {
			delete(doc.Values, f.Namespace)
		}
	}
	_, doc.ReferenceIssues, err = nativeRules(ctx, q, p, doc)
	return doc, err
}

func nativeRefs(raw json.RawMessage, f sqlc.NativeCustomFieldsRow) ([]nativeID, error) {
	if len(raw) == 0 || f.ValueType != "json" && bytes.Equal(raw, []byte("null")) {
		return nil, ErrInvalidEntry
	}
	if nativeScalarType(f.ValueType, f.IsList) {
		if !validNativeScalar(f.ValueType, f.IsList, raw) || (f.ValueType == "choice_list" && !validChoice(raw, f.Choices)) {
			return nil, ErrInvalidEntry
		}
		return nil, nil
	}
	// Unmarshal reuses RawMessage storage. Keep the document bytes intact
	// for persistence and the subsequent reference audit.
	var values []json.RawMessage
	if f.IsList {
		if json.Unmarshal(raw, &values) != nil || len(values) > 100 {
			return nil, ErrInvalidEntry
		}
	} else {
		values = []json.RawMessage{raw}
	}
	seen := map[nativeID]bool{}
	refs := make([]nativeID, 0, len(values))
	for _, val := range values {
		var obj map[string]string
		if json.Unmarshal(val, &obj) != nil || len(obj) != 2 {
			return nil, ErrInvalidEntry
		}
		ref := nativeID{obj["kind"], obj["id"]}
		expected := strings.TrimSuffix(f.ValueType, "_reference")
		if expected == "mixed" {
			expected = "metaobject"
		}
		if ref.Kind != expected || decimal(ref.ID) <= 0 || seen[ref] {
			return nil, ErrInvalidEntry
		}
		seen[ref] = true
		refs = append(refs, ref)
	}
	return refs, nil
}

type InvalidMetafield struct {
	Path, Reason string
	Index        int
}

func (e *InvalidMetafield) Error() string { return e.Path + ": " + e.Reason }
func (e *InvalidMetafield) Unwrap() error { return ErrInvalidEntry }

func invalidValueReason(f sqlc.NativeCustomFieldsRow) string {
	prefix := ""
	if f.IsList {
		prefix = "Supply a list of up to 100 items. "
	}
	switch f.ValueType {
	case "single_line_text_field":
		return prefix + "Use a single line of up to 255 characters."
	case "number_integer":
		return prefix + "Use a signed 64-bit integer without an exponent."
	case "number_decimal":
		return prefix + "Use a decimal with up to 26 integer and 12 fractional digits."
	case "date":
		return prefix + "Use a valid date in YYYY-MM-DD format."
	case "boolean":
		return prefix + "Use true or false."
	}
	if nativeScalarType(f.ValueType, f.IsList) {
		return prefix + "Invalid " + strings.ReplaceAll(f.ValueType, "_", " ") + " value."
	}
	return prefix + "Use distinct references of type " + f.ValueType + " with positive IDs."
}

func nativeRules(ctx context.Context, q *sqlc.Queries, p sqlc.NativeCustomDocumentParams, doc CDMetafieldsGetResult) (map[string]sqlc.NativeCustomFieldsRow, []CDMetafieldsGetResultReferenceIssuesItem, error) {
	fields, err := q.NativeCustomFields(ctx, p.OwnerType)
	if err != nil {
		return nil, nil, err
	}
	rules := map[string]sqlc.NativeCustomFieldsRow{}
	for _, f := range fields {
		rules[f.Namespace+"."+f.Key] = f
	}
	paths := map[nativeID][]string{}
	for ns, values := range doc.Values {
		for key, raw := range values {
			path := ns + "." + key
			f, ok := rules[path]
			if !ok {
				return nil, nil, ErrInvalidEntry
			}
			refs, err := nativeRefs(raw, f)
			if err != nil {
				return nil, nil, &InvalidMetafield{Path: path, Reason: invalidValueReason(f), Index: -1}
			}
			for _, ref := range refs {
				paths[ref] = append(paths[ref], path)
			}
		}
	}
	if len(paths) == 0 {
		return rules, nil, nil
	}
	ids := make([]nativeID, 0, len(paths))
	for ref := range paths {
		ids = append(ids, ref)
	}
	known, err := knownNative(ctx, q, ids)
	if err != nil {
		return nil, nil, err
	}
	var missing []string
	for ref, pp := range paths {
		definition, exists := known[ref]
		for _, path := range pp {
			if !exists || (ref.Kind == "metaobject" && !slices.Contains(rules[path].Targets, definition)) {
				missing = append(missing, path)
			}
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return rules, []CDMetafieldsGetResultReferenceIssuesItem{{Code: "invalid_reference", Path: missing[0]}}, nil
	}
	return rules, nil, nil
}

func (w Metaobjects) patchNative(ctx context.Context, store uuid.UUID, kind, id string, req CDMetafieldsPatchRequest) error {
	if w.Usage == nil {
		return errors.New("custom data admission not configured")
	}
	if len(req.Operations) > 100 || len(req.Operations) == 0 || decimal(req.ExpectedRevision) < 0 || !commandKey.MatchString(req.IdempotencyKey) {
		return ErrInvalidEntry
	}
	if kind == "customer" {
		if decimal(id) <= 0 {
			return ErrInvalidEntry
		}
		if w.CursorRoot == "" {
			return ErrCustomerAuthority
		}
		w.wire.customer = decimal(id)
	}
	w.wire.catalog = kind == "product"
	_, err := w.command(ctx, store, "metafields.patch", req.IdempotencyKey, nil, func(tx pgx.Tx, q *sqlc.Queries) (Version, error) {
		return w.patchDocument(ctx, tx, q, store, kind, id, req, namespaceGrant{}, w.wire.out.(*CDMetafieldsGetResult))
	})
	return err
}

func (w Metaobjects) patchDocument(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, store uuid.UUID, kind, id string, req CDMetafieldsPatchRequest, grant namespaceGrant, out *CDMetafieldsGetResult) (Version, error) {
	appNS := grant.name
	p := sqlc.NativeCustomDocumentParams{SourceID: nativesource.ID(store), OwnerType: kind, OwnerID: id}
	doc, err := w.nativeDocument(ctx, q, p, true)
	if err != nil {
		return Version{}, err
	}
	if doc.Revision != req.ExpectedRevision || appNS == "" && (kind == "customer" || kind == "market") && !hmac.Equal([]byte(req.EditToken), []byte(doc.EditToken)) {
		return Version{}, ErrEditConflict
	}
	var old, rowDelta int64
	if doc.ID == nil {
		rowDelta = 1
	} else {
		raw, err := json.Marshal(doc.Values)
		if err != nil {
			return Version{}, err
		}
		old = int64(len(raw))
	}
	fields, err := q.NativeCustomFields(ctx, kind)
	if err != nil {
		return Version{}, err
	}
	restricted := map[string]bool{}
	lists := map[string]bool{}
	var languages []string
	allowed, types := map[string]bool{}, map[string]string{}
	for _, f := range fields {
		allowed[f.Namespace+"."+f.Key] = !f.Expired && ((appNS != "" && appNS == f.Namespace) || (appNS == "" && (!f.ExternalAppID.Valid || f.Editable)))
		if target, ref := strings.CutSuffix(f.ValueType, "_reference"); ref && appNS != "" && f.Namespace == appNS && !grant.canRead(target) {
			restricted[f.Namespace+"."+f.Key] = true
		}
		lists[f.Namespace+"."+f.Key] = f.IsList
		types[f.Namespace+"."+f.Key] = f.ValueType
	}
	needsLanguages := false
	for _, op := range req.Operations {
		if op.Op == "set" && types[value(op.Namespace, "")+"."+op.Key] == "language" {
			needsLanguages = true
			break
		}
	}
	if needsLanguages {
		settings, err := q.ReadSetup(ctx)
		if err != nil {
			return Version{}, err
		}
		languages = settings.Languages
	}
	changedKeys := make([]string, 0, len(req.Operations))
	indexes := map[string]int{}
	for i, op := range req.Operations {
		ns := value(op.Namespace, "")
		path := ns + "." + op.Key
		indexes[path] = i
		if !identifier.MatchString(ns) || !identifier.MatchString(op.Key) || !allowed[path] {
			return Version{}, &InvalidMetafield{Path: path, Index: i, Reason: "Use an existing field only once."}
		}
		delete(allowed, path)
		previous := doc.Values[ns][op.Key]
		switch {
		case op.Op == "set" && len(op.Value) > 0:
			if restricted[path] {
				return Version{}, integrations.ErrScope
			}
			if !validValueEscapes(op.Value) {
				return Version{}, ErrInvalidEntry
			}
			if kind == "customer" && types[path] == "single_line_text_field" && !lists[path] {
				var text *string
				if json.Unmarshal(op.Value, &text) != nil || text == nil {
					return Version{}, ErrInvalidEntry
				}
				// Erasure credits the stored text, not the original JSON escape spelling.
				op.Value, _ = json.Marshal(*text)
			}
			if typ := types[path]; nativeScalarType(typ, lists[path]) {
				op.Value = normalizeNativeScalar(typ, lists[path], op.Value)
				if typ == "language" {
					var lang string
					if json.Unmarshal(op.Value, &lang) != nil || !slices.Contains(languages, lang) {
						return Version{}, &InvalidMetafield{Path: path, Index: i, Reason: "Use a language enabled for this store."}
					}
				}
			}
			if doc.Values[ns] == nil {
				doc.Values[ns] = map[string]json.RawMessage{}
			}
			doc.Values[ns][op.Key] = op.Value
		case op.Op == "unset" && len(op.Value) == 0:
			delete(doc.Values[ns], op.Key)
			if len(doc.Values[ns]) == 0 {
				delete(doc.Values, ns)
			}
		default:
			return Version{}, &InvalidMetafield{Path: path, Index: i, Reason: "Supply a value for set or omit the value for unset."}
		}
		if kind == "product" && !strings.HasPrefix(ns, "app_") && !bytes.Equal(previous, doc.Values[ns][op.Key]) {
			changedKeys = append(changedKeys, path)
		}
	}
	check := doc
	check.Values = map[string]map[string]json.RawMessage{}
	for ns, values := range doc.Values {
		if strings.HasPrefix(ns, "app_") {
			encoded, e := json.Marshal(values)
			if e != nil || len(encoded) > 32<<10 {
				return Version{}, ErrInvalidEntry
			}
			// Do not revalidate untouched references after an app loses read access.
			if appNS != "" && ns != appNS {
				continue
			}
			for key := range values {
				if _, ok := indexes[ns+"."+key]; ok {
					if check.Values[ns] == nil {
						check.Values[ns] = map[string]json.RawMessage{}
					}
					check.Values[ns][key] = values[key]
				}
			}
			continue
		} else if appNS != "" {
			continue
		}
		check.Values[ns] = values
	}
	rules, issues, err := nativeRules(ctx, q, p, check)
	if len(issues) > 0 {
		err = &InvalidMetafield{Path: issues[0].Path, Reason: "Choose a reference that exists.", Index: -1}
	}
	if err != nil {
		if invalid, ok := err.(*InvalidMetafield); ok {
			if i, found := indexes[invalid.Path]; found {
				invalid.Index = i
			}
		}
		return Version{}, err
	}
	candidates := make(map[string]string)
	for path := range indexes {
		f := rules[path]
		if f.ValueType != "id" {
			continue
		}
		rawID := doc.Values[f.Namespace][f.Key]
		if len(rawID) == 0 {
			continue
		}
		var candidate string
		if json.Unmarshal(rawID, &candidate) != nil {
			return Version{}, ErrInvalidEntry
		}
		candidates[path] = candidate
	}
	if len(candidates) > 0 {
		values, e := json.Marshal(candidates)
		if e != nil {
			return Version{}, e
		}
		conflicts, e := q.NativeUniqueIDConflicts(ctx, sqlc.NativeUniqueIDConflictsParams{OwnerType: kind, ExceptID: decimal(value(doc.ID, "0")), Candidates: values})
		if e != nil {
			return Version{}, e
		}
		if len(conflicts) > 0 {
			path := conflicts[0]
			return Version{}, &InvalidMetafield{Path: path, Reason: "This ID is already in use.", Index: indexes[path]}
		}
	}
	raw, err := json.Marshal(doc.Values)
	if err != nil {
		return Version{}, err
	}
	if len(raw) > 256<<10 {
		return Version{}, ErrInvalidEntry
	}
	if err = w.Usage(ctx, tx, rowDelta, int64(len(raw))-old); err != nil {
		return Version{}, err
	}
	var v Version
	if doc.ID == nil {
		r, err := q.CreateNativeCustomDocument(ctx, sqlc.CreateNativeCustomDocumentParams{SourceID: p.SourceID, OwnerType: kind, OwnerID: id, ValuesJson: raw})
		if err != nil {
			return v, err
		}
		v = Version(r)
	} else {
		r, err := q.SaveNativeCustomDocument(ctx, sqlc.SaveNativeCustomDocumentParams{SourceID: p.SourceID, ID: decimal(*doc.ID), Revision: decimal(doc.Revision), ValuesJson: raw})
		if err != nil {
			return v, err
		}
		v = Version(r)
	}
	if len(changedKeys) > 0 && w.ProductFieldsChanged != nil {
		if err := w.ProductFieldsChanged(ctx, tx, store, decimal(id), changedKeys); err != nil {
			return v, err
		}
	}
	doc, err = w.nativeDocument(ctx, q, p, appNS != "")
	if err == nil {
		*out = doc
	}
	return v, err
}

var exactDecimal = regexp.MustCompile(`^-?[0-9]{1,26}([.][0-9]{1,12})?$`)
var exactInteger = regexp.MustCompile(`^-?[0-9]+$`)

// ValidProductLiteral checks the canonical string operand or assignment for a scalar definition.
func ValidProductLiteral(typ, s string) bool {
	switch typ {
	case "id", "choice_list":
		return strings.TrimSpace(s) != "" && ValidProductLiteral("single_line_text_field", s)
	case "email":
		parsed, err := mail.ParseAddress(s)
		return err == nil && parsed.Address == s && ValidProductLiteral("single_line_text_field", s)
	case "single_line_text_field":
		return !strings.ContainsAny(s, "\r\n\x00") && utf8.RuneCountInString(s) <= 255
	case "url":
		return refs.CustomDataURL(s, false)
	case "multi_line_text_field":
		return len(s) <= 64<<10 && !strings.ContainsRune(s, 0)
	case "language":
		return localeCode.MatchString(s)
	case "color":
		return hexRGB.MatchString(s)
	case "date_time":
		_, err := time.Parse(time.RFC3339Nano, s)
		return err == nil
	case "boolean":
		return s == "true" || s == "false"
	case "date":
		_, err := time.Parse(time.DateOnly, s)
		return err == nil
	case "number_integer":
		_, err := strconv.ParseInt(s, 10, 64)
		return err == nil && exactInteger.MatchString(s)
	case "number_decimal":
		return exactDecimal.MatchString(s)
	}
	return false
}

// numberString writes a JSON number given for an integer or decimal field as the decimal string the field
// stores. The number's own text is kept, never read through a float, so it is validated exactly as that string
// would be (an exponent, a fraction for an integer or an out-of-range value is still refused).
func numberString(typ string, raw json.RawMessage) json.RawMessage {
	text := bytes.TrimSpace(raw)
	if typ != "number_integer" && typ != "number_decimal" || len(text) == 0 || text[0] != '-' && (text[0] < '0' || text[0] > '9') || !json.Valid(text) {
		return raw
	}
	out, err := json.Marshal(string(text))
	if err != nil {
		return raw
	}
	return out
}

func validNativeScalar(typ string, list bool, raw json.RawMessage) bool {
	if list {
		var items []json.RawMessage
		if json.Unmarshal(raw, &items) != nil || items == nil || len(items) > 100 {
			return false
		}
		for _, item := range items {
			if !validNativeScalar(typ, false, item) {
				return false
			}
		}
		return true
	}
	if len(measurementUnits[typ]) > 0 || slices.Contains([]string{"json", "money", "link", "rating", "rich_text_field"}, typ) {
		return structuredValue(typ, raw)
	}
	if typ == "boolean" {
		return ValidProductLiteral(typ, string(bytes.TrimSpace(raw)))
	}
	var s *string
	return json.Unmarshal(raw, &s) == nil && s != nil && ValidProductLiteral(typ, *s)
}

func (w Metaobjects) deleteProductField(ctx context.Context, store uuid.UUID, id, revision int64, key string) error {
	_, err := w.command(ctx, store, "field.delete", key, nil, func(tx pgx.Tx, q *sqlc.Queries) (Version, error) {
		f, err := q.DeleteProductField(ctx, sqlc.DeleteProductFieldParams{ID: id, Revision: revision})
		if errors.Is(err, pgx.ErrNoRows) {
			return Version{}, ErrEditConflict
		}
		if err != nil {
			return Version{}, err
		}
		if err = w.clearProductValues(ctx, tx, q, nativesource.ID(store), f.Namespace, f.Key); err != nil {
			return Version{}, err
		}
		if w.ProductFieldsChanged != nil {
			err = w.ProductFieldsChanged(ctx, tx, store, 0, []string{f.Namespace + "." + f.Key})
		}
		return Version{id, revision}, err
	})
	return err
}

func (w Metaobjects) clearProductValues(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, source uuid.UUID, namespace, key string) error {
	p := sqlc.ClearProductFieldPageParams{SourceID: source, Namespace: namespace, Key: key}
	var delta int64
	for {
		rows, err := q.ClearProductFieldPage(ctx, p)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			break
		}
		for _, row := range rows {
			before, err := json.Marshal(json.RawMessage(row.OldValues))
			if err != nil {
				return err
			}
			after, err := json.Marshal(json.RawMessage(row.ValuesJson))
			if err != nil {
				return err
			}
			delta += int64(len(after) - len(before))
			p.AfterID = row.ID
		}
	}
	if delta == 0 {
		return nil
	}
	if w.Usage == nil {
		return errors.New("custom data admission not configured")
	}
	return w.Usage(ctx, tx, 0, delta)
}

// encoding/json accepts unpaired UTF-16 escapes, but PostgreSQL jsonb
// rejects them. Scan the raw value before any text normalization.
func validValueEscapes(raw []byte) bool {
	for len(raw) > 0 {
		i := bytes.IndexByte(raw, '\\')
		if i < 0 {
			return true
		}
		raw = raw[i:]
		if len(raw) < 2 {
			return false
		}
		if raw[1] != 'u' {
			raw = raw[2:]
			continue
		}
		if len(raw) < 6 {
			return false
		}
		code, err := strconv.ParseUint(string(raw[2:6]), 16, 16)
		raw = raw[6:]
		if err != nil || code == 0 || code >= 0xdc00 && code <= 0xdfff {
			return false
		}
		if code >= 0xd800 && code <= 0xdbff {
			if len(raw) < 6 || raw[0] != '\\' || raw[1] != 'u' {
				return false
			}
			low, err := strconv.ParseUint(string(raw[2:6]), 16, 16)
			if err != nil || low < 0xdc00 || low > 0xdfff {
				return false
			}
			raw = raw[6:]
		}
	}
	return true
}

func privateFieldType(typ string) bool {
	kind, ref := strings.CutSuffix(typ, "_reference")
	return (ref && !referableKind(kind)) || typ == "id" || typ == "choice_list" || typ == "email"
}
func nativeConstraints(f CDFieldsCreateRequest) ([]int64, []string, error) {
	targets, choices := []int64{}, []string{}
	if f.ValueType == "mixed_reference" || f.ValueType == "metaobject_reference" {
		if len(f.TargetDefinitionIDS) < 1 || len(f.TargetDefinitionIDS) > 16 || f.ValueType == "metaobject_reference" && len(f.TargetDefinitionIDS) != 1 {
			return nil, nil, ErrInvalidEntry
		}
		for _, s := range f.TargetDefinitionIDS {
			id := decimal(s)
			if id <= 0 || slices.Contains(targets, id) {
				return nil, nil, ErrInvalidEntry
			}
			targets = append(targets, id)
		}
	} else if len(f.TargetDefinitionIDS) > 0 {
		return nil, nil, ErrInvalidEntry
	}
	if f.ValueType == "choice_list" {
		if len(f.Validations.Choices) < 1 || len(f.Validations.Choices) > 100 {
			return nil, nil, ErrInvalidEntry
		}
		for _, s := range f.Validations.Choices {
			if !ValidProductLiteral("choice_list", s) || slices.Contains(choices, s) {
				return nil, nil, ErrInvalidEntry
			}
			choices = append(choices, s)
		}
		f.Validations.Choices = nil
	}
	if !reflect.DeepEqual(f.Validations, CDFieldsCreateRequestValidations{}) {
		return nil, nil, ErrUnsupported
	}
	return targets, choices, nil
}
func validChoice(raw json.RawMessage, choices []string) bool {
	var s string
	return json.Unmarshal(raw, &s) == nil && slices.Contains(choices, s)
}

func pairFields(ctx context.Context, q *sqlc.Queries, id int64, enabled bool) error {
	matched, err := q.PairOrderFields(ctx, sqlc.PairOrderFieldsParams{ID: id, Enabled: enabled})
	if err != nil {
		return err
	}
	if !matched.Bool && enabled {
		return &InvalidMetafield{Path: "copy_to_order", Reason: "Use matching field types, list settings and validations on the draft and order.", Index: -1}
	}
	return nil
}
