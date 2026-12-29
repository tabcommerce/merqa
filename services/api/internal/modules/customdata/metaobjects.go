package customdata

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"maps"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"tabcommerce.io/api/internal/persistence/postgres"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

var (
	ErrEditConflict   = errors.New("custom data version or command conflict")
	ErrInvalidEntry   = errors.New("invalid custom data input")
	ErrReferenceInUse = errors.New("metaobject is referenced")
	identifier        = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	handlePattern     = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,99}$`)
	commandKey        = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,100}$`)
)

// Metaobjects is the PG-backed writer. Store is supplied by the authenticated
// caller. Usage is the transaction-local extension-data admission. CursorRoot
// keys list cursors and the customer edit token.
type Metaobjects struct {
	VAT VATChecker
	DB  interface {
		postgres.DB
		BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error)
	}
	Usage                UsageAdmission
	ProductFieldsChanged ProductFieldHook
	CursorRoot           string
	canAssignCatalogs    bool
	wire                 *wireCommand // per-call copy, never shared between callers
}

type UsageAdmission func(context.Context, pgx.Tx, int64, int64) error

type Field struct {
	Key, Name        string
	Public, Required bool
	Type             string  `json:",omitempty"`
	List             bool    `json:",omitempty"`
	Filterable       bool    `json:",omitempty"`
	Targets          []int64 `json:",omitempty"`
}

type DefinitionInput struct {
	Type, Name, StorefrontAccess string
	Fields                       []Field
}

type EntryInput struct {
	ID, ExpectedRevision, DefinitionID, DefinitionRevision int64
	Handle, Status                                         string
	Set                                                    map[string]string
	Unset                                                  []string
	References                                             map[string][]int64 `json:",omitempty"`
	Operations                                             []CDOperation      `json:",omitempty"`
}

type Version struct{ ID, Revision int64 }

func (w Metaobjects) command(ctx context.Context, store uuid.UUID, op, key string, in any, write func(pgx.Tx, *sqlc.Queries) (Version, error)) (Version, error) {
	if store == uuid.Nil || !commandKey.MatchString(key) {
		return Version{}, ErrInvalidEntry
	}
	if w.wire != nil {
		in = w.wire.payload
	}
	encoded, err := json.Marshal(in)
	if err != nil {
		return Version{}, err
	}
	if len(encoded) > 256<<10 {
		return Version{}, ErrInvalidEntry
	}
	digest := sha256.Sum256(encoded)
	var result Version
	err = pgx.BeginFunc(ctx, w.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		// A command that ends in ProductFieldsChanged needs the catalog lock. It takes it here, before the
		// graph lock: a catalog write that deletes a product or a variant holds the catalog lock when the
		// delete trigger asks for the graph lock (commerce.delete_owner_metafields), and the two orders
		// together would deadlock.
		if op == "field.delete" || w.wire != nil && w.wire.catalog {
			if err := q.LockNativeCatalogWrites(ctx); err != nil {
				return err
			}
		}
		// Privacy erasure must take the same store graph lock before deleting customer
		// documents and their metafields.patch receipts. Acquire it before any
		// receipt claim (including replay), document write, quota or pruning.
		// This also fences target validation/edge insertion against tombstones.
		if err := q.LockCustomDataGraph(ctx); err != nil {
			return err
		}
		if op == "metafields.patch" && w.wire.customer > 0 {
			// A receipt is replayed only while its customer exists, like the document itself.
			owner := nativeID{"customer", number(w.wire.customer)}
			known, err := knownNative(ctx, q, []nativeID{owner})
			if err != nil {
				return err
			}
			if _, ok := known[owner]; !ok {
				return pgx.ErrNoRows
			}
		}
		claimed, err := q.ClaimCustomDataCommand(ctx, sqlc.ClaimCustomDataCommandParams{Operation: op, IdempotencyKey: key, RequestDigest: digest[:]})
		if err != nil {
			return err
		}
		if claimed == 0 {
			r, err := q.ReadCustomDataResult(ctx, sqlc.ReadCustomDataResultParams{Operation: op, IdempotencyKey: key})
			if err != nil {
				return err
			}
			// Erasure clears the result and request digest but reserves the key.
			if op == "metafields.patch" && r.ResultID == 0 || !bytes.Equal(r.RequestDigest, digest[:]) {
				return ErrEditConflict
			}
			result = Version{r.ResultID, r.ResultRevision}
			if w.wire != nil {
				// Replay the write identity, never a saved copy of contacts that
				// might since have been removed or erased.
				if w.wire.readOp == "companies/get" {
					return readResource(ctx, q, store, w.wire.readOp, result, w.wire.out)
				}
				return json.Unmarshal(r.ResultJson, w.wire.out)
			}
			return nil
		}
		if w.wire != nil {
			schema, err := q.CustomSchemaRevision(ctx)
			if err != nil {
				return err
			}
			if schema != w.wire.schema {
				return ErrSchemaConflict
			}
		}
		result, err = write(tx, q)
		if err != nil {
			return err
		}
		var response []byte
		if w.wire != nil {
			if w.wire.readOp != "" {
				if err := readResource(ctx, q, store, w.wire.readOp, result, w.wire.out); err != nil {
					return err
				}
			}
			saved := w.wire.out
			if w.wire.readOp == "companies/get" {
				saved = struct{}{}
			}
			if doc, ok := saved.(*CDMetafieldsGetResult); ok {
				snapshot := *doc
				snapshot.Values = maps.Clone(doc.Values)
				for ns := range snapshot.Values {
					if strings.HasPrefix(ns, "app_") {
						delete(snapshot.Values, ns)
					}
				}
				saved = snapshot
			}
			response, err = json.Marshal(saved)
			if err != nil {
				return err
			}
		}
		if err := q.FinishCustomDataCommand(ctx, sqlc.FinishCustomDataCommandParams{Operation: op, IdempotencyKey: key, ResultID: result.ID, ResultRevision: result.Revision, ResultJson: response}); err != nil {
			return err
		}
		return q.PruneCustomDataCommands(ctx)
	})
	if err != nil {
		var constraint *pgconn.PgError
		if errors.As(err, &constraint) && constraint.Code == "23505" {
			return Version{}, ErrEditConflict
		}
		return Version{}, err
	}
	return result, nil
}

