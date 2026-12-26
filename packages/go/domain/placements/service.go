package placements

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"regexp"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/domain/placements/internal/placementdb"
	"tabcommerce.io/platform/externalapp"
)

type Service struct {
	db           *pgxpool.Pool
	themeChanged func(context.Context, pgx.Tx, uuid.UUID, uuid.UUID) error
	development  bool
}

func New(db *pgxpool.Pool, development bool) *Service {
	return &Service{db: db, development: development}
}

// WithThemeChange binds the theme library's revision writer to the same transaction.
func (s *Service) WithThemeChange(record func(context.Context, pgx.Tx, uuid.UUID, uuid.UUID) error) *Service {
	s.themeChanged = record
	return s
}

func authorize(ctx context.Context, q *placementdb.Queries, owner uuid.UUID, slot string) error {
	_, err := q.CheckOwner(ctx, owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrOwner
	}
	if err != nil || slot == "" || slot == "checkout" {
		return err
	}
	id, err := uuid.Parse(slot)
	if err != nil || id.String() != slot {
		return ErrInvalid
	}
	_, err = q.CheckTheme(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

func state(ctx context.Context, q *placementdb.Queries, owner uuid.UUID, slot string) (PlacementState, placementdb.ReadStateRow, error) {
	var current PlacementState
	var row placementdb.ReadStateRow
	if slot == "" {
		return current, row, ErrInvalid
	}
	if err := authorize(ctx, q, owner, slot); err != nil {
		return current, row, err
	}
	row, err := q.ReadState(ctx, slot)
	if errors.Is(err, pgx.ErrNoRows) {
		row.Draft = []byte("[]")
		row.Published = []byte("[]")
	} else if err != nil {
		return current, row, err
	}
	current.Revision = row.Revision
	current.CanRollback = row.Previous != nil
	if err = json.Unmarshal(row.Draft, &current.Draft); err == nil {
		err = json.Unmarshal(row.Published, &current.Published)
	}
	return current, row, err
}

func (s *Service) Get(ctx context.Context, owner uuid.UUID, slot string) (PlacementState, error) {
	current, _, err := state(ctx, placementdb.New(s.db), owner, slot)
	return current, err
}

func (s *Service) validate(ctx context.Context, q *placementdb.Queries, slot string, draft []AppPlacement) (map[uuid.UUID]externalapp.Release, error) {
	if len(draft) > 32 {
		return nil, ErrInvalid
	}
	ids := make([]uuid.UUID, 0, len(draft))
	for _, p := range draft {
		ids = append(ids, p.InstallationID)
	}
	rows, err := q.ListInstallations(ctx, placementdb.ListInstallationsParams{Ids: ids})
	if err != nil {
		return nil, err
	}
	releases := make(map[uuid.UUID]externalapp.Release, len(rows))
	for _, row := range rows {
		if r, ok := s.release(row.ClientID, row.Release); ok {
			releases[row.ID] = r
		}
	}
	seen := map[string]bool{}
	for _, p := range draft {
		if seen[p.ID] || !p.valid(slot == "checkout", releases[p.InstallationID]) {
			return nil, ErrInvalid
		}
		seen[p.ID] = true
	}
	return releases, nil
}

func (s *Service) Preview(ctx context.Context, owner uuid.UUID, slot string, in PlacementPreview) ([]PlacementPreviewItem, error) {
	q := placementdb.New(s.db)
	current, _, err := state(ctx, q, owner, slot)
	if err != nil {
		return nil, err
	}
	if !validTarget(in.Target, in.Template) || (slot == "checkout") != checkoutTarget(in.Target) {
		return nil, ErrInvalid
	}
	if in.Draft == nil {
		in.Draft = current.Draft
	}
	releases, err := s.validate(ctx, q, slot, in.Draft)
	if err != nil {
		return nil, err
	}
	out := []PlacementPreviewItem{}
	for _, p := range in.Draft {
		if p.Disabled || p.Target != in.Target || p.Template != in.Template {
			continue
		}
		item := PlacementPreviewItem{AppPlacement: p}
		if slot == "checkout" {
			item.Text = releases[p.InstallationID].Files[p.Path]
		}
		out = append(out, item)
	}
	return out, nil
}

var requestKey = regexp.MustCompile(`^[!-~]{1,128}$`)

func (s *Service) Update(ctx context.Context, owner uuid.UUID, slot string, c PlacementCommand) (PlacementState, error) {
	var empty PlacementState
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return empty, err
	}
	defer tx.Rollback(ctx)
	q := placementdb.New(tx)
	current, row, err := state(ctx, q, owner, slot)
	if err != nil {
		return empty, err
	}
	if !requestKey.MatchString(c.IdempotencyKey) || (c.Action == "save") != (c.Draft != nil) {
		return empty, ErrInvalid
	}
	raw, err := json.Marshal(c)
	if err != nil || len(raw) > 64<<10 {
		return empty, ErrInvalid
	}
	digest := sha256.Sum256(raw)
	if row.RequestKey == c.IdempotencyKey {
		if bytes.Equal(row.RequestDigest, digest[:]) {
			return current, nil
		}
		return empty, ErrConflict
	}
	if current.Revision != c.ExpectedRevision {
		return empty, ErrConflict
	}
	before, err := json.Marshal(current.Published)
	if err != nil {
		return empty, err
	}
	switch c.Action {
	case "save":
		current.Draft = c.Draft
	case "publish":
		row.Previous = row.Published
		current.Published = current.Draft
	case "rollback":
		if row.Previous == nil {
			return empty, ErrConflict
		}
		current.Draft = nil
		if err = json.Unmarshal(row.Previous, &current.Draft); err != nil {
			return empty, err
		}
		current.Published = current.Draft
		row.Previous = nil
	default:
		return empty, ErrInvalid
	}
	if _, err = s.validate(ctx, q, slot, current.Draft); err != nil {
		return empty, err
	}
	current.Revision++
	current.CanRollback = row.Previous != nil
	draft, err := json.Marshal(current.Draft)
	if err != nil {
		return empty, err
	}
	published, err := json.Marshal(current.Published)
	if err != nil {
		return empty, err
	}
	n, err := q.SaveState(ctx, placementdb.SaveStateParams{Slot: slot, Draft: draft, Published: published, Previous: row.Previous, RequestKey: c.IdempotencyKey, RequestDigest: digest[:], ExpectedRevision: c.ExpectedRevision})
	if err != nil {
		return empty, err
	}
	if n != 1 {
		return empty, ErrConflict
	}
	if slot != "checkout" && s.themeChanged != nil && !bytes.Equal(before, published) {
		if err = s.themeChanged(ctx, tx, owner, uuid.MustParse(slot)); err != nil {
			return empty, err
		}
	}
	if err = q.AuditChange(ctx, placementdb.AuditChangeParams{Actor: owner, Action: "app_placements." + c.Action, Slot: slot, Revision: current.Revision}); err != nil {
		return empty, err
	}
	if err = tx.Commit(ctx); err != nil {
		return empty, err
	}
	return current, nil
}
