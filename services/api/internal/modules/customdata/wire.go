package customdata

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/nativesource"
)

var (
	ErrUnsupported    = errors.New("custom data operation is not supported")
	ErrSchemaConflict = errors.New("custom data schema changed")
	ErrQuota          = errors.New("extension data allowance exceeded")
)

// Commands replay the original HTTP result after a lost reply. Company saves
// resolve the current record so the receipt cannot expose removed contacts.
type wireCommand struct {
	payload  map[string]any
	schema   int64
	readOp   string
	out      any
	customer int64 // the customer a metafields.patch is for; 0 for every other owner
	catalog  bool  // the command may change collections (a product's metafields): it takes the catalog lock first
}

var nativeReferenceTypes = []string{"page_reference", "article_reference", "product_reference", "variant_reference", "file_reference", "collection_reference", "blog_reference", "company_reference", "order_reference", "customer_reference", "image_reference", "video_reference"}

func number(n int64) string { return strconv.FormatInt(n, 10) }
func decimal(s string) int64 {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 || number(n) != s {
		return -1
	}
	return n
}
func value[T any](p *T, fallback T) T {
	if p != nil {
		return *p
	}
	return fallback
}
func timestamp(t time.Time) string { return t.UTC().Format("2006-01-02 15:04:05.000000") }

func (w Metaobjects) read(ctx context.Context, store uuid.UUID, op string, in, out any) error {
	if w.DB == nil {
		return errors.New("custom data database unavailable")
	}
	ids, _ := in.(map[string]string)
	return pgx.BeginTxFunc(ctx, w.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		switch op {
		case "companies/list":
			page, e := companyRecords(ctx, q, *in.(*CompanyQuery))
			*out.(*CompanyPage) = page
			return e
		case "definitions/list", "entries/list", "fields/list", "references":
			return w.list(ctx, q, store, op, in, out)
		}
		if op == "metafields/get" {
			doc, err := w.nativeDocument(ctx, q, sqlc.NativeCustomDocumentParams{SourceID: nativesource.ID(store), OwnerType: ids["owner_type"], OwnerID: ids["owner_id"]}, false)
			if err == nil {
				*out.(*CDMetafieldsGetResult) = doc
			}
			return err
		}
		return readResource(ctx, q, store, op, Version{ID: decimal(ids["id"])}, out)
	})
}