func validName(name string) bool {
	return strings.TrimSpace(name) != "" && !strings.ContainsRune(name, 0) && utf8.ValidString(name) && utf8.RuneCountInString(name) <= 160
}

func (w Metaobjects) CreateDefinition(ctx context.Context, store uuid.UUID, key string, in DefinitionInput) (Version, error) {
	if !identifier.MatchString(in.Type) || !validName(in.Name) || len(in.Fields) > 100 || in.StorefrontAccess != "none" && in.StorefrontAccess != "public_read" {
		return Version{}, ErrInvalidEntry
	}
	return w.command(ctx, store, "definition.create", key, in, func(_ pgx.Tx, q *sqlc.Queries) (Version, error) {
		r, err := q.CreateMetaobjectDefinition(ctx, sqlc.CreateMetaobjectDefinitionParams{Type: in.Type, Name: in.Name, StorefrontAccess: in.StorefrontAccess})
		if err != nil {
			return Version{}, err
		}
		return Version(r), insertFields(ctx, q, store, r.ID, in.Fields)
	})
}

func (w Metaobjects) SaveEntry(ctx context.Context, store uuid.UUID, key string, in EntryInput) (Version, error) {
	if (in.ID == 0 || w.wire == nil) && in.DefinitionID <= 0 || w.wire == nil && in.DefinitionRevision <= 0 || in.ID < 0 || in.ExpectedRevision < 0 || (in.ID == 0) != (in.ExpectedRevision == 0) ||
		(in.ID == 0 || in.Handle != "") && !handlePattern.MatchString(in.Handle) ||
		in.Status != "" && in.Status != "draft" && in.Status != "active" || len(in.Set)+len(in.Unset)+len(in.References) > 100 {
		return Version{}, ErrInvalidEntry
	}
	if w.Usage == nil {
		return Version{}, errors.New("custom data admission not configured")
	}
	op := "entry.patch"
	if in.ID == 0 {
		op = "entry.create"
	}
	return w.command(ctx, store, op, key, in, func(tx pgx.Tx, q *sqlc.Queries) (Version, error) {
		if w.wire != nil && in.ID != 0 {
			d, err := q.EntryDefinitionID(ctx, in.ID)
			if err != nil {
				return Version{}, err
			}
			in.DefinitionID = d
		}
		rev, err := q.LockMetaobjectDefinition(ctx, in.DefinitionID)
		if err != nil {
			return Version{}, err
		}
		if w.wire == nil && rev != in.DefinitionRevision {
			return Version{}, ErrEditConflict
		}
		values := map[string]any{}
		handle, status := in.Handle, in.Status
		var oldBytes, rowDelta int64
		if in.ID != 0 {
			e, err := q.LockMetaobjectEntry(ctx, sqlc.LockMetaobjectEntryParams{DefinitionID: in.DefinitionID, ID: in.ID})
			if err != nil {
				return Version{}, err
			}
			if e.Revision != in.ExpectedRevision {
				return Version{}, ErrEditConflict
			}
			if handle == "" {
				handle = e.Handle
			}
			if status == "" {
				status = e.Status
			}
			if err := json.Unmarshal(e.ValuesJson, &values); err != nil {
				return Version{}, err
			}
			canonical, err := json.Marshal(values)
			if err != nil {
				return Version{}, err
			}
			oldBytes = int64(len(canonical))
		} else {
			rowDelta = 1
			if status == "" {
				status = "draft"
			}
		}
		rules, err := q.MetaobjectFieldRules(ctx, in.DefinitionID)
		if err != nil {
			return Version{}, err
		}
		if err := decodeOperations(&in, rules); err != nil {
			return Version{}, err
		}
		patch, err := patchDocument(values, rules, in, status)
		if err != nil {
			return Version{}, err
		}
		if err := w.Usage(ctx, tx, rowDelta, int64(len(patch.body))-oldBytes); err != nil {
			return Version{}, err
		}
		var v Version
		if in.ID == 0 {
			r, err := q.CreateMetaobjectEntry(ctx, sqlc.CreateMetaobjectEntryParams{DefinitionID: in.DefinitionID, Handle: handle, Status: status, ValuesJson: patch.body})
			if err != nil {
				return Version{}, err
			}
			v = Version(r)
		} else {
			r, err := q.UpdateMetaobjectEntry(ctx, sqlc.UpdateMetaobjectEntryParams{ID: in.ID, Revision: in.ExpectedRevision, Status: status, Handle: handle, ValuesJson: patch.body})
			if err != nil {
				return Version{}, err
			}
			v = Version(r)
		}
		return v, patch.index(ctx, q, store, in.DefinitionID, v.ID, in.ID != 0)
	})
}
