package storeexit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/jobs/internal/modules/reviews"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
)

// ErrArchiveLease means another holder owns the store's archive slot now: a
// later claim, a newer owner request or an erasure. Nothing was published.
var ErrArchiveLease = errors.New("exit archive lease expired or replaced")

// ArchiveObjects is the private bucket that holds generated archives. The
// store refuses a body that differs from the digest it is sent with.
type ArchiveObjects interface {
	PutImmutableFile(ctx context.Context, key string, body io.Reader, size int64, digest [sha256.Size]byte, contentType, disposition string) error
	Delete(ctx context.Context, key string) error
}

// Archiver turns owner archive requests into private generations of the
// offline exit bundle and removes generations no request holds any longer.
type Archiver struct {
	DB      *pgxpool.Pool
	Objects ArchiveObjects
	// Reviews reads the private review bucket for the bundle's media member.
	Reviews reviews.ExitObjectReader
	Themes  ThemeSource
	// PrivateRoot is local staging for one generation at a time; nothing stays in it.
	PrivateRoot string
	Logger      *slog.Logger
}

const (
	// One claim covers the snapshot and local staging, including the bounded review media read.
	archiveBuildLease = 20 * time.Minute
	// Recording the objects extends the lease over the whole upload. Receipts become
	// collectable two minutes after it, so a fenced builder has stopped writing by then.
	archiveUploadLease = 30 * time.Minute
	archiveKeep        = 24 * time.Hour
	archiveAttempts    = 5
)

// archiveKey is the layout API downloads read: the name is validated by the
// receipt table, the rest comes from the claimed slot, never from a request.
func archiveKey(store, generation uuid.UUID, name string) string {
	return "exit/stores/" + store.String() + "/" + generation.String() + "/" + name
}

// RevokeArchives belongs in the transaction that erases a store's personal
// data: it withdraws the generated archive and restarts one being built, and
// makes a concurrent owner request wait for the commit. Their private objects
// are removed by the next cleanup.
func RevokeArchives(ctx context.Context, tx pgx.Tx, store uuid.UUID) error {
	if store == uuid.Nil {
		return errors.New("missing store for archive revocation")
	}
	return sqlc.New(tx).RevokeExitArchives(ctx)
}

// Run expires old archives, builds every due request and collects garbage.
func (a *Archiver) Run(ctx context.Context) {
	if _, err := sqlc.New(a.DB).ExpireExitArchives(ctx); err != nil {
		a.Logger.Error("expiring exit archives failed", "error", err)
		return
	}
	// A failed store backs off and a fenced one is no longer due, so this ends.
	for ctx.Err() == nil {
		built, err := a.attempt(ctx)
		if err != nil {
			a.Logger.Warn("exit archive build incomplete", "error", err)
		}
		if !built {
			break
		}
	}
	// A batch whose deletion failed stays claimed for two minutes; later generations still run.
	for range 64 {
		if ctx.Err() != nil {
			return
		}
		more, err := a.CleanupOne(ctx)
		if err != nil {
			a.Logger.Warn("exit archive cleanup incomplete", "error", err)
		}
		if !more {
			return
		}
	}
}

// attempt contains a panic to its own request; the slot returns when its lease ends.
func (a *Archiver) attempt(ctx context.Context) (built bool, err error) {
	defer func() {
		if r := recover(); r != nil {
			built, err = true, fmt.Errorf("exit archive build panicked: %v", r)
		}
	}()
	return a.BuildOne(ctx)
}