func readResource(ctx context.Context, q *sqlc.Queries, store uuid.UUID, op string, v Version, out any) error {
	schema, err := q.CustomSchemaRevision(ctx)
	if err != nil {
		return err
	}
	switch op {
	case "companies/get":
		page, e := companyRecords(ctx, q, CompanyQuery{Parent: "0", After: "0", OnlyID: number(v.ID)})
		if e != nil {
			return e
		}
		if len(page.Nodes) != 1 {
			return pgx.ErrNoRows
		}
		*out.(*CompanyRecord) = page.Nodes[0]
		return nil
	case "fields/get":
		rows, err := q.AdminCustomFieldPage(ctx, sqlc.AdminCustomFieldPageParams{FieldID: v.ID, PageSize: 1})
		if err != nil {
			return err
		}
		if len(rows) != 1 {
			return pgx.ErrNoRows
		}
		f := fieldOutput(rows[0])
		b, err := json.Marshal(f)
		if err != nil {
			return err
		}
		dst := out.(*CDFieldsGetResult)
		dst.SchemaRevision = number(schema)
		return json.Unmarshal(b, dst)
	case "types":
		caps := []CDTypeCapability{}
		metaobjectTypes := []string{"single_line_text_field", "id", "metaobject_reference", "mixed_reference"}

		for _, typ := range slices.Concat(metaobjectTypes, nativeReferenceTypes, nativeScalarTypes, []string{"email", "choice_list"}) {
			editor, liquid := typ, typ
			cap := CDTypeCapability{ValueType: typ, Supported: true, Units: []string{}, ValidationKeys: []string{}, FilterOperators: []string{}, CollectionOperators: []string{}}
			cap.ListAllowed = nativeScalarType(typ, true)
			if units, ok := measurementUnits[typ]; ok {
				cap.Units = slices.Clone(units)
			}
			if kind, ref := strings.CutSuffix(typ, "_reference"); ref {
				if kind == "mixed" {
					kind = "metaobject"
				}
				cap.ReferenceKind = &kind
				cap.ListAllowed = true
				editor, liquid = "resource", "reference"
			}
			switch typ {
			case "choice_list":
				cap.ValidationKeys = []string{"choices"}
			case "single_line_text_field":
				cap.ListAllowed = true
				cap.CollectionOperators = []string{"eq", "neq", "starts_with", "contains"}
			case "number_integer", "number_decimal":
				cap.CollectionOperators = []string{"eq", "neq", "gt", "gte", "lt", "lte"}
			case "boolean":
				cap.CollectionOperators = []string{"eq"}
			case "date":
				cap.CollectionOperators = []string{"before", "after"}
			}
			cap.Editor, cap.LiquidValue = &editor, &liquid
			caps = append(caps, cap)
		}
		fieldDefinitions := map[string]CDFieldDefinitionCapability{
			"metaobject": {ValueTypes: metaobjectTypes, CreateFields: []string{"key", "name", "value_type", "is_list", "required", "public", "filterable", "target_definition_ids"}, UpdateFields: []string{}},
		}
		for _, owner := range nativeOwners {
			c := CDFieldDefinitionCapability{ValueTypes: slices.Concat(metaobjectTypes, nativeReferenceTypes, nativeScalarTypes, []string{"email", "choice_list"}), CreateFields: []string{"namespace", "key", "name", "value_type", "is_list", "target_definition_ids", "validations"}, UpdateFields: []string{}}
			switch owner {
			case "order", "draft_order":
				c.CreateFields = append(c.CreateFields, "copy_to_order")
				c.UpdateFields = []string{"copy_to_order"}
			case "customer":
				c.CreateFields = append(c.CreateFields, "public")
				c.UpdateFields = []string{"public"}
			case "product", "variant":
				c.Deletable = owner == "product"
				c.UpdateFields = []string{"public", "filterable", "position"}
				c.CreateFields = append(c.CreateFields, c.UpdateFields...)
			}
			fieldDefinitions[owner] = c
		}
		*out.(*CDTypesResult) = CDTypesResult{ProductOptionReferences: true, FieldDefinitions: fieldDefinitions, SchemaRevision: number(schema), ContractVersion: "1", Types: caps, Markets: []CDContextMarket{}, Limits: CDTypesResultLimits{Fields: 100, ListItems: 100, Operations: 100, DocumentBytes: 256 << 10}}
		return nil
	case "definitions/get":
		d, err := q.AdminMetaobjectDefinition(ctx, v.ID)
		if err != nil {
			return err
		}
		fields, err := q.AdminMetaobjectFields(ctx, v.ID)
		if err != nil {
			return err
		}
		result := CDDefinitionsGetResult{ID: number(d.ID), Type: d.Type, Name: d.Name, Revision: number(d.Revision), StorefrontAccess: d.StorefrontAccess, CreatedAt: timestamp(d.CreatedAt), UpdatedAt: timestamp(d.UpdatedAt), SchemaState: "ready", SchemaRevision: number(schema), Fields: make([]CDFieldDefinition, 0, len(fields))}
		for i, f := range fields {
			targets := make([]string, len(f.Targets))
			for j, id := range f.Targets {
				targets[j] = number(id)
			}
			index, gen := "disabled", "0"
			if f.Filterable || f.ValueType == "id" {
				index, gen = "ready", "1"
			}
			result.Fields = append(result.Fields, CDFieldDefinition{ID: number(f.ID), Revision: "1", CreatedAt: timestamp(f.CreatedAt), UpdatedAt: timestamp(f.CreatedAt), OwnerType: "metaobject", OwnerDefinitionID: result.ID, Key: f.Key, Name: f.Name, Position: &i, ValueType: f.ValueType, IsList: f.IsList, Required: f.Required, Public: f.Public, Filterable: f.Filterable, TargetDefinitionIDS: targets, IndexState: index, IndexGeneration: gen})
		}
		*out.(*CDDefinitionsGetResult) = result
		return nil
	case "entries/get":
		e, err := q.AdminMetaobjectEntry(ctx, v.ID)
		if err != nil {
			return err
		}
		result := CDEntriesGetResult{ID: number(e.ID), DefinitionID: number(e.DefinitionID), Revision: number(e.Revision), SchemaRevision: number(schema), CreatedAt: timestamp(e.CreatedAt), UpdatedAt: timestamp(e.UpdatedAt), Handle: e.Handle, DisplayName: e.Handle, Status: e.Status, SEO: map[string]json.RawMessage{}}
		if err = json.Unmarshal(e.ValuesJson, &result.Values); err != nil {
			return err
		}
		*out.(*CDEntriesGetResult) = result
		return nil
	case "fields/delete":
		*out.(*CDFieldsDeleteResult) = CDFieldsDeleteResult{ID: number(v.ID), Deleted: true, SchemaRevision: number(schema)}
		return nil
	case "entries/delete":
		*out.(*CDEntriesDeleteResult) = CDEntriesDeleteResult{ID: number(v.ID), Revision: number(v.Revision), Status: "deleted", SchemaRevision: number(schema)}
		return nil
	default:
		return ErrUnsupported
	}
}

