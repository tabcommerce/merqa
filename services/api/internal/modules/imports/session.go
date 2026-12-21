package imports

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// SourceWooMigrator is a WooCommerce site read through native REST endpoints.
const SourceWooMigrator = "woo_migrator"

var (
	ErrAdminHTTPSRequired = errors.New("WooCommerce requires a public HTTPS Admin origin")
	ErrSessionMissing     = errors.New("no migration session")
	// ErrSessionOpen: the store already has a session; end it before opening another.
	ErrSessionOpen = errors.New("a migration session is already open")
	// ErrSessionConflict: the session changed since the revision the caller read.
	ErrSessionConflict = errors.New("migration session changed")
	// ErrSessionExpired: the pairing was destroyed; end the session and open a new one.
	ErrSessionExpired = errors.New("migration session expired")
	// ErrSessionNotConnected: the command needs a connected source.
	ErrSessionNotConnected = errors.New("migration source is not connected")
)

const (
	// An untouched session keeps a key and a source address for this long.
	sessionIdle = 30 * 24 * time.Hour
	// One advance reads pages until either bound, then saves. The caller repeats it.
	advancePages  = 10
	advanceBudget = 8 * time.Second
)

func (s *Service) now() time.Time {
	if s.deps.Now != nil {
		return s.deps.Now()
	}
	return time.Now()
}

func exposeSession(row sqlc.MigratorRun) (Session, error) {
	out := Session{ID: row.ID, Revision: row.Revision, SourceKind: SourceWooMigrator, State: row.State, SourceURL: row.SourceUrl,
		SourceID: row.SourceID, CreatedAt: row.StartedAt, UpdatedAt: row.UpdatedAt}
	if row.SourcePlugin == SourceShopify {
		out.SourceKind = SourceShopify
	}
	if row.State == SessionExpired {
		return out, nil
	}
	out.ExpiresAt = row.UpdatedAt.Add(sessionIdle)
	if len(row.Cursor) > 2 { // "{}" is no job
		out.Job = &Job{}
		if err := json.Unmarshal(row.Cursor, out.Job); err != nil {
			return out, err
		}
	}
	return out, nil
}

// loadSession reads the store's session, destroying its pairing first when it sat idle too long.
func (s *Service) loadSession(ctx context.Context, q *sqlc.Queries, store uuid.UUID) (sqlc.MigratorRun, error) {
	row, err := q.ExpireImportSession(ctx, pgtype.Timestamptz{Time: s.now().Add(-sessionIdle), Valid: true})
	if errors.Is(err, pgx.ErrNoRows) {
		row, err = q.GetImportSession(ctx)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return row, ErrSessionMissing
	}
	return row, err
}

// usable reads the session a command addresses and refuses a stale or expired one.
func (s *Service) usable(ctx context.Context, store, id uuid.UUID, revision int64) (sqlc.MigratorRun, Session, error) {
	row, err := s.loadSession(ctx, sqlc.New(s.db), store)
	if err != nil {
		return row, Session{}, err
	}
	switch {
	case row.ID != id:
		return row, Session{}, ErrSessionMissing
	case row.State == SessionExpired:
		return row, Session{}, ErrSessionExpired
	case row.Revision != revision:
		return row, Session{}, ErrSessionConflict
	}
	session, err := exposeSession(row)
	return row, session, err
}

// saveSession commits a change if the session is still at the revision the command read.
func (s *Service) saveSession(ctx context.Context, actor audit.Actor, row sqlc.MigratorRun, session Session, action string) (Session, error) {
	var saved sqlc.MigratorRun
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var err error
		saved, err = saveSessionTx(ctx, tx, actor, row, session, action)
		return err
	})
	if err != nil {
		return Session{}, err
	}
	return exposeSession(saved)
}

func saveSessionTx(ctx context.Context, tx pgx.Tx, actor audit.Actor, row sqlc.MigratorRun, session Session, action string) (sqlc.MigratorRun, error) {
	job := []byte(`{}`)
	failure := ""
	if session.Job != nil {
		var err error
		if job, err = json.Marshal(session.Job); err != nil {
			return sqlc.MigratorRun{}, err
		}
		failure = session.Job.ErrorClass
	}
	q := sqlc.New(tx)
	var saved sqlc.MigratorRun
	var err error
	saved, err = q.UpdateImportSession(ctx, sqlc.UpdateImportSessionParams{ID: row.ID, Revision: row.Revision,
		SourcePlugin: row.SourcePlugin, SealedKey: row.SealedKey, State: session.State, SourceUrl: session.SourceURL, SourceID: session.SourceID, Job: job, ErrorClass: failure})
	if errors.Is(err, pgx.ErrNoRows) {
		return saved, ErrSessionConflict
	}
	if err != nil || action == "" {
		return saved, err
	}
	return saved, auditSession(ctx, q, actor, action, row.ID)
}

