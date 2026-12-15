package customdata

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

func insertFields(ctx context.Context, q *sqlc.Queries, store uuid.UUID, definition int64, fields []Field) error {
	if len(fields) == 0 {
		return nil
	}
	seen := map[string]bool{}
	hasTargets := false
	for _, f := range fields {
		if seen[f.Key] || !identifier.MatchString(f.Key) || f.Key == "system" || !validName(f.Name) {
			return ErrInvalidEntry
		}
		seen[f.Key] = true
		switch f.Type {
		case "", "single_line_text_field", "id":
			if f.List || len(f.Targets) != 0 {
				return ErrInvalidEntry
			}
		case "metaobject_reference", "mixed_reference":
			if f.Filterable || len(f.Targets) < 1 || len(f.Targets) > 16 || f.Type == "metaobject_reference" && len(f.Targets) != 1 {
				return ErrInvalidEntry
			}
			ids := map[int64]bool{}
			for _, id := range f.Targets {
				if id <= 0 || ids[id] {
					return ErrInvalidEntry
				}
				ids[id] = true
			}
			hasTargets = true
		default:
			return ErrInvalidEntry // No authority for native targets in this module.
		}
	}
	b, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if err := q.InsertMetaobjectFields(ctx, sqlc.InsertMetaobjectFieldsParams{DefinitionID: definition, Fields: b}); err != nil {
		return err
	}
	if !hasTargets {
		return nil
	}
	err = q.InsertCustomReferenceTargets(ctx, sqlc.InsertCustomReferenceTargetsParams{DefinitionID: definition, Fields: b})
	var fk *pgconn.PgError
	if errors.As(err, &fk) && fk.Code == "23503" {
		return ErrInvalidEntry
	}
	return err
}

// AddField only adds a new optional key. Changing the type/index of populated
// fields would need a validated rebuild generation and is not accepted here.
func (w Metaobjects) AddField(ctx context.Context, store uuid.UUID, key string, d Version, f Field) (Version, error) {
	if d.ID <= 0 || d.Revision <= 0 || f.Required {
		return Version{}, ErrInvalidEntry
	}
	return w.command(ctx, store, "field.add", key, struct {
		Definition Version
		Field      Field
	}{d, f}, func(_ pgx.Tx, q *sqlc.Queries) (Version, error) {
		next, err := q.AdvanceMetaobjectDefinition(ctx, sqlc.AdvanceMetaobjectDefinitionParams{ID: d.ID, Revision: d.Revision})
		if errors.Is(err, pgx.ErrNoRows) {
			return Version{}, ErrEditConflict
		}
		if err != nil {
			return Version{}, err
		}
		return Version(next), insertFields(ctx, q, store, d.ID, []Field{f})
	})
}

type referenceEdge struct {
	Key      string `json:"key"`
	Position int    `json:"pos"`
	ID       int64  `json:"id"`
}
type entryPatch struct {
	body    []byte
	changed []string
	edges   []referenceEdge
}

func patchDocument(values map[string]any, rules []sqlc.MetaobjectFieldRulesRow, in EntryInput, status string) (entryPatch, error) {
	var patch entryPatch
	byKey := map[string]sqlc.MetaobjectFieldRulesRow{}
	for _, r := range rules {
		byKey[r.Key] = r
	}
	changed := map[string]bool{}
	for k, v := range in.Set {
		r := byKey[k]
		if r.ValueType != "single_line_text_field" && r.ValueType != "id" || r.IsList {
			return patch, ErrInvalidEntry
		}
		values[k] = v
		changed[k] = true
	}
	for k, ids := range in.References {
		r := byKey[k]
		if changed[k] || r.ValueType != "metaobject_reference" && r.ValueType != "mixed_reference" || !r.IsList && len(ids) != 1 || len(ids) > 100 {
			return patch, ErrInvalidEntry
		}
		refs := make([]any, 0, len(ids))
		seen := map[int64]bool{}
		for _, id := range ids {
			if id <= 0 || seen[id] {
				return patch, ErrInvalidEntry
			}
			seen[id] = true
			refs = append(refs, map[string]any{"kind": "metaobject", "id": strconv.FormatInt(id, 10)})
		}
		if r.IsList {
			values[k] = refs
		} else {
			// The existing edge already binds this canonical value to a valid
			// target. Rebuilding it would invalidate an unchanged public graph.
			if reflect.DeepEqual(values[k], refs[0]) {
				continue
			}
			values[k] = refs[0]
		}
		for pos, id := range ids {
			patch.edges = append(patch.edges, referenceEdge{k, pos, id})
		}
		changed[k] = true
	}
	for _, k := range in.Unset {
		_, setReference := in.References[k]
		if _, known := byKey[k]; !known || changed[k] || setReference {
			return patch, ErrInvalidEntry
		}
		changed[k] = true
		delete(values, k)
	}
	for k := range changed {
		patch.changed = append(patch.changed, k)
	}
	for k, v := range values {
		switch r := byKey[k]; r.ValueType {
		case "single_line_text_field", "id":
			s, ok := v.(string)
			if !ok || r.IsList || !utf8.ValidString(s) || strings.ContainsAny(s, "\r\n\x00") || utf8.RuneCountInString(s) > 255 {
				return patch, ErrInvalidEntry
			}
		case "metaobject_reference", "mixed_reference":
			// New values were encoded above; unchanged values must still have the declared shape.
			refs := []any{v}
			if r.IsList {
				list, ok := v.([]any)
				if !ok || len(list) > 100 {
					return patch, ErrInvalidEntry
				}
				refs = list
			}
			seen := map[int64]bool{}
			for _, ref := range refs {
				obj, ok := ref.(map[string]any)
				text, _ := obj["id"].(string)
				id, err := strconv.ParseInt(text, 10, 64)
				if !ok || len(obj) != 2 || obj["kind"] != "metaobject" || err != nil || id <= 0 || strconv.FormatInt(id, 10) != text || seen[id] {
					return patch, ErrInvalidEntry
				}
				seen[id] = true
			}
		default:
			return patch, ErrInvalidEntry
		}
	}
	for _, r := range rules {
		if status == "active" && r.Required && values[r.Key] == nil {
			return patch, ErrInvalidEntry
		}
	}
	b, err := json.Marshal(values)
	if len(b) > 256<<10 {
		return patch, ErrInvalidEntry
	}
	patch.body = b
	return patch, err
}