// BuildOne claims the oldest due request and publishes its archive. It reports
// whether a request was claimed. A failure returns the request to the queue
// with a backoff, or ends it after archiveAttempts; shutdown costs no attempt.
func (a *Archiver) BuildOne(ctx context.Context) (bool, error) {
	if a.DB == nil || a.Objects == nil || a.Reviews == nil || a.PrivateRoot == "" {
		return false, errors.New("exit archiver not configured")
	}
	// The staging directory may be new (a volume created before it was configured, or the default one).
	if err := os.MkdirAll(a.PrivateRoot, 0o700); err != nil {
		return false, fmt.Errorf("exit archive staging directory: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(a.PrivateRoot)
	if err != nil {
		return false, err
	}
	root, err := os.OpenRoot(resolved)
	if err != nil {
		return false, err
	}
	defer root.Close()
	lock, err := root.Open(".")
	if err != nil {
		return false, err
	}
	defer lock.Close()
	// The filesystem lock outlives a lost PG lease and is released by a
	// process crash. Never remove another worker's local bytes mid-upload.
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); errors.Is(err, syscall.EWOULDBLOCK) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	const spool = ".jobs-exit-build"
	if err = root.RemoveAll(spool); err != nil {
		return false, err
	}
	q := sqlc.New(a.DB)
	token, claimed := uuid.New(), time.Now() // Before PG's clock, so the local deadline ends first.
	job, err := q.ClaimExitArchive(ctx, sqlc.ClaimExitArchiveParams{Token: token, LeaseSeconds: int32(archiveBuildLease / time.Second)})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// Cleanup follows the locked inode. The path-based bundle writer gets a
	// claim-specific directory, so a replaced root cannot supply another build's bytes.
	staging := filepath.Join(spool, token.String())
	defer root.RemoveAll(spool)
	err = root.MkdirAll(staging, 0700)
	if err == nil {
		err = a.build(ctx, q, job.StoreID, token, claimed, filepath.Join(resolved, staging))
	}
	if err == nil || errors.Is(err, ErrArchiveLease) {
		return true, err
	}
	release := sqlc.ReleaseExitArchiveParams{Token: token}
	if ctx.Err() != nil {
		release.Refund = true
	} else if job.Attempts >= archiveAttempts {
		release.Final = true
	} else {
		release.RetrySeconds = 30 << min(job.Attempts, 6)
	}
	post, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, releaseErr := q.ReleaseExitArchive(post, release)
	return true, errors.Join(err, releaseErr)
}

type archiveFile struct {
	name   string
	bytes  int64
	sha256 [sha256.Size]byte
}

func (a *Archiver) build(ctx context.Context, q *sqlc.Queries, store, token uuid.UUID, claimed time.Time, root string) error {
	staging, cancel := context.WithDeadline(ctx, claimed.Add(archiveBuildLease))
	defer cancel()
	b, err := WriteBundle(staging, a.DB, store, root, a.Reviews, a.Themes)
	if err != nil {
		return err
	}
	defer os.RemoveAll(b.Directory)
	files, total, err := archiveFiles(b)
	if err != nil {
		return err
	}
	puts := sqlc.RecordExitArchivePutsParams{Token: token, UploadSeconds: int32(archiveUploadLease / time.Second)}
	for _, f := range files {
		puts.Names, puts.Sizes, puts.Digests = append(puts.Names, f.name), append(puts.Sizes, f.bytes), append(puts.Digests, f.sha256[:])
	}
	recorded := time.Now()
	n, err := q.RecordExitArchivePuts(staging, puts)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrArchiveLease
	}
	// Outside any transaction. The manifest goes last: a generation without it is not an archive.
	upload, cancelUpload := context.WithDeadline(ctx, recorded.Add(archiveUploadLease))
	defer cancelUpload()
	for _, f := range files {
		if err = a.put(upload, archiveKey(store, token, f.name), filepath.Join(b.Directory, f.name), f); err != nil {
			return err
		}
	}
	manifest, err := hex.DecodeString(b.ManifestSHA256)
	if err != nil {
		return err
	}
	n, err = q.PublishExitArchive(upload, sqlc.PublishExitArchiveParams{Token: token, ManifestSha256: manifest, ArchiveBytes: total, ArchiveFiles: int32(len(files)), KeepSeconds: int32(archiveKeep / time.Second)})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrArchiveLease
	}
	return nil
}

func (a *Archiver) put(ctx context.Context, key, path string, f archiveFile) error {
	in, err := os.Open(path)
	if err != nil {
		return err
	}
	defer in.Close()
	return a.Objects.PutImmutableFile(ctx, key, in, f.bytes, f.sha256, "application/octet-stream", "")
}

// archiveFiles lists the generation this process just staged, from its own
// receipt: every volume the manifest names, then the manifest itself.
func archiveFiles(b Bundle) ([]archiveFile, int64, error) {
	raw, err := os.ReadFile(filepath.Join(b.Directory, "manifest.json"))
	if err != nil {
		return nil, 0, err
	}
	if digest(raw) != b.ManifestSHA256 {
		return nil, 0, ErrInvalidBundle
	}
	var m bundleManifest
	if err = json.Unmarshal(raw, &m); err != nil {
		return nil, 0, ErrInvalidBundle
	}
	var files []archiveFile
	var total int64
	for _, member := range m.Members {
		for _, part := range member.Parts {
			sum, err := hex.DecodeString(part.SHA256)
			if err != nil || len(sum) != sha256.Size || part.Bytes < 1 {
				return nil, 0, ErrInvalidBundle
			}
			files = append(files, archiveFile{part.Name, part.Bytes, [sha256.Size]byte(sum)})
			total += part.Bytes
		}
	}
	files = append(files, archiveFile{"manifest.json", int64(len(raw)), sha256.Sum256(raw)})
	return files, total + int64(len(raw)), nil
}

// CleanupOne deletes one batch of objects from a generation no slot holds,
// and forgets only those whose deletion the store confirmed. It reports
// whether a batch was claimed.
func (a *Archiver) CleanupOne(ctx context.Context) (bool, error) {
	if a.DB == nil || a.Objects == nil {
		return false, errors.New("exit archiver not configured")
	}
	q := sqlc.New(a.DB)
	batch, err := q.PickExitArchiveGarbage(ctx)
	if err != nil || len(batch) == 0 {
		return false, err
	}
	ioCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	var gone []string
	var failed error
	for _, o := range batch {
		if err := a.Objects.Delete(ioCtx, archiveKey(o.StoreID, o.Generation, o.Name)); err != nil {
			failed = errors.Join(failed, err)
			continue
		}
		gone = append(gone, o.Name)
	}
	if len(gone) > 0 {
		_, err = q.AckExitArchiveGarbage(ctx, sqlc.AckExitArchiveGarbageParams{Generation: batch[0].Generation, Names: gone})
	}
	return true, errors.Join(failed, err)
}
