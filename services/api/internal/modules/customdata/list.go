package customdata

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

func fieldOutput(f sqlc.AdminCustomFieldPageRow) CDFieldDefinition {
	var position *int
	if f.Position.Valid {
		position = new(int(f.Position.Int32))
	}
	targets := make([]string, len(f.Targets))
	for i, id := range f.Targets {
		targets[i] = number(id)
	}
	index, generation := "disabled", "0"
	if f.Filterable || f.ValueType == "id" {
		index, generation = "ready", "1"
	}
	var app *FieldApplication
	if f.AppClientID != "" {
		app = &FieldApplication{Name: f.AppName, ClientID: f.AppClientID, MerchantEditable: f.MerchantEditable, PurgeAt: f.AppPurgeAt}
	}
	var validations CDFieldDefinitionValidations
	if f.ValueType == "choice_list" {
		validations.Choices = f.Choices
	}
	if f.ValueType == "rating" {
		min, max := "1", "5"
		validations.ScaleMin, validations.ScaleMax = &min, &max
	}
	return CDFieldDefinition{CopyToOrder: f.CopyToOrder, Validations: validations, Application: app, ID: number(f.ID), Revision: number(f.Revision), CreatedAt: timestamp(f.CreatedAt), UpdatedAt: timestamp(f.UpdatedAt), OwnerType: f.OwnerType, OwnerDefinitionID: number(f.DefinitionID), Namespace: f.Namespace, Key: f.Key, Name: f.Name, ValueType: f.ValueType, Position: position, IsList: f.IsList, Required: f.Required, Public: f.Public, Filterable: f.Filterable, TargetDefinitionIDS: targets, IndexState: index, IndexGeneration: generation}
}

// The signature includes the authenticated store, current schema, operation
// and normalized filters. No state is accepted from a client-supplied cursor.
type listScope struct {
	Store                    uuid.UUID
	Schema                   int64
	Op, Owner, Prefix, State string
	Parent                   int64
	TargetKind               string `json:",omitempty"`
	TargetID                 int64  `json:",omitempty"`
}

func (s listScope) mac(root, body string) []byte {
	m := hmac.New(sha256.New, []byte(root))
	m.Write([]byte("merqa:customdata:admin-list:v1\x00"))
	b, _ := json.Marshal(s)
	m.Write(b)
	m.Write([]byte(body))
	return m.Sum(nil)
}
func (s listScope) position(root, token string) (int64, error) {
	key, err := s.seekKey(root, token)
	if err != nil || key == "" {
		return 0, err
	}
	if id := decimal(key); id > 0 {
		return id, nil
	}
	return 0, ErrInvalidEntry
}

func (s listScope) seekKey(root, token string) (string, error) {
	if token == "" {
		return "", nil
	}
	if len(token) > 4096 {
		return "", ErrInvalidEntry
	}
	body, sig, ok := strings.Cut(token, ".")
	mac, err := base64.RawURLEncoding.DecodeString(sig)
	if !ok || err != nil || !hmac.Equal(mac, s.mac(root, body)) {
		return "", ErrInvalidEntry
	}
	sep := strings.LastIndexByte(body, ':')
	if sep <= 0 || decimal(body[sep+1:]) <= time.Now().Unix() {
		return "", ErrInvalidEntry
	}
	return body[:sep], nil
}
func (s listScope) cursor(root string, id int64) *string {
	if id == 0 {
		return nil
	}
	return s.seekCursor(root, number(id))
}

func (s listScope) seekCursor(root, key string) *string {
	body := key + ":" + number(time.Now().Add(time.Hour).Unix())
	v := body + "." + base64.RawURLEncoding.EncodeToString(s.mac(root, body))
	return &v
}

type listInput struct {
	First      int    `json:"first"`
	After      string `json:"after"`
	Owner      string `json:"owner_type"`
	Definition string `json:"definition_id"`
	Parent     string `json:"owner_definition_id"`
	State      string `json:"status"`
	Query      string `json:"query"`
	TargetKind string `json:"target_kind"`
	TargetID   string `json:"target_id"`
}

