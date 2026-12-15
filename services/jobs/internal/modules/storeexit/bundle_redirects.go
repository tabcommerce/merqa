package storeexit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/domain/storefront/redirectpath"
	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
)

type exitRedirect struct {
	ID         string `json:"id"`
	Source     string `json:"source"`
	Target     string `json:"target"`
	Kind       string `json:"kind"`
	ResourceID string `json:"resource_id"`
}

// WriteRedirects archives every committed namespace, not just the currently connected source.
// The caller provides the consistent snapshot; redirect intent has no time-based expiry.
func WriteRedirects(ctx context.Context, q *sqlc.Queries, store uuid.UUID, _ time.Time, w io.Writer) (int64, error) {
	if store == uuid.Nil {
		return 0, ErrInvalidBundle
	}
	if _, err := io.WriteString(w, `{"version":1,"scopes":[`); err != nil {
		return 0, err
	}
	p := sqlc.ExitRedirectRecordsParams{}
	enc := json.NewEncoder(w)
	var count int64
	for {
		page, err := q.ExitRedirectRecords(ctx, p)
		if err != nil {
			return 0, err
		}
		if len(page) == 0 {
			break
		}
		for _, r := range page {
			if r.ID == 0 {
				if count > 0 {
					if _, err := io.WriteString(w, "]},"); err != nil {
						return 0, err
					}
				}
				if _, err := fmt.Fprintf(w, `{"source_id":"%s","revision":%d,"last_id":%d,"rows":[`, r.SourceID, r.Revision, r.LastID); err != nil {
					return 0, err
				}
			} else {
				if p.AfterID > 0 {
					if _, err := io.WriteString(w, ","); err != nil {
						return 0, err
					}
				}
				row := exitRedirect{strconv.FormatInt(r.ID, 10), r.Source, r.Target, r.Kind, strconv.FormatInt(r.ResourceID, 10)}
				if err := enc.Encode(row); err != nil {
					return 0, err
				}
			}
			count++
			p.AfterSource, p.AfterID = r.SourceID, r.ID
		}
	}
	if count > 0 {
		if _, err := io.WriteString(w, "]}"); err != nil {
			return 0, err
		}
	}
	_, err := io.WriteString(w, "]}\n")
	return count, err
}

