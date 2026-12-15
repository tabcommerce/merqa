package stores

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"regexp"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// ErrArchiveNotFound answers every archive read that is not the authenticated
// store's current, unexpired generation asked for by one of its current
// owners, without saying which part was wrong.
var ErrArchiveNotFound = errors.New("exit archive not found")

var (
	// ErrArchiveCorrupt means the stored object is not the one Jobs recorded; none of it is released.
	ErrArchiveCorrupt = errors.New("exit archive object differs from its record")
	// ErrArchiveUnavailable means this process has no private exit bucket to read.
	ErrArchiveUnavailable = errors.New("exit archive storage is unavailable")
)

// The receipt table's own name rule: one path segment, no separators.
var archiveObjectName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,127}$`)

// ArchiveObjects is the signed GET capability of the private exit bucket.
type ArchiveObjects interface {
	Open(context.Context, string) (io.ReadCloser, int64, error)
}

// Archives is the owner's side of the persistent exit archive: Jobs builds
// and removes generations; this requests one and reads the current one. The
// caller supplies the store and user from the authenticated session only;
// every statement checks that the user is an owner of the store at that
// moment, so a session resolved before a removal or suspension gets nothing.
type Archives struct {
	DB      *pgxpool.Pool
	Objects ArchiveObjects
}

// ExitArchive is the store's one archive slot as its owner sees it. State is
// requested, building, ready or withdrawn; Reason says why it was withdrawn
// (erasure, expired, failed).
type ExitArchive struct {
	RequestID          uuid.UUID
	State, Reason      string
	RequestedAt        time.Time
	ReadyAt, ExpiresAt *time.Time
	ManifestSHA256     string
	Bytes              int64
	Files              int
}

// ArchiveObject contains one verified, authorized archive volume or manifest.
type ArchiveObject struct {
	Name   string
	Bytes  int64
	SHA256 string
	Body   io.ReadCloser
}

// Request asks Jobs for an archive. A request already queued or being built,
// and an archive generated in the last ten minutes, are returned as they are.
// Plan, pause and exit state do not gate it.
func (s Archives) Request(ctx context.Context, store, owner uuid.UUID) (ExitArchive, error) {
	if store == uuid.Nil || owner == uuid.Nil {
		return ExitArchive{}, errors.New("archive request needs its authenticated store and owner")
	}
	// A request nobody could download would only queue work.
	if s.Objects == nil {
		return ExitArchive{}, ErrArchiveUnavailable
	}
	_, err := sqlc.New(s.DB).RequestExitArchive(ctx, owner)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return ExitArchive{}, err
	}
	return s.Get(ctx, store, owner)
}

// Current returns nil when a current owner has not requested an archive.
func (s Archives) Current(ctx context.Context, store, owner uuid.UUID) (*ExitArchive, error) {
	a, err := s.Get(ctx, store, owner)
	if errors.Is(err, ErrArchiveNotFound) {
		ok, checkErr := sqlc.New(s.DB).PrivacyOwner(ctx, owner)
		if checkErr != nil {
			return nil, checkErr
		}
		if ok {
			return nil, nil
		}
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// Get reads the store's archive slot for one of its current owners.
func (s Archives) Get(ctx context.Context, store, owner uuid.UUID) (ExitArchive, error) {
	row, err := sqlc.New(s.DB).ExitArchive(ctx, owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return ExitArchive{}, ErrArchiveNotFound
	}
	if err != nil {
		return ExitArchive{}, err
	}
	a := ExitArchive{RequestID: row.RequestID, State: row.State, Reason: row.Reason, RequestedAt: row.RequestedAt}
	if a.State == "ready" {
		a.ReadyAt, a.ExpiresAt = &row.ReadyAt.Time, &row.ExpiresAt.Time
		a.ManifestSHA256, a.Bytes, a.Files = hex.EncodeToString(row.ManifestSha256), row.ArchiveBytes, int(row.ArchiveFiles)
	}
	return a, nil
}

// Open authorizes one object for this call and streams it through the API; no
// link or key leaves the server. The object key is built from the store and
// the generation the database names, never from the request. manifest.json
// lists the volumes; each is opened, and authorized, by its own call. The
// authorization is repeated after the object has been read and verified: an
// erasure, expiry, newer request, or loss of ownership during the storage
// read releases nothing.
func (s Archives) Open(ctx context.Context, store, owner, request uuid.UUID, name string) (ArchiveObject, error) {
	if s.Objects == nil {
		return ArchiveObject{}, ErrArchiveUnavailable
	}
	if store == uuid.Nil || owner == uuid.Nil || request == uuid.Nil || !archiveObjectName.MatchString(name) {
		return ArchiveObject{}, ErrArchiveNotFound
	}
	q := sqlc.New(s.DB)
	params := sqlc.ExitArchiveObjectParams{RequestID: request, Name: name, OwnerID: owner}
	row, err := q.ExitArchiveObject(ctx, params)
	if errors.Is(err, pgx.ErrNoRows) {
		return ArchiveObject{}, ErrArchiveNotFound
	}
	if err != nil {
		return ArchiveObject{}, err
	}
	// Jobs splits the archive into volumes of at most 8 MiB (manifest at most 4 MiB).
	if row.Bytes < 1 || row.Bytes > 8<<20 {
		return ArchiveObject{}, ErrArchiveCorrupt
	}
	// Same layout as Jobs' archiveKey (services/jobs/internal/modules/storeexit/archive.go).
	body, _, err := s.Objects.Open(ctx, "exit/stores/"+store.String()+"/"+row.Generation.String()+"/"+name)
	if err != nil {
		return ArchiveObject{}, err
	}
	defer body.Close()
	volume, err := io.ReadAll(io.LimitReader(body, row.Bytes+1))
	if err != nil {
		return ArchiveObject{}, err
	}
	digest := sha256.Sum256(volume)
	if int64(len(volume)) != row.Bytes || !bytes.Equal(digest[:], row.Sha256) {
		return ArchiveObject{}, ErrArchiveCorrupt
	}
	current, err := q.ExitArchiveObject(ctx, params)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (current.Generation != row.Generation || current.Bytes != row.Bytes || !bytes.Equal(current.Sha256, row.Sha256))) {
		return ArchiveObject{}, ErrArchiveNotFound
	}
	if err != nil {
		return ArchiveObject{}, err
	}
	return ArchiveObject{Name: name, Bytes: row.Bytes, SHA256: hex.EncodeToString(digest[:]), Body: io.NopCloser(bytes.NewReader(volume))}, nil
}
