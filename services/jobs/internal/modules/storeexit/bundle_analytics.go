package storeexit

import (
	"context"
	"encoding/json"
	"io"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
)

func writeAnalytics(ctx context.Context, q *sqlc.Queries, id uuid.UUID, _ time.Time, w io.Writer) (int64, error) {
	c := sqlc.ExitConsentCountsParams{}
	var d pgtype.Date
	b := sqlc.ExitSessionBucketsParams{}
	type row = map[string]any
	sections := []struct {
		prefix string
		next   func() ([]row, error)
	}{
		{`{"consent_counts":`, func() ([]row, error) {
			rows, err := q.ExitConsentCounts(ctx, c)
			page := make([]row, len(rows))
			for i, r := range rows {
				page[i] = row{"day": r.Day, "market": r.Market, "shown": r.Shown, "accepted": r.Accepted, "rejected": r.Rejected}
				c.AfterDay, c.AfterMarket = r.Day, r.Market
			}
			return page, err
		}},
		{`,"undelivered_counts":`, func() ([]row, error) {
			rows, err := q.ExitUndeliveredCounts(ctx, d)
			page := make([]row, len(rows))
			for i, r := range rows {
				page[i] = row{"day": r.Day, "sessions": r.Sessions}
				d = r.Day
			}
			return page, err
		}},
		{`,"session_buckets":`, func() ([]row, error) {
			rows, err := q.ExitSessionBuckets(ctx, b)
			page := make([]row, len(rows))
			for i, r := range rows {
				page[i] = row{"bucket_start": r.BucketStart.UTC(), "channel": r.Channel, "source": r.Source, "landing": r.Landing, "device": r.Device, "country": r.Country, "converted_sessions": r.ConvertedSessions, "sessions": r.Sessions, "cart_sessions": r.CartSessions, "checkout_sessions": r.CheckoutSessions}
				b.AfterSource, b.AfterLanding, b.AfterDevice, b.AfterCountry = r.Source, r.Landing, r.Device, r.Country
				b.AfterBucket, b.AfterChannel = pgtype.Timestamptz{Time: r.BucketStart, Valid: true}, r.Channel
			}
			return page, err
		}},
	}
	var total int64
	for _, section := range sections {
		if _, err := io.WriteString(w, section.prefix); err != nil {
			return 0, err
		}
		n, err := writeRows(w, section.next)
		if err != nil {
			return 0, err
		}
		total += n
	}
	_, err := io.WriteString(w, "}\n")
	return total, err
}

func restoreAnalytics(ctx context.Context, q *exitrestore.Queries, id uuid.UUID, _ time.Time, r io.Reader, want int64) error {
	check := checking(r)
	lines := newLineReader(r)
	dec := json.NewDecoder(lines)
	// at locates the element the decoder was about to read when it refused.
	var pos int64
	at := func(reason string) error { return rowError(lines.lineAt(pos), reason) }
	// Marking also lets the line reader drop what the decoder has consumed.
	mark := func() { pos = dec.InputOffset(); lines.lineAt(pos) }
	take := func(want json.Token) bool {
		mark()
		tok, err := dec.Token()
		return err == nil && tok == want
	}
	if !take(json.Delim('{')) {
		return at("the member does not open its sections")
	}
	sections := []struct {
		name   string
		insert func([]byte) error
	}{
		{"consent_counts", func(entries []byte) error {
			return q.RestoreExitConsentCounts(ctx, entries)
		}},
		{"undelivered_counts", func(entries []byte) error {
			return q.RestoreExitUndeliveredCounts(ctx, entries)
		}},
		{"session_buckets", func(entries []byte) error {
			return q.RestoreExitSessionBuckets(ctx, entries)
		}},
	}
	for _, section := range sections {
		if !take(section.name) || !take(json.Delim('[')) {
			return at("the section " + section.name + " is missing or out of order")
		}
		for dec.More() {
			// Keep integer bytes intact; decoding into interface{} loses bigint precision.
			batch := []byte{'['}
			for n := 0; n < 256 && len(batch) < 1<<20 && dec.More(); n++ {
				var raw json.RawMessage
				mark()
				if want <= 0 {
					return at("the member holds more rows than the manifest states")
				}
				if dec.Decode(&raw) != nil {
					return at("the row is not a record of this member")
				}
				if n > 0 {
					batch = append(batch, ',')
				}
				batch = append(batch, raw...)
				want--
			}
			if check {
				continue
			}
			if err := section.insert(append(batch, ']')); err != nil {
				return err
			}
		}
		if !take(json.Delim(']')) {
			return at("the section " + section.name + " is not closed")
		}
	}
	mark()
	if want != 0 {
		return at("the sections end at another count than the manifest states")
	}
	if !take(json.Delim('}')) {
		return at("the member is not closed after its sections")
	}
	mark()
	if _, err := dec.Token(); err != io.EOF {
		return at("the member continues after its sections")
	}
	return nil
}
