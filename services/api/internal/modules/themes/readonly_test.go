package themes

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/platform/pgtest"
)

func TestReadOnlyThemeReadsSkipStoreLock(t *testing.T) {
	s, pool := newService(t)
	ctx := context.Background()
	store := pgtest.Store(t, pool)
	th, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	history, err := s.History(ctx, store, th.ID)
	if err != nil || len(history) == 0 {
		t.Fatalf("history %d %v", len(history), err)
	}
	revision := uuid.MustParse(history[0].ID)
	// A theme writer of this store holds its locks for the whole test.
	writer, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback(ctx)
	if _, err := writer.Exec(ctx, `SELECT singleton FROM stores WHERE singleton FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	reads := map[string]func(context.Context) error{
		"History":           func(c context.Context) error { _, e := s.History(c, store, th.ID); return e },
		"RevisionManifest":  func(c context.Context) error { _, e := s.RevisionManifest(c, store, revision); return e },
		"CodeContext":       func(c context.Context) error { _, e := s.CodeContext(c, store, th.ID); return e },
		"PublicationReview": func(c context.Context) error { _, e := s.PublicationReview(c, store, th.ID, uuid.Nil); return e },
		"PublicationStatus": func(c context.Context) error {
			_, e := s.PublicationStatus(c, store, uuid.New())
			return ignoreNotFound(e)
		},
		"UploadStatus": func(c context.Context) error { _, e := s.UploadStatus(c, store, uuid.New()); return ignoreNotFound(e) },
	}
	for name, read := range reads {
		c, cancel := context.WithTimeout(ctx, 2*time.Second)
		err := read(c)
		cancel()
		if err != nil {
			t.Errorf("%s waited for the writer: %v", name, err)
		}
	}
}

func ignoreNotFound(err error) error {
	if err == ErrNotFound {
		return nil
	}
	return err
}
