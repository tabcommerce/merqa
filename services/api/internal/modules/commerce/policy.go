package commerce

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/content"
	"tabcommerce.io/api/internal/modules/content/command"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

type PolicyMutation struct {
	Version     string               `json:"expected_version" minLength:"1" maxLength:"100"`
	Key         string               `json:"idempotency_key" minLength:"16" maxLength:"100" pattern:"^[A-Za-z0-9_-]+$"`
	PageID      int64                `json:"page_id,omitempty" minimum:"1"`
	PageVersion string               `json:"page_version,omitempty" minLength:"1" maxLength:"64"`
	Entry       content.ContentInput `json:"entry"`
}

// SavePolicy serializes slot changes with all other commerce settings writes.
// The page, its assignment and the idempotency receipt commit together.
func (s *Service) SavePolicy(ctx context.Context, actor audit.Actor, policy string, in PolicyMutation) (content.ContentEntry, error) {
	var out content.ContentEntry
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		receipt := command.Receipt{Store: actor.StoreID, Operation: "admin.policy.save", Key: in.Key}
		replay, err := receipt.Claim(ctx, q, struct {
			Policy string
			PolicyMutation
		}{policy, in}, &out)
		if err != nil || replay {
			return err
		}
		if in.PageID < 0 || (in.PageID == 0) != (in.PageVersion == "") {
			return invalid("Include the current page ID and its version together.")
		}
		if err = q.InitNativeSettings(ctx); err != nil {
			return err
		}
		rev, err := q.LockNativeSettings(ctx)
		if err != nil {
			return err
		}
		current, err := settingsSnapshot(ctx, q, actor.StoreID, "policies")
		if err != nil {
			return err
		}
		if current.Version != in.Version {
			return &adminerr.ConflictError{}
		}
		field := policy + "_page"
		var selected string
		for _, f := range current.Fields {
			if f.ID == field {
				selected = f.Value
				break
			}
		}
		if selected == "" {
			return invalid("Choose a policy.")
		}
		if selected != strconv.FormatInt(in.PageID, 10) {
			// A missing page leaves its ID in settings. Only allow a new page
			// in that slot when the old one really has been deleted.
			if in.PageID != 0 {
				return &adminerr.ConflictError{}
			}
			prior, err := strconv.ParseInt(selected, 10, 64)
			if err != nil {
				return &adminerr.ConflictError{}
			}
			_, err = q.LockContentEntry(ctx, sqlc.LockContentEntryParams{Kind: "page", EntryID: prior})
			if err == nil {
				return &adminerr.ConflictError{}
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		out, err = content.WritePolicyPage(ctx, q, actor.StoreID, in.PageID, in.PageVersion, in.Entry)
		if err != nil {
			return err
		}
		if in.PageID == 0 {
			extra, err := json.Marshal(map[string]string{field: strconv.FormatInt(out.ID, 10)})
			if err != nil {
				return err
			}
			n, err := q.WriteNativeSettings(ctx, sqlc.WriteNativeSettingsParams{ExpectedVersion: rev, GroupName: "policies", Fields: []byte("{}"), Extras: extra})
			if err != nil {
				return err
			}
			if n != 1 {
				return &adminerr.ConflictError{}
			}
		}
		version, err := strconv.ParseInt(out.Version, 10, 64)
		if err != nil {
			return err
		}
		return receipt.Finish(ctx, q, out.ID, version, out)
	})
	s.deps.Record(ctx, actor, audit.Write{Action: "commerce.policies", ResourceType: "pages", ResourceID: adminerr.ID(out.ID), After: map[string]string{"policy": policy, "version": out.Version}}, err)
	if err != nil {
		return content.ContentEntry{}, err
	}
	return out, nil
}
