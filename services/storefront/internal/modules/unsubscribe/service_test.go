package unsubscribe

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/platform/reviewtoken"
	"tabcommerce.io/platform/sealedbox"
)

type row struct {
	store     uuid.UUID
	tokenHash []byte
	sealed    []byte
}

type fixture struct {
	service   *Service
	store     uuid.UUID
	reviewKey []byte
	jobs      *sealedbox.PrivateKey
	directory Directory
	dirErr    error
	dirReads  int
	now       time.Time
	rows      []row
	pending   int
	fail      error
	record    func(f *fixture, tokenHash, sealed []byte) (Recording, error) // overrides the default store
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	jobs, _ := sealedbox.GenerateKey()
	f := &fixture{store: uuid.New(), reviewKey: bytes.Repeat([]byte{9}, 32), jobs: jobs, now: time.Unix(1_800_000_000, 0),
		directory: Directory{Jobs: []sealedbox.PublicKey{jobs.Public()}}}
	f.service = New(Deps{
		Store: func(_ context.Context, host string) (uuid.UUID, error) {
			if host == "shop.example" || host == "www.kaffee.de" {
				return f.store, nil
			}
			return uuid.Nil, ErrUnknownHost
		},
		ReviewKey: func(context.Context, uuid.UUID) ([]byte, error) { return f.reviewKey, nil },
		Directory: func(context.Context) (Directory, error) { f.dirReads++; return f.directory, f.dirErr },
		Now:       func() time.Time { return f.now },
		Record: func(_ context.Context, store uuid.UUID, tokenHash, sealed []byte, limit int) (Recording, error) {
			if f.fail != nil {
				return Recording{}, f.fail
			}
			if f.record != nil {
				return f.record(f, tokenHash, sealed)
			}
			for _, r := range f.rows {
				if r.store == store && bytes.Equal(r.tokenHash, tokenHash) {
					return Recording{Present: true, Pending: f.pending}, nil
				}
			}
			if f.pending >= limit {
				return Recording{Pending: f.pending}, nil
			}
			f.rows = append(f.rows, row{store, tokenHash, sealed})
			f.pending++
			return Recording{Pending: f.pending, Inserted: true}, nil
		},
	})
	return f
}