// RestoreRedirects accepts a verified local member and transaction-scoped offline queries.
// The caller must roll back the transaction on any error, including a malformed tail.
func RestoreRedirects(ctx context.Context, q *exitrestore.Queries, store uuid.UUID, _ time.Time, r io.Reader, want int64) error {
	// Two 1024-byte paths, even if every byte were JSON-escaped, fit in 16 KiB.
	// Renew the input budget per header/row, never per archive: a malformed value
	// cannot make json.Decoder buffer the remaining volumes as one token.
	const recordBudget = 16 << 10
	check := checking(r)
	lines := newLineReader(r)
	window := &io.LimitedReader{R: lines, N: recordBudget}
	d := json.NewDecoder(window)
	d.UseNumber()
	// at locates the scope or row the decoder was about to read when it refused.
	var pos int64
	at := func(reason string) error { return rowError(lines.lineAt(pos), reason) }
	// Marking also lets the line reader drop what the decoder has consumed.
	mark := func() { pos = d.InputOffset(); lines.lineAt(pos) }
	take := func(want json.Token) bool { got, err := d.Token(); return err == nil && got == want }
	if store == uuid.Nil || want < 0 {
		return ErrInvalidBundle
	}
	if !take(json.Delim('{')) || !take("version") || !take(json.Number("1")) || !take("scopes") || !take(json.Delim('[')) {
		return at("the member does not open with the version 1 header")
	}
	if !check {
		pristine, err := q.ExitRedirectTargetPristine(ctx)
		if err != nil {
			return err
		}
		if !pristine {
			return &MemberError{Reason: "the destination already holds redirects"}
		}
	}
	var prev uuid.UUID
	for d.More() {
		window.N = recordBudget
		var source uuid.UUID
		var revision int64
		lastID := int64(-1) // JSON null must not default to a valid high-water mark.
		mark()
		if want == 0 {
			return at("the member holds more scopes and rows than the manifest states")
		}
		if !take(json.Delim('{')) || !take("source_id") || d.Decode(&source) != nil || bytes.Compare(source[:], prev[:]) <= 0 || !take("revision") || d.Decode(&revision) != nil || revision < 1 || !take("last_id") || d.Decode(&lastID) != nil || lastID < 0 || !take("rows") || !take(json.Delim('[')) {
			return at("the scope header is malformed or out of order")
		}
		if !check {
			if err := q.RestoreExitRedirectScope(ctx, exitrestore.RestoreExitRedirectScopeParams{SourceID: source, Revision: revision, LastID: lastID}); err != nil {
				return err
			}
		}
		prev = source
		want--
		var after int64
		for d.More() {
			batch := make([]exitRedirect, 0, 250)
			for len(batch) < cap(batch) && d.More() {
				window.N = recordBudget
				mark()
				if want == 0 {
					return at("the member holds more scopes and rows than the manifest states")
				}
				row, err := decodeExitRedirect(d)
				if err != nil {
					return at("the row is not a redirect record")
				}
				id, ok := row.validID()
				if !ok {
					return at("the redirect's path, target or kind is not in canonical form")
				}
				if id <= after || id > lastID {
					return at("the redirect's id is out of order or beyond its scope")
				}
				after = id
				batch = append(batch, row)
				want--
			}
			if check {
				continue
			}
			entries, err := json.Marshal(batch)
			if err != nil {
				return err
			}
			n, err := q.RestoreExitRedirectRows(ctx, exitrestore.RestoreExitRedirectRowsParams{SourceID: source, Entries: entries})
			if err != nil {
				return err
			}
			if n != int64(len(batch)) {
				return &MemberError{Reason: "the destination did not accept every redirect of a scope"}
			}
		}
		mark()
		if !take(json.Delim(']')) || !take(json.Delim('}')) {
			return at("the scope is not closed after its rows")
		}
		if after > 0 && !check {
			chain, err := q.ExitRedirectHasChain(ctx, source)
			if err != nil {
				return err
			}
			if chain {
				return &MemberError{Reason: "a redirect of a scope leads to another redirect"}
			}
		}
	}
	mark()
	if want != 0 {
		return at("the scopes end at another count than the manifest states")
	}
	if !take(json.Delim(']')) || !take(json.Delim('}')) {
		return at("the member is not closed after its scopes")
	}
	window.N = recordBudget
	mark()
	if _, err := d.Token(); err != io.EOF || window.N == 0 {
		return at("the member continues after its scopes")
	}
	return nil
}

// Require all five string fields exactly once (including an alias's empty target).
func decodeExitRedirect(d *json.Decoder) (exitRedirect, error) {
	var row exitRedirect
	fields := map[string]*string{"id": &row.ID, "source": &row.Source, "target": &row.Target, "kind": &row.Kind, "resource_id": &row.ResourceID}
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return row, ErrInvalidBundle
	}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return row, ErrInvalidBundle
		}
		name, ok := key.(string)
		if !ok || fields[name] == nil {
			return row, ErrInvalidBundle
		}
		value, err := d.Token()
		s, ok := value.(string)
		if err != nil || !ok {
			return row, ErrInvalidBundle
		}
		*fields[name] = s
		delete(fields, name)
	}
	if t, err := d.Token(); err != nil || t != json.Delim('}') || len(fields) != 0 {
		return row, ErrInvalidBundle
	}
	return row, nil
}

func (r exitRedirect) validID() (int64, bool) {
	id, err := strconv.ParseInt(r.ID, 10, 64)
	path, ok := redirectpath.Path(r.Source)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != r.ID || !ok || path != r.Source || path == "/" || path == "/collections/all" {
		return 0, false
	}
	switch r.Kind {
	case "manual":
		target, _, ok := redirectpath.Target(r.Target)
		return id, ok && target == r.Target && r.ResourceID == "0"
	case "page", "product", "post", "merqa_collection":
		resource, err := strconv.ParseInt(r.ResourceID, 10, 64)
		return id, err == nil && resource > 0 && strconv.FormatInt(resource, 10) == r.ResourceID && r.Target == ""
	}
	return 0, false
}