func (w Metaobjects) write(ctx context.Context, store uuid.UUID, op string, body json.RawMessage, out any) error {
	if w.DB == nil {
		return errors.New("custom data database unavailable")
	}
	if len(body) > 256<<10 || !utf8.Valid(body) {
		return ErrInvalidEntry
	}
	valid, err := sqlc.New(w.DB).ValidCustomCommandJSON(ctx, string(body))
	if err != nil {
		return err
	}
	if !valid {
		return ErrInvalidEntry
	}
	var cmd struct {
		ID       string `json:"id"`
		Key      string `json:"idempotency_key"`
		Expected string `json:"expected_revision"`
		Schema   string `json:"expected_schema_revision"`
	}
	if json.Unmarshal(body, &cmd) != nil {
		return ErrInvalidEntry
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	wire := &wireCommand{schema: decimal(cmd.Schema), out: out}
	if wire.schema < 0 || dec.Decode(&wire.payload) != nil {
		return ErrInvalidEntry
	}
	w.wire = wire
	switch op {
	case "companies/save":
		wire.readOp = "companies/get"
		return w.saveCompany(ctx, store, body)
	case "fields/create":
		var req CDFieldsCreateRequest
		if json.Unmarshal(body, &req) != nil {
			return ErrInvalidEntry
		}
		wire.readOp = "fields/get"
		return w.createNativeField(ctx, store, req)
	case "fields/delete":
		wire.readOp = "fields/delete"
		return w.deleteProductField(ctx, store, decimal(cmd.ID), decimal(cmd.Expected), cmd.Key)
	case "fields/update":
		var req CDFieldsUpdateRequest
		if json.Unmarshal(body, &req) != nil {
			return ErrInvalidEntry
		}
		wire.readOp = "fields/get"
		_, setPosition := wire.payload["position"]
		return w.updateNativeFieldSettings(ctx, store, decimal(cmd.ID), req, setPosition)
	case "metafields/patch":
		var req CDMetafieldsPatchRequest
		if json.Unmarshal(body, &req) != nil {
			return ErrInvalidEntry
		}
		kind, _ := wire.payload["owner_type"].(string)
		id, _ := wire.payload["owner_id"].(string)
		return w.patchNative(ctx, store, kind, id, req)
	case "definitions/create":
		var req CDDefinitionsCreateRequest
		if json.Unmarshal(body, &req) != nil {
			return ErrInvalidEntry
		}
		if value(req.Description, "") != "" || value(req.DisplayNameFieldKey, "") != "" || len(req.DisplayNameFieldID) > 0 && string(req.DisplayNameFieldID) != "null" || value(req.OnlineStore, false) || value(req.Translatable, false) {
			return ErrUnsupported
		}
		in := DefinitionInput{Type: req.Type, Name: req.Name, StorefrontAccess: value(req.StorefrontAccess, "none")}
		for _, f := range req.Fields {
			if f.ID != nil || f.ExpectedRevision != nil || value(f.Description, "") != "" || !reflect.DeepEqual(f.Validations, CDFieldsCreateRequestValidations{}) || value(f.Translatable, false) || value(f.MarketLocalizable, false) || value(f.Searchable, false) || value(f.Sortable, false) {
				return ErrUnsupported
			}
			field := Field{Type: f.ValueType, Key: f.Key, Name: f.Name, List: value(f.IsList, false), Public: value(f.Public, false), Required: value(f.Required, false), Filterable: value(f.Filterable, false)}
			for _, id := range f.TargetDefinitionIDS {
				field.Targets = append(field.Targets, decimal(id))
			}
			in.Fields = append(in.Fields, field)
		}
		wire.readOp = "definitions/get"
		_, err = w.CreateDefinition(ctx, store, cmd.Key, in)
	case "definitions/update":
		var req CDDefinitionsUpdateRequest
		if json.Unmarshal(body, &req) != nil {
			return ErrInvalidEntry
		}
		if value(req.Description, "") != "" || value(req.DisplayNameFieldKey, "") != "" || len(req.DisplayNameFieldID) > 0 && string(req.DisplayNameFieldID) != "null" || value(req.Translatable, false) || value(req.OnlineStore, false) {
			return ErrUnsupported
		}
		wire.readOp = "definitions/get"
		_, err = w.command(ctx, store, "definition.update", cmd.Key, nil, func(_ pgx.Tx, q *sqlc.Queries) (Version, error) {
			next, err := q.UpdateHTTPMetaobjectDefinition(ctx, sqlc.UpdateHTTPMetaobjectDefinitionParams{ID: decimal(cmd.ID), Revision: decimal(cmd.Expected), Name: pgtype.Text{String: value(req.Name, ""), Valid: req.Name != nil}, Access: pgtype.Text{String: value(req.StorefrontAccess, ""), Valid: req.StorefrontAccess != nil}})
			if errors.Is(err, pgx.ErrNoRows) {
				return Version{}, ErrEditConflict
			}
			if err != nil {
				return Version{}, err
			}
			if req.Fields != nil {
				fields, err := q.AdminMetaobjectFields(ctx, next.ID)
				if err != nil {
					return Version{}, err
				}
				if !slices.EqualFunc(req.Fields, fields, matchesDefinitionField) {
					return Version{}, ErrUnsupported
				}
			}
			return Version(next), nil
		})
	case "entries/create", "entries/update":
		var req CDEntriesCreateRequest
		if json.Unmarshal(body, &req) != nil {
			return ErrInvalidEntry
		}
		if value(req.TemplateSuffix, "") != "" || value(req.SEO, CDPageSEO{}) != (CDPageSEO{}) {
			return ErrUnsupported
		}
		wire.readOp = "entries/get"
		in := EntryInput{Handle: req.Handle, DefinitionID: decimal(req.DefinitionID), Status: value(req.Status, ""), Operations: req.Operations}
		if op == "entries/update" {
			in.ID, in.ExpectedRevision = decimal(cmd.ID), decimal(cmd.Expected)
		}
		_, err = w.SaveEntry(ctx, store, cmd.Key, in)
	case "entries/delete":
		wire.readOp = op
		_, err = w.DeleteEntry(ctx, store, cmd.Key, Version{}, Version{ID: decimal(cmd.ID), Revision: decimal(cmd.Expected)})
	default:
		return ErrUnsupported
	}
	return err
}

func matchesDefinitionField(in CDDefinitionFieldInput, saved sqlc.AdminMetaobjectFieldsRow) bool {
	validations := in.Validations
	if len(validations.Choices) == 0 {
		validations.Choices = nil
	}
	if len(validations.MimeTypes) == 0 {
		validations.MimeTypes = nil
	}
	return value(in.ID, number(saved.ID)) == number(saved.ID) && value(in.ExpectedRevision, "1") == "1" &&
		in.Key == saved.Key && in.Name == saved.Name && in.ValueType == saved.ValueType &&
		value(in.IsList, false) == saved.IsList && value(in.Required, false) == saved.Required &&
		value(in.Public, false) == saved.Public && value(in.Filterable, false) == saved.Filterable &&
		value(in.Description, "") == "" && reflect.DeepEqual(validations, CDFieldsCreateRequestValidations{}) &&
		!value(in.Translatable, false) && !value(in.MarketLocalizable, false) && !value(in.Searchable, false) && !value(in.Sortable, false) &&
		slices.EqualFunc(in.TargetDefinitionIDS, saved.Targets, func(in string, saved int64) bool { return decimal(in) == saved })
}

func decodeOperations(in *EntryInput, rules []sqlc.MetaobjectFieldRulesRow) error {
	if len(in.Operations) == 0 {
		return nil
	}
	if len(in.Operations) > 100 {
		return ErrInvalidEntry
	}
	byKey := map[string]sqlc.MetaobjectFieldRulesRow{}
	for _, r := range rules {
		byKey[r.Key] = r
	}
	in.Set = map[string]string{}
	in.References = map[string][]int64{}
	seen := map[string]bool{}
	for _, op := range in.Operations {
		r, ok := byKey[op.Key]
		if !ok || seen[op.Key] || value(op.Namespace, "") != "" {
			return ErrInvalidEntry
		}
		seen[op.Key] = true
		if op.Op == "unset" && len(op.Value) == 0 {
			in.Unset = append(in.Unset, op.Key)
			continue
		}
		if op.Op != "set" || len(op.Value) == 0 || bytes.Equal(op.Value, []byte("null")) {
			return ErrInvalidEntry
		}
		if r.ValueType == "single_line_text_field" || r.ValueType == "id" {
			var s string
			if json.Unmarshal(op.Value, &s) != nil {
				return ErrInvalidEntry
			}
			in.Set[op.Key] = s
			continue
		}
		refs := []json.RawMessage{op.Value}
		if r.IsList && json.Unmarshal(op.Value, &refs) != nil {
			return ErrInvalidEntry
		}
		ids := make([]int64, len(refs))
		for i, raw := range refs {
			var ref map[string]string
			if json.Unmarshal(raw, &ref) != nil || len(ref) != 2 || ref["kind"] != "metaobject" {
				return ErrInvalidEntry
			}
			ids[i] = decimal(ref["id"])
		}
		in.References[op.Key] = ids
	}
	return nil
}