func (f *fixture) token(t *testing.T, store uuid.UUID, order int64) string {
	t.Helper()
	token, err := reviewtoken.IssueUnsubscribe(f.reviewKey, store.String(), order, strings.Repeat("b", 64))
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func (f *fixture) accept(t *testing.T, host, kind, token string) (Outcome, error) {
	t.Helper()
	return f.service.Accept(context.Background(), host, kind, token)
}

// A review one-click records the purchase the unsubscribe-only token names, sealed for Jobs' published key; a
// repeat is the same row; a purchase token is not issued for a URL path and is NotIssued (404), never a 200.
func TestReviewOneClickIsRecorded(t *testing.T) {
	f := newFixture(t)
	token := f.token(t, f.store, 42)
	if outcome, err := f.accept(t, "Shop.Example:443", "reviews", token); err != nil || outcome != Recorded {
		t.Fatalf("%v %v", outcome, err)
	}
	if len(f.rows) != 1 || !bytes.Equal(f.rows[0].tokenHash, TokenHash(token)) || bytes.Contains(f.rows[0].sealed, []byte(strings.Repeat("b", 64))) || len(f.rows[0].sealed) > 1024 {
		t.Fatalf("rows = %+v", f.rows)
	}
	raw, err := f.jobs.Open(f.rows[0].sealed)
	var got Request
	if err != nil || json.Unmarshal(raw, &got) != nil || got != (Request{Order: 42, Binding: strings.Repeat("b", 64)}) {
		t.Fatalf("sealed request = %+v (%v)", got, err)
	}
	if outcome, err := f.accept(t, "shop.example", "reviews", token); err != nil || outcome != Recorded || len(f.rows) != 1 {
		t.Fatalf("repeat: %v %v %d", outcome, err, len(f.rows))
	}
	purchase, _ := reviewtoken.Issue(f.reviewKey, reviewtoken.Claims{Store: f.store.String(), Order: 42, Binding: strings.Repeat("b", 64), Expires: time.Now().Add(time.Hour).Unix()})
	if outcome, err := f.accept(t, "shop.example", "reviews", purchase); err != nil || outcome != NotIssued || len(f.rows) != 1 {
		t.Fatalf("purchase token: %v %v %d", outcome, err, len(f.rows))
	}
}

// Review tokens of another store, tampered tokens, malformed tokens, the newsletter kind (no one-click) and
// unknown hosts are NotIssued and record nothing.
func TestForeignTokensRecordNothing(t *testing.T) {
	f := newFixture(t)
	valid := f.token(t, f.store, 42)
	other := f.token(t, uuid.New(), 42)
	tampered := valid[:len(valid)-2] + map[bool]string{true: "AA", false: "BB"}[!strings.HasSuffix(valid, "AA")]
	for _, tc := range []struct{ host, kind, token string }{
		{"shop.example", "reviews", other},
		{"shop.example", "reviews", tampered},
		{"shop.example", "reviews", "short"},
		{"shop.example", "newsletter", strings.Repeat("c3", 32)},
		{"shop.example", "newsletter", valid},
		{"unknown.example", "reviews", valid},
	} {
		if outcome, err := f.accept(t, tc.host, tc.kind, tc.token); err != nil || outcome != NotIssued {
			t.Fatalf("%+v: %v %v", tc, outcome, err)
		}
	}
	if len(f.rows) != 0 {
		t.Fatalf("recorded: %+v", f.rows)
	}
}

// Nothing recorded is an error (503), never a 200: a failed insert, a store at its cap, Jobs' keys missing, and an
// insert that keeps finding neither its row nor room (a row finished between the two statements, every try).
// When that happens once, the next try inserts and the answer is Recorded.
func TestUnrecordedOneClickIsAnError(t *testing.T) {
	f := newFixture(t)
	f.fail = errors.New("connection refused")
	if _, err := f.accept(t, "shop.example", "reviews", f.token(t, f.store, 1)); err == nil {
		t.Fatal("a failed insert was not an error")
	}
	f = newFixture(t)
	f.pending = Cap
	if _, err := f.accept(t, "shop.example", "reviews", f.token(t, f.store, 1)); !errors.Is(err, ErrFull) {
		t.Fatalf("at the cap: %v", err)
	}
	f = newFixture(t)
	f.dirErr = ErrUnavailable
	if _, err := f.accept(t, "shop.example", "reviews", f.token(t, f.store, 1)); !errors.Is(err, ErrUnavailable) || f.service.Check(context.Background()) == nil {
		t.Fatalf("no directory: %v", err)
	}
	// The database's Record never answers this (TestConcurrentClicksAreOneRow); if one did, 503 and no retry.
	f = newFixture(t)
	tries := 0
	f.record = func(*fixture, []byte, []byte) (Recording, error) { tries++; return Recording{Pending: Cap - 1}, nil }
	if _, err := f.accept(t, "shop.example", "reviews", f.token(t, f.store, 1)); !errors.Is(err, ErrUnavailable) || tries != 1 {
		t.Fatalf("nothing inserted, nothing present: %v after %d tries", err, tries)
	}
}

// Jobs' directory: a good read is used for a minute; after a read that gave nothing usable the directory is read
// again once that read is five seconds old, so the Storefront recovers as soon as Jobs publishes.
func TestDirectoryIsReadAgain(t *testing.T) {
	f := newFixture(t)
	f.directory = Directory{}
	token := f.token(t, f.store, 7)
	if _, err := f.accept(t, "shop.example", "reviews", token); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("empty directory: %v", err)
	}
	f.directory = Directory{Jobs: []sealedbox.PublicKey{f.jobs.Public()}}
	f.now = f.now.Add(2 * time.Second)
	if _, err := f.accept(t, "shop.example", "reviews", token); !errors.Is(err, ErrUnavailable) || f.dirReads != 1 {
		t.Fatalf("within five seconds: %v, %d reads", err, f.dirReads)
	}
	f.now = f.now.Add(4 * time.Second)
	if outcome, err := f.accept(t, "shop.example", "reviews", token); err != nil || outcome != Recorded || f.dirReads != 2 {
		t.Fatalf("after five seconds: %v %v, %d reads", outcome, err, f.dirReads)
	}
	f.now = f.now.Add(30 * time.Second)
	if _, err := f.accept(t, "shop.example", "reviews", f.token(t, f.store, 8)); err != nil || f.dirReads != 2 {
		t.Fatalf("a good read within a minute: %v, %d reads", err, f.dirReads)
	}
	f.now = f.now.Add(time.Minute)
	if _, err := f.accept(t, "shop.example", "reviews", f.token(t, f.store, 9)); err != nil || f.dirReads != 3 {
		t.Fatalf("after a minute: %v, %d reads", err, f.dirReads)
	}
}

// A starting Storefront waits for Jobs' first publication at Info and reports nothing wrong once it comes; only
// keys that never come within the wait are an error.
func TestStartWaitsForJobsKeys(t *testing.T) {
	for _, c := range []struct {
		name         string
		publishAfter int // directory reads that find no key
		levels       []slog.Level
	}{
		{"published already", 0, nil},
		{"published during the wait", 3, []slog.Level{slog.LevelInfo, slog.LevelInfo}},
		{"never published", 1000, []slog.Level{slog.LevelInfo, slog.LevelError}},
	} {
		f := newFixture(t)
		published := f.directory
		reads := 0
		f.service.deps.Directory = func(context.Context) (Directory, error) {
			reads++
			f.now = f.now.Add(6 * time.Second) // each check reads again: the last failed read is over five seconds old
			if reads <= c.publishAfter {
				return Directory{}, nil
			}
			return published, nil
		}
		var logs bytes.Buffer
		f.service.Await(t.Context(), slog.New(slog.NewJSONHandler(&logs, nil)), time.Millisecond, time.Minute)
		var levels []slog.Level
		for line := range strings.Lines(logs.String()) {
			var entry struct{ Level slog.Level }
			if err := json.Unmarshal([]byte(line), &entry); err != nil {
				t.Fatal(err)
			}
			levels = append(levels, entry.Level)
		}
		if !slices.Equal(levels, c.levels) {
			t.Fatalf("%s: logged %v, want %v\n%s", c.name, levels, c.levels, logs.String())
		}
	}
}