func (w Metaobjects) list(ctx context.Context, q *sqlc.Queries, store uuid.UUID, op string, in, out any) error {
	if w.CursorRoot == "" {
		return errors.New("custom data cursor key unavailable")
	}
	var req listInput
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	if json.Unmarshal(b, &req) != nil || req.First < 1 || req.First > 50 {
		return ErrInvalidEntry
	}
	schema, err := q.CustomSchemaRevision(ctx)
	if err != nil {
		return err
	}
	s := listScope{Store: store, Schema: schema, Op: op, Owner: req.Owner, Prefix: strings.ToLower(req.Query), State: req.State}
	if op == "references" {
		s.TargetKind, s.TargetID = req.TargetKind, decimal(req.TargetID)
		return w.listReferences(ctx, q, s, req, out.(*CDReferencesResult))
	}
	if req.Parent != "" {
		s.Parent = decimal(req.Parent)
	}
	if op == "entries/list" {
		s.Parent = decimal(req.Definition)
	}
	if op == "entries/list" || s.Owner == "metaobject" {
		if _, err := q.AdminMetaobjectDefinition(ctx, s.Parent); err != nil {
			return err
		}
	} else if s.Parent != 0 {
		return ErrInvalidEntry
	}
	after, err := s.position(w.CursorRoot, req.After)
	if err != nil {
		return err
	}
	size := int32(req.First + 1)
	var last int64
	switch op {
	case "definitions/list":
		rows, err := q.AdminCustomDefinitionPage(ctx, sqlc.AdminCustomDefinitionPageParams{ID: after, Limit: size})
		if err != nil {
			return err
		}
		dst := CDDefinitionsListResult{Nodes: []CDDefinition{}, SchemaRevision: number(schema)}
		if len(rows) > req.First {
			dst.PageInfo.HasNextPage = true
			rows = rows[:req.First]
		}
		for _, r := range rows {
			dst.Nodes = append(dst.Nodes, CDDefinition{ID: number(r.ID), Revision: number(r.Revision), CreatedAt: timestamp(r.CreatedAt), UpdatedAt: timestamp(r.UpdatedAt), Type: r.Type, Name: r.Name, StorefrontAccess: r.StorefrontAccess, SchemaState: "ready"})
			last = r.ID
		}
		dst.PageInfo.EndCursor = s.cursor(w.CursorRoot, last)
		*out.(*CDDefinitionsListResult) = dst
	case "entries/list":
		rows, err := q.AdminCustomEntryPage(ctx, sqlc.AdminCustomEntryPageParams{DefinitionID: s.Parent, AfterID: after, Prefix: s.Prefix, State: s.State, PageSize: size})
		if err != nil {
			return err
		}
		dst := CDEntriesListResult{Nodes: []CDEntrySummary{}, SchemaRevision: number(schema)}
		if len(rows) > req.First {
			dst.PageInfo.HasNextPage = true
			rows = rows[:req.First]
		}
		for _, r := range rows {
			label := r.ColorLabel
			if label == "" {
				label = r.Handle
			}
			dst.Nodes = append(dst.Nodes, CDEntrySummary{SwatchHex: r.SwatchHex, SwatchImage: r.SwatchImage, ID: number(r.ID), Revision: number(r.Revision), DefinitionID: number(r.DefinitionID), CreatedAt: timestamp(r.CreatedAt), UpdatedAt: timestamp(r.UpdatedAt), Handle: r.Handle, Status: r.Status, DisplayName: label})
			last = r.ID
		}
		dst.PageInfo.EndCursor = s.cursor(w.CursorRoot, last)
		*out.(*CDEntriesListResult) = dst
	case "fields/list":
		if s.Owner != "metaobject" && !nativeOwner(s.Owner) {
			return ErrUnsupported
		}
		rows, err := q.AdminCustomFieldPage(ctx, sqlc.AdminCustomFieldPageParams{OwnerType: s.Owner, DefinitionID: s.Parent, AfterID: after, PageSize: size})
		if err != nil {
			return err
		}
		dst := CDFieldsListResult{Nodes: []CDFieldDefinition{}, SchemaRevision: number(schema)}
		if len(rows) > req.First {
			dst.PageInfo.HasNextPage = true
			rows = rows[:req.First]
		}
		for _, r := range rows {
			dst.Nodes = append(dst.Nodes, fieldOutput(r))
			last = r.ID
		}
		dst.PageInfo.EndCursor = s.cursor(w.CursorRoot, last)
		*out.(*CDFieldsListResult) = dst
	default:
		return ErrUnsupported
	}
	return nil
}