func auditSession(ctx context.Context, q *sqlc.Queries, actor audit.Actor, action string, id uuid.UUID) error {
	return q.InsertAuditEvent(ctx, sqlc.InsertAuditEventParams{UserID: pgtype.UUID{Bytes: actor.UserID, Valid: actor.UserID != uuid.Nil},
		Action: action, ResourceType: "import_session", ResourceID: id.String(), Changes: []byte(`{}`), Outcome: "succeeded"})
}

// OpenSession reserves a session. Credentials arrive only after authorization.
func (s *Service) OpenSession(ctx context.Context, actor audit.Actor) (Session, error) {
	sealed, err := s.deps.Sealing.Public().Seal([]byte("{}"))
	if err != nil {
		return Session{}, err
	}
	var row sqlc.MigratorRun
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.DiscardExpiredImportSession(ctx); err != nil {
			return err
		}
		row, err = q.CreateImportSession(ctx, sqlc.CreateImportSessionParams{SourcePlugin: SourceWooMigrator, SourceID: uuid.New(),
			ID: uuid.New(), SealedKey: sealed})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSessionOpen
		}
		if err != nil {
			return err
		}
		return auditSession(ctx, q, actor, "import_session.opened", row.ID)
	})
	if err != nil {
		return Session{}, err
	}
	return exposeSession(row)
}

// CurrentSession is the store's session, if it has one.
func (s *Service) CurrentSession(ctx context.Context, store uuid.UUID) (Session, error) {
	row, err := s.loadSession(ctx, sqlc.New(s.db), store)
	if err != nil {
		return Session{}, err
	}
	return exposeSession(row)
}

func (s *Service) reader(ctx context.Context, row *sqlc.MigratorRun, base string) (sourceReader, error) {
	seed, err := s.deps.Sealing.Open(row.SealedKey)
	if row.SourcePlugin == SourceShopify {
		if err != nil || !validShopURL(base) || len(seed) == 0 {
			return sourceReader{}, sourceFailure(SourcePairingRejected)
		}
		return s.shopReader(ctx, row, base, seed)
	}
	var keys wooKeys
	if err != nil || json.Unmarshal(seed, &keys) != nil || keys.Base != base || !validCredential(keys.Key) || !validCredential(keys.Secret) {
		return sourceReader{}, sourceFailure(SourcePairingRejected)
	}
	return sourceReader{http: s.deps.SourceHTTP, base: base, woo: keys}, nil
}

// StartPreview begins a preview job. It replaces a finished, stopped or failed job; a running
// one must be stopped first.
func (s *Service) StartPreview(ctx context.Context, actor audit.Actor, id uuid.UUID, revision int64) (Session, error) {
	row, session, err := s.usable(ctx, actor.StoreID, id, revision)
	switch {
	case err != nil:
		return Session{}, err
	case session.State != SessionConnected:
		return Session{}, ErrSessionNotConnected
	case session.Job != nil && (session.Job.State == JobRunning || session.Job.State == "queued"):
		return Session{}, ErrJobState
	}
	session.Job = newPreviewJob(uuid.New(), s.now().UTC())
	if session.SourceKind == SourceShopify {
		session.Job.Resources = shopResources()
		session.Job.Scan = nil // Woo taxonomy checks do not apply to Shopify collections.
	}
	return s.saveSession(ctx, actor, row, session, "import_session.preview_started")
}