func (p entryPatch) index(ctx context.Context, q *sqlc.Queries, store uuid.UUID, definition, entry int64, updating bool) error {
	if len(p.changed) == 0 {
		return nil
	}
	if updating {
		keys := sqlc.ClearMetaobjectEdgesParams{DefinitionID: definition, EntryID: entry, Changed: p.changed}
		if err := q.ClearMetaobjectEdges(ctx, keys); err != nil {
			return err
		}
		if err := q.ClearMetaobjectTextIndex(ctx, sqlc.ClearMetaobjectTextIndexParams(keys)); err != nil {
			return err
		}
	}
	if len(p.edges) > 0 {
		b, err := json.Marshal(p.edges)
		if err != nil {
			return err
		}
		n, err := q.SetMetaobjectEdges(ctx, sqlc.SetMetaobjectEdgesParams{DefinitionID: definition, EntryID: entry, Edges: b})
		if err != nil {
			return err
		}
		if n != int64(len(p.edges)) {
			return ErrInvalidEntry
		}
	}
	return q.SetMetaobjectTextIndex(ctx, sqlc.SetMetaobjectTextIndexParams{DefinitionID: definition, EntryID: entry, Changed: p.changed, ValuesJson: p.body})
}

// FilterIDs seeks the next bounded management page. The caller supplies the
// authenticated store; after is an internal position, not a public wire cursor.
func (w Metaobjects) FilterIDs(ctx context.Context, store uuid.UUID, definition int64, key, value string, after int64, first int) ([]int64, error) {
	if after < 0 || first < 1 || first > 50 {
		return nil, ErrInvalidEntry
	}
	q := sqlc.New(w.DB)
	f, err := q.IndexedMetaobjectField(ctx, sqlc.IndexedMetaobjectFieldParams{DefinitionID: definition, Key: key})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrInvalidEntry
	}
	if err != nil {
		return nil, err
	}
	return q.FilterMetaobjectIDs(ctx, sqlc.FilterMetaobjectIDsParams{DefinitionID: definition, FieldID: f, Value: value, EntryID: after, Limit: int32(first)})
}

func (w Metaobjects) DeleteEntry(ctx context.Context, store uuid.UUID, key string, definition, entry Version) (Version, error) {
	if w.Usage == nil {
		return Version{}, errors.New("custom data admission not configured")
	}
	return w.command(ctx, store, "entry.delete", key, []Version{definition, entry}, func(tx pgx.Tx, q *sqlc.Queries) (Version, error) {
		if w.wire != nil {
			id, err := q.EntryDefinitionID(ctx, entry.ID)
			if err != nil {
				return Version{}, err
			}
			definition.ID = id
		}
		d, err := q.LockMetaobjectDefinition(ctx, definition.ID)
		if err != nil {
			return Version{}, err
		}
		if w.wire == nil && d != definition.Revision {
			return Version{}, ErrEditConflict
		}
		e, err := q.LockMetaobjectEntry(ctx, sqlc.LockMetaobjectEntryParams{DefinitionID: definition.ID, ID: entry.ID})
		if err != nil {
			return Version{}, err
		}
		if e.Revision != entry.Revision {
			return Version{}, ErrEditConflict
		}
		used, err := q.HasIncomingMetaobjectEdges(ctx, entry.ID)
		if err != nil {
			return Version{}, err
		}
		if used {
			return Version{}, ErrReferenceInUse
		}
		var doc map[string]any
		if err := json.Unmarshal(e.ValuesJson, &doc); err != nil {
			return Version{}, err
		}
		canonical, err := json.Marshal(doc)
		if err != nil {
			return Version{}, err
		}
		if err := w.Usage(ctx, tx, -1, -int64(len(canonical))); err != nil {
			return Version{}, err
		}
		scope := entry.ID
		if err := q.DropMetaobjectEdges(ctx, scope); err != nil {
			return Version{}, err
		}
		if err := q.DropMetaobjectTextIndex(ctx, scope); err != nil {
			return Version{}, err
		}
		v, err := q.TombstoneMetaobjectEntry(ctx, sqlc.TombstoneMetaobjectEntryParams{ID: entry.ID, Revision: entry.Revision})
		return Version(v), err
	})
}
