package reviews

import (
	"context"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
)

// These statements run only through the offline restore transaction, never the
// Jobs worker pool. Staging on disk keeps memory proportional to one review.
//
//go:embed offline/restore_stage.sql
var restoreReviewStage string

//go:embed offline/restore_apply.sql
var restoreReviewApply string

var reviewExitColumns = map[string][]string{
	"records":  strings.Fields("source_id id product_id parent_id purchase_binding import_key rating body title author author_email verified created_at status version merchant_reply"),
	"receipts": strings.Fields("source_id review_id operation_key fingerprint result"),

	"media": strings.Fields("source_id review_id id media_id content_type actual_bytes actual_sha256 approved_version"),
}

// RestoreExit inserts the verified v1 reviews member into an empty target.
// The caller verifies the archive (including historical store/source ownership),
// installs immutable media before opening tx, supplies a private immutable
// directory and a trusted target search_path, and rolls back on error. Restore
// the original store identity first. The caller reconciles the media.json shared
// allocation after restoring all domains; reviews never writes that ledger.
func RestoreExit(ctx context.Context, tx pgx.Tx, store uuid.UUID, verifiedLocalDir string) error {
	if tx == nil || store == uuid.Nil || verifiedLocalDir == "" {
		return errors.New("missing offline review restore scope")
	}
	root, err := os.OpenRoot(verifiedLocalDir)
	if err != nil {
		return err
	}
	defer root.Close()
	info, err := root.Lstat("reviews.json")
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("reviews.json is not a regular member")
	}
	f, err := root.Open("reviews.json")
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err = tx.Exec(ctx, restoreReviewStage); err != nil {
		return err
	}
	if _, err = exitrestore.New(tx).LockReviewRestoreIdentity(ctx, store); err != nil {
		return err
	}
	d := json.NewDecoder(f)
	d.UseNumber()
	if err = reviewExitToken(d, json.Delim('{')); err != nil {
		return err
	}
	seen := map[string]bool{}
	for d.More() {
		tok, err := d.Token()
		if err != nil {
			return err
		}
		name, ok := tok.(string)
		if !ok || seen[name] {
			return errors.New("duplicate or invalid reviews member field")
		}
		seen[name] = true
		switch name {
		case "version":
			err = reviewExitToken(d, json.Number("1"))
		case "store":
			err = reviewExitToken(d, store.String())
		default:
			cols, ok := reviewExitColumns[name]
			if !ok {
				return errors.New("unknown reviews member field")
			}
			err = copyReviewExitSection(ctx, tx, d, name, cols, store)
		}
		if err != nil {
			return fmt.Errorf("review exit %s: %w", name, err)
		}
	}
	if err = reviewExitToken(d, json.Delim('}')); err != nil {
		return err
	}
	if _, err = d.Token(); err != io.EOF || len(seen) != 2+len(reviewExitColumns) {
		return errors.New("incomplete or trailing reviews member")
	}
	_, err = tx.Exec(ctx, restoreReviewApply)
	return err
}

func copyReviewExitSection(ctx context.Context, tx pgx.Tx, d *json.Decoder, section string, cols []string, store uuid.UUID) error {
	if err := reviewExitToken(d, json.Delim('[')); err != nil {
		return err
	}
	next := pgx.CopyFromFunc(func() ([]any, error) {
		if !d.More() {
			return nil, nil
		}
		var row json.RawMessage
		if err := d.Decode(&row); err != nil {
			return nil, err
		}
		if err := checkReviewExitRow(section, cols, store, row); err != nil {
			return nil, err
		}
		return []any{section, []byte(row)}, nil
	})
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"pg_temp", "review_exit_rows"}, []string{"section", "payload"}, next); err != nil {
		return err
	}
	return reviewExitToken(d, json.Delim(']'))
}

func reviewExitToken(d *json.Decoder, want any) error {
	tok, err := d.Token()
	if err != nil {
		return err
	}
	if tok != want {
		return errors.New("invalid review exit header or delimiter")
	}
	return nil
}

// PostgreSQL's record decoder accepts strings as integers and missing fields as
// nulls. Check the wire types before COPY; the staging constraint also rejects
// duplicate keys, including keys inside a receipt's otherwise opaque result.
func checkReviewExitRow(section string, columns []string, store uuid.UUID, raw json.RawMessage) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	if len(fields) != len(columns) {
		return errors.New("unexpected review exit columns")
	}
	for _, col := range columns {
		v := fields[col]
		if !validReviewExitValue(section, col, store, v) {
			return fmt.Errorf("invalid review exit column %s", col)
		}
	}
	return nil
}

func validReviewExitValue(section, col string, store uuid.UUID, v json.RawMessage) bool {
	if len(v) == 0 {
		return false
	}
	if string(v) == "null" {
		return col == "parent_id" || col == "purchase_binding" || col == "import_key"
	}
	if col == "id" && section == "media" {
		col = "upload_id"
	}
	switch col {
	case "verified", "merchant_reply", "projection_enabled":
		return string(v) == "false" || string(v) == "true"
	case "result":
		return v[0] == '{'
	case "rating", "high_water", "cursor_id", "attempts", "approved_version", "id", "product_id", "parent_id", "version", "review_id", "review_version", "media_id", "actual_bytes":
		var n int64
		if json.Unmarshal(v, &n) != nil {
			return false
		}
		switch col {
		case "rating", "high_water", "cursor_id", "attempts", "approved_version":
			return n >= 0
		}
		return n > 0
	}
	var s string
	if json.Unmarshal(v, &s) != nil {
		return false
	}
	switch col {
	case "source_id", "upload_id", "operation_id":
		id, err := uuid.Parse(s)
		return err == nil && id != uuid.Nil && id.String() == s
	case "created_at":
		const layout = "2006-01-02T15:04:05.000000Z"
		t, err := time.Parse(layout, s)
		return err == nil && t.Format(layout) == s
	case "fingerprint", "actual_sha256":
		_, err := hex.DecodeString(s)
		return len(s) == 64 && err == nil && s == strings.ToLower(s)
	case "reason":
		return !strings.HasPrefix(s, "exit:v1:")
	}
	return true
}