// CommandJob stops or resumes the session's job.
func (s *Service) CommandJob(ctx context.Context, actor audit.Actor, id, job uuid.UUID, revision int64, command string) (Session, error) {
	row, session, err := s.usable(ctx, actor.StoreID, id, revision)
	if err != nil {
		return Session{}, err
	}
	if session.Job == nil || session.Job.ID != job || (command != "stop" && command != "resume") {
		return Session{}, ErrJobState
	}
	if session.Job.Kind == "write" {
		if command != "stop" || (session.Job.State != "queued" && session.Job.State != JobRunning) {
			return Session{}, ErrJobState
		}
		now := s.now().UTC()
		session.Job.State, session.Job.FinishedAt, session.Job.Terms = "cancelled", &now, nil
		session.Job.AttributeTerms, session.Job.OptionPlans = nil, nil
		session.Job.CreatedSpecifications = nil
		// A stopped run keeps the products it wrote; they are placed like a finished run's.
		var saved sqlc.MigratorRun
		err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
			var err error
			if saved, err = saveSessionTx(ctx, tx, actor, row, session, "import_session.write_cancelled"); err != nil {
				return err
			}
			return recomputeImported(ctx, tx, actor.StoreID, row.ID)
		})
		if err != nil {
			return Session{}, err
		}
		return exposeSession(saved)
	}
	if err = session.Job.apply(command); err != nil {
		return Session{}, err
	}
	return s.saveSession(ctx, actor, row, session, "")
}

// AdvanceJob reads the next source pages of a running job and saves the progress. The caller
// repeats it while the job is running. A source failure ends the call with the job failed at its
// last good cursor; it resumes from there. A stop or another advance that lands first wins, and
// this call's pages are discarded with ErrSessionConflict.
func (s *Service) AdvanceJob(ctx context.Context, actor audit.Actor, id, job uuid.UUID, revision int64) (Session, error) {
	row, session, err := s.usable(ctx, actor.StoreID, id, revision)
	if err != nil {
		return Session{}, err
	}
	if session.Job == nil || session.Job.ID != job {
		return Session{}, ErrJobState
	}
	if session.Job.Kind == "write" {
		return s.advanceWrite(ctx, actor, row, session)
	}
	if err = session.Job.apply("advance"); err != nil {
		return Session{}, err
	}
	reader, err := s.reader(ctx, &row, session.SourceURL)
	if err != nil {
		var refused *SourceError
		if errors.As(err, &refused) {
			session.Job.finish(s.now().UTC(), refused.Class)
			return s.saveSession(ctx, actor, row, session, "")
		}
		return Session{}, err
	}
	// Share one deadline across sitemap discovery and page reads. Keep the
	// parent context alive for the optimistic save even if a read runs long.
	deadline := time.Now().Add(advanceBudget)
	if outer, ok := ctx.Deadline(); ok {
		reserve := min(time.Second, time.Until(outer)/2)
		if limit := outer.Add(-reserve); limit.Before(deadline) {
			deadline = limit
		}
	}
	readCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	stats := session.Job.Resources[len(session.Job.Resources)-1].Breakdown
	scanned := session.SourceKind != SourceShopify && session.Job.Resources[0].State == ResourcePending &&
		stats["sitemap_sampled"] == 0 && stats["sitemap_unavailable"] == 0
	if scanned {
		session.Job.Sitemap = reader.sitemap(readCtx)
		if len(session.Job.Sitemap) > 0 {
			stats["sitemap_sampled"] = int64(len(session.Job.Sitemap))
		} else {
			stats["sitemap_unavailable"] = 1
		}
	}
	failure := ""
	for pages := 0; pages < advancePages && readCtx.Err() == nil; pages++ {
		resource := session.Job.current()
		if resource == nil {
			break
		}
		page, err := s.readPage(readCtx, reader, *resource, sourcePageSize)
		// Save prior work and give the interrupted page a fresh budget once.
		// With no progress, propagate the timeout instead of looping forever.
		if err != nil && readCtx.Err() == context.DeadlineExceeded && (scanned || pages > 0) {
			break
		}
		if err == nil {
			err = session.Job.add(resource, page)
		}
		var refused *SourceError
		if errors.As(err, &refused) {
			failure = refused.Class
			break
		}
		if err != nil {
			return Session{}, err
		}
	}
	session.Job.finish(s.now().UTC(), failure)
	return s.saveSession(ctx, actor, row, session, "")
}

// EndSession finishes or abandons the migration: the key, the source address and the preview
// are deleted with the session. Ending an already ended session is not an error.
func (s *Service) EndSession(ctx context.Context, actor audit.Actor, id uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		n, err := q.EndImportSession(ctx, id)
		if err != nil || n == 0 {
			return err
		}
		return auditSession(ctx, q, actor, "import_session.ended", id)
	})
}