func (w Metaobjects) listReferences(ctx context.Context, q *sqlc.Queries, s listScope, req listInput, out *CDReferencesResult) error {
	switch s.TargetKind {
	case "product", "variant", "collection", "page", "article", "file", "customer", "order", "metaobject":
	default:
		return ErrInvalidEntry
	}
	if s.TargetID <= 0 {
		return ErrInvalidEntry
	}
	seek, err := s.seekKey(w.CursorRoot, req.After)
	if err != nil {
		return err
	}
	*out = CDReferencesResult{Nodes: []CDReferenceEdge{}, Coverage: "merchant_custom_data", SchemaRevision: number(s.Schema)}
	if s.TargetKind != "metaobject" {
		return nil
	}
	if _, err := q.AdminMetaobjectEntry(ctx, s.TargetID); err != nil {
		return err
	}
	p := sqlc.AdminCustomReferencePageParams{TargetID: s.TargetID, PageSize: int32(req.First + 1)}
	if strings.HasPrefix(seek, "product:") {
		return w.optionReferences(ctx, q, s, req.First, seek, out)
	}
	if seek != "" {
		parts := strings.Split(seek, ":")
		if len(parts) != 3 {
			return ErrInvalidEntry
		}
		entry, field, position := decimal(parts[0]), decimal(parts[1]), decimal(parts[2])
		if entry <= 0 || field <= 0 || position < 0 || position > 99 {
			return ErrInvalidEntry
		}
		p.AfterEntryID, p.AfterFieldID, p.AfterPosition = entry, field, int32(position)
	}
	rows, err := q.AdminCustomReferencePage(ctx, p)
	if err != nil {
		return err
	}
	if len(rows) > req.First {
		out.PageInfo.HasNextPage = true
		rows = rows[:req.First]
	}
	for _, r := range rows {
		out.Nodes = append(out.Nodes, CDReferenceEdge{SourceKind: "metaobject", SourceID: number(r.EntryID), FieldDefinitionID: number(r.FieldID), ContextID: "0", Position: int(r.Position), TargetKind: "metaobject", TargetID: number(r.TargetID)})
	}
	if len(rows) > 0 {
		last := rows[len(rows)-1]
		out.PageInfo.EndCursor = s.seekCursor(w.CursorRoot, fmt.Sprintf("%d:%d:%d", last.EntryID, last.FieldID, last.Position))
	}
	if out.PageInfo.HasNextPage {
		return nil
	}
	return w.optionReferences(ctx, q, s, req.First, "", out)
}

// Product options follow entry fields, so existing entry cursors remain valid.
func (w Metaobjects) optionReferences(ctx context.Context, q *sqlc.Queries, s listScope, first int, seek string, out *CDReferencesResult) error {
	remaining := first - len(out.Nodes)
	p := sqlc.AdminOptionReferencePageParams{TargetID: s.TargetID, PageSize: int32(remaining + 1)}
	if seek != "" {
		parts := strings.Split(seek, ":")
		if len(parts) != 3 {
			return ErrInvalidEntry
		}
		p.AfterProduct, p.AfterOption = decimal(parts[1]), decimal(parts[2])
		if p.AfterProduct <= 0 || p.AfterOption <= 0 {
			return ErrInvalidEntry
		}
	}
	rows, err := q.AdminOptionReferencePage(ctx, p)
	if err != nil {
		return err
	}
	if len(rows) > remaining {
		out.PageInfo.HasNextPage = true
		rows = rows[:remaining]
	}
	for _, r := range rows {
		// For product sources the field is the option definition, not a custom data field.
		out.Nodes = append(out.Nodes, CDReferenceEdge{SourceKind: "product", SourceID: number(r.ProductID), FieldDefinitionID: number(r.OptionID), ContextID: "0", TargetKind: "metaobject", TargetID: number(s.TargetID)})
	}
	if len(rows) > 0 {
		last := rows[len(rows)-1]
		out.PageInfo.EndCursor = s.seekCursor(w.CursorRoot, fmt.Sprintf("product:%d:%d", last.ProductID, last.OptionID))
	}
	return nil
}
