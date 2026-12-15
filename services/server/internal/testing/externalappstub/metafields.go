package externalappstub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
)

// noteKey is the one field the sample defines, on each kind of resource the owner lets it read.
const noteKey = "note"

// noteOwners are the kinds of resource an app can keep fields on, and the scope each one needs.
var noteOwners = []struct{ kind, scope string }{
	{"shop", ""}, {"product", "products.read"}, {"variant", "products.read"}, {"order", "orders.read"}, {"customer", "customers.read"},
}

// ErrNoteChanged means somebody else, usually the store's owner, changed the note in the meantime.
var ErrNoteChanged = errors.New("the note was changed in the store in the meantime; nothing was saved")

// snippet: metafields
type field struct {
	OwnerType        string `json:"owner_type"`
	Key              string `json:"key"`
	Revision         int64  `json:"revision"`
	Name             string `json:"name"`
	ValueType        string `json:"value_type"`
	IsList           bool   `json:"is_list"`
	MerchantEditable bool   `json:"merchant_editable"`
}

type fieldValues struct {
	Revision int64                      `json:"revision"`
	Values   map[string]json.RawMessage `json:"values"`
}

// define creates the app's field on a kind of resource. The field may be there already, also after the
// app was uninstalled and installed again, so it looks first.
func (a *App) define(ctx context.Context, s *store, owner string) error {
	var fields []field
	if _, err := a.call(ctx, s, http.MethodGet, "/app-metafields/definitions", nil, &fields); err != nil {
		return err
	}
	if slices.ContainsFunc(fields, func(f field) bool { return f.OwnerType == owner && f.Key == noteKey }) {
		return nil
	}
	_, err := a.call(ctx, s, http.MethodPut, "/app-metafields/definitions/"+owner+"/"+noteKey, map[string]any{
		"expected_revision": 0, "name": "Note", "value_type": "single_line_text_field", "is_list": false, "merchant_editable": true,
	}, nil)
	return err
}

// readNote returns the note on a resource, and the revision a change to it has to name. A resource
// without any fields has revision 0.
func (a *App) readNote(ctx context.Context, s *store, owner string, id int64) (note string, revision int64, err error) {
	var doc fieldValues
	if _, err = a.call(ctx, s, http.MethodGet, fmt.Sprintf("/app-metafields/%s/%d", owner, id), nil, &doc); err != nil {
		return "", 0, err
	}
	if raw, ok := doc.Values[noteKey]; ok {
		err = json.Unmarshal(raw, &note)
	}
	return note, doc.Revision, err
}

// writeNote replaces seen, the note the person was looking at. The revision covers every field on the
// resource, the owner's and other apps' too. So a 409 says only that something changed: read again, and
// write again only if the note itself is still the one the person saw.
func (a *App) writeNote(ctx context.Context, s *store, owner string, id int64, seen, note string) error {
	if err := a.define(ctx, s, owner); err != nil {
		return err
	}
	change := map[string]any{"op": "set", "key": noteKey, "value": note}
	if note == "" {
		change = map[string]any{"op": "unset", "key": noteKey}
	}
	for range 3 {
		current, revision, err := a.readNote(ctx, s, owner, id)
		if err != nil {
			return err
		}
		if current != seen {
			return ErrNoteChanged
		}
		status, err := a.call(ctx, s, http.MethodPatch, fmt.Sprintf("/app-metafields/%s/%d", owner, id), map[string]any{
			"expected_revision": revision, "operations": []any{change},
		}, nil)
		if status != http.StatusConflict {
			return err
		}
	}
	return errors.New("the resource keeps changing; try again later")
}

// endsnippet

// Note reads the app's note on one of the store's resources. The shop itself has ID 0.
func (a *App) Note(ctx context.Context, id, owner string, resource int64) (string, error) {
	s := a.find(id)
	if s == nil {
		return "", errors.New("unknown store")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	note, _, err := a.readNote(ctx, s, owner, resource)
	return note, err
}

// SaveNote replaces the note seen with note, and removes it when note is empty.
func (a *App) SaveNote(ctx context.Context, id, owner string, resource int64, seen, note string) error {
	s := a.find(id)
	if s == nil {
		return errors.New("unknown store")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return a.writeNote(ctx, s, owner, resource, seen, note)
}
