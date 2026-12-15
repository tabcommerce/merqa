package customers

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"tabcommerce.io/domain/platformevents"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

const (
	// MaxTagLength is in characters.
	MaxTagLength = 40
	// MaxTags is how many tags one customer carries.
	MaxTags = 50
)

// NormalizeTags turns tags as typed into the keys a customer stores: trimmed, lower-cased, without blanks
// or repeats, in first-seen order. A tag is its own key: "VIP" and " vip " are the tag "vip". The table's
// constraint (customers_tags_check) holds every writer to the same form.
func NormalizeTags(tags []string) ([]string, error) {
	out := make([]string, 0, len(tags))
	for _, raw := range tags {
		tag := strings.ToLower(strings.TrimSpace(raw))
		// Lower-casing can leave a space at an end (a trimmed-away mark aside, none known); trim again so
		// the stored key never starts or ends with one.
		tag = strings.TrimSpace(tag)
		if tag == "" || slices.Contains(out, tag) {
			continue
		}
		if utf8.RuneCountInString(tag) > MaxTagLength {
			return nil, ErrTagTooLong
		}
		out = append(out, tag)
	}
	if len(out) > MaxTags {
		return nil, ErrTooManyTags
	}
	return out, nil
}

// customerState is what a write knows about one selected email under the store's customer lock.
type customerState struct {
	email     string
	id        int64
	version   string
	tags      []string
	hasOrders bool
	first     string
	last      string
	phone     string
}

// exists: the email names a customer (a customer row, or a guest with an order).
func (c customerState) exists() bool { return c.id > 0 || c.hasOrders }

// annotation is the note and tags one customer ends up with.
type annotation struct {
	tags    []string
	note    string
	setNote bool
}

// write applies decide to each selected email in one transaction, under the lock Storefront creates
// customers under, and reports each email's outcome. decide returns nil to leave the customer alone. A
// guest who is annotated gets a customer row.
func (s *Service) write(ctx context.Context, store uuid.UUID, emails []string, decide func(customerState) (*annotation, string), report func(email, status string)) error {
	type change struct {
		ID      int64    `json:"id"`
		Tags    []string `json:"tags"`
		Note    string   `json:"note"`
		SetNote bool     `json:"set_note"`
	}
	type created struct {
		Email     string   `json:"email"`
		FirstName string   `json:"first_name"`
		LastName  string   `json:"last_name"`
		Phone     string   `json:"phone"`
		Note      string   `json:"note"`
		Tags      []string `json:"tags"`
	}
	outcomes := map[string]string{}
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		clear(outcomes)
		q := sqlc.New(tx)
		if err := q.LockNativeCustomers(ctx); err != nil {
			return err
		}
		rows, err := q.LockNativeCustomerStates(ctx, emails)
		if err != nil {
			return err
		}
		changes, creations := []change{}, []created{}
		for _, r := range rows {
			state := customerState{email: r.Email, id: r.CustomerID, version: version(store, r.Email, r.Version), hasOrders: r.HasOrders, first: r.FirstName, last: r.LastName, phone: r.Phone}
			if err := json.Unmarshal(r.Tags, &state.tags); err != nil {
				return err
			}
			next, status := decide(state)
			outcomes[r.Email] = status
			switch {
			case next == nil:
			case state.id > 0:
				changes = append(changes, change{ID: state.id, Tags: next.tags, Note: next.note, SetNote: next.setNote})
			default:
				creations = append(creations, created{Email: state.email, FirstName: state.first, LastName: state.last, Phone: state.phone, Note: next.note, Tags: next.tags})
			}
		}
		if len(changes) > 0 {
			raw, err := json.Marshal(changes)
			if err != nil {
				return err
			}
			if _, err := q.AnnotateNativeCustomers(ctx, raw); err != nil {
				return tagError(err)
			}
		}
		ids := make([]int64, 0, len(changes))
		for _, c := range changes {
			ids = append(ids, c.ID)
		}
		if err := platformevents.PublishCustomers(ctx, tx, store, "customer.updated", s.deps.CustomerHook, ids...); err != nil {
			return err
		}
		if len(creations) > 0 {
			raw, err := json.Marshal(creations)
			if err != nil {
				return err
			}
			ids, err := q.CreateAnnotatedNativeCustomers(ctx, raw)
			if err != nil {
				return tagError(err)
			}
			return platformevents.PublishCustomers(ctx, tx, store, "customer.created", s.deps.CustomerHook, ids...)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, email := range emails {
		status, ok := outcomes[strings.ToLower(strings.TrimSpace(email))]
		if !ok {
			status = "not_found"
		}
		report(email, status)
	}
	return nil
}

// tagError: the table refused tags the normalizer let through (a character the database folds differently).
func tagError(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23514" && pg.ConstraintName == "customers_tags_check" {
		return ErrTagTooLong
	}
	if EmailTaken(err) {
		return ErrEmailTaken
	}
	return err
}
