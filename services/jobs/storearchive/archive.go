// Package storearchive packages the Jobs snapshot and its verified media for offline transfer.
package storearchive

import (
	"archive/zip"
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

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/jobs/internal/modules/storeexit"
	"tabcommerce.io/jobs/internal/modules/storerestore"
	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/exportzip"
	"tabcommerce.io/platform/schemaversion"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/platform/storeidentity"
)

const FormatVersion = storeexit.FormatVersion

var ErrCorrupt = exportzip.ErrCorrupt
var ErrNonempty = storeexit.ErrNonempty

// Verification describes a transfer authenticated without applying it.
type Verification struct {
	exportzip.Metadata
	Digest string `json:"manifest_sha256"`
	Bytes  int64  `json:"bytes"`
}

func VerifyFile(path, expected string, key []byte, version int) (Verification, error) {
	f, err := os.Open(path)
	if err != nil {
		return Verification{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return Verification{}, err
	}
	z, err := zip.NewReader(f, info.Size())
	if err != nil {
		return Verification{}, ErrCorrupt
	}
	meta, raw, err := exportzip.Verify(z, key, nil)
	if err != nil {
		return Verification{}, err
	}
	if version != 0 && meta.Version != version {
		return Verification{}, ErrCorrupt
	}
	if expected != "" && expected != meta.Store {
		return Verification{}, storeidentity.ErrIdentity
	}
	return Verification{Metadata: meta, Digest: fmt.Sprintf("%x", sha256.Sum256(raw)), Bytes: info.Size()}, nil
}

// CheckExport exercises both ends without keeping a job or pinning source data.
func CheckExport(ctx context.Context, db *pgxpool.Pool, expected, shop string, key []byte, version int) (report Verification, err error) {
	dir, err := os.MkdirTemp("", "merqa-archive-check-")
	if err != nil {
		return report, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	path := filepath.Join(dir, "check.zip")
	if err = ExportVersion(storeexit.WithPreflight(ctx), db, expected, path, "", shop, key, version); err != nil {
		return report, err
	}
	return VerifyFile(path, expected, key, version)
}

// CheckUpgradeExport is for native releases with a common indexed reader.
// Never change formats to mask a missing object, corruption or an I/O error.
func CheckUpgradeExport(ctx context.Context, db *pgxpool.Pool, expected, shop string, key []byte) (Verification, error) {
	report, err := CheckExport(ctx, db, expected, shop, key, FormatVersion)
	if errors.Is(err, exportzip.ErrManifestTooLarge) {
		return CheckExport(ctx, db, expected, shop, key, exportzip.IndexedVersion)
	}
	return report, err
}

// WithMoveChallenge binds an unkeyed final export or a closed-target
// restore to a specific native handoff. It never grants permission to open.
func WithMoveChallenge(ctx context.Context, challenge string) context.Context {
	return storeexit.WithMoveChallenge(ctx, challenge)
}

func Export(ctx context.Context, db *pgxpool.Pool, expected, path, job, shop string, key []byte) error {
	return ExportVersion(ctx, db, expected, path, job, shop, key, FormatVersion)
}

func ExportVersion(ctx context.Context, db *pgxpool.Pool, expected, path, job, shop string, key []byte, version int) error {
	switch version {
	case FormatVersion:
	case exportzip.IndexedVersion:
		ctx = storeexit.WithIndexedBundle(ctx)
	default:
		return storeidentity.ErrArgument
	}
	data, err := storeexit.ExportEnvironment(job, shop)
	if err != nil {
		return err
	}
	ctx = storeexit.WithExportMetadata(storeexit.WithInstance(ctx), data)
	id, err := storeidentity.Load(ctx, db, expected)
	if err != nil {
		return err
	}
	reviews, err := assetstore.ReviewObjectsFromEnv()
	if err != nil {
		return err
	}
	themes, err := assetstore.ThemeObjectConfigFromEnv().Open()
	if err != nil {
		return err
	}
	bundle, err := storeexit.WriteBundle(ctx, db, id, "", reviews, storeexit.ThemeSource{Objects: themes, LegacyAssets: os.Getenv("ASSETS_DIR")})
	if err != nil {
		return err
	}
	defer os.RemoveAll(bundle.Directory)
	entries, err := os.ReadDir(bundle.Directory)
	if err != nil {
		return err
	}
	out, err := os.CreateTemp(filepath.Dir(path), ".store-export-")
	if err != nil {
		return err
	}
	defer os.Remove(out.Name())
	defer out.Close()
	z := zip.NewWriter(out)
	for _, entry := range entries {
		name := entry.Name()
		member := exportzip.MemberPath(name)
		if name == "manifest.json" {
			member = "bundle.json"
		}
		w, err := z.CreateHeader(&zip.FileHeader{Name: member, Method: zip.Store})
		if err != nil {
			return err
		}
		f, err := os.Open(filepath.Join(bundle.Directory, name))
		if err != nil {
			return err
		}
		_, err = io.Copy(w, f)
		err = errors.Join(err, f.Close())
		if err != nil {
			return err
		}
	}
	raw, err := os.ReadFile(filepath.Join(bundle.Directory, "manifest.json"))
	if err != nil {
		return err
	}
	media, err := storeexit.BundleMedia(bundle, id)
	if err != nil {
		return err
	}
	if len(media) > 0 {
		private, err := sealedbox.ParsePrivateKey(string(key))
		if err != nil {
			return err
		}
		library, err := storeexit.OpenLibrary(ctx, db, id, private)
		if err != nil {
			return err
		}
		for _, item := range media {
			w, err := z.CreateHeader(&zip.FileHeader{Name: item.ArchivePath(), Method: zip.Store})
			if err != nil {
				return err
			}
			if err = library.CopyVerified(ctx, id, item, w); err != nil {
				return err
			}
		}
	}
	header, mac, err := exportzip.Header(raw, key)
	if err != nil {
		return err
	}
	w, err := z.CreateHeader(&zip.FileHeader{Name: "manifest.mac", Method: zip.Store})
	if err != nil {
		return err
	}
	if _, err = w.Write(mac); err != nil {
		return err
	}
	w, err = z.CreateHeader(&zip.FileHeader{Name: "manifest.json", Method: zip.Store})
	if err != nil {
		return err
	}
	if _, err = w.Write(header); err != nil {
		return err
	}
	if err = errors.Join(z.Close(), out.Close()); err != nil {
		return err
	}
	return os.Link(out.Name(), path)
}

func Restore(ctx context.Context, db *pgxpool.Pool, expected, path string, source, target, paymentSource, paymentTarget *sealedbox.PrivateKey, newIdentity bool) error {
	key := []byte(source.Encode())
	ctx = storeexit.WithPaymentKeys(ctx, paymentSource, paymentTarget)
	ctx = storeexit.WithRestoreKeys(storeexit.WithInstance(ctx), source, target.Public())
	z, err := zip.OpenReader(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return err
		}
		return ErrCorrupt
	}
	defer z.Close()
	dir, err := os.MkdirTemp("", "store-restore-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	meta, raw, err := exportzip.VerifyStream(&z.Reader, key, func(name string, index int, body io.Reader) error {
		target := filepath.Join(dir, filepath.Base(name))
		if index >= 0 {
			if index == 0 {
				if err := os.Mkdir(filepath.Join(dir, "library"), 0700); err != nil {
					return err
				}
			}
			target = filepath.Join(dir, "library", fmt.Sprint(index))
		}
		f, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, err = io.Copy(f, body)
		return errors.Join(err, f.Close())
	})
	if err != nil {
		return err
	}
	if meta.MoveChallenge != storeexit.MoveChallenge(ctx) || meta.MoveChallenge != "" && newIdentity {
		return ErrCorrupt
	}
	if (meta.Version != FormatVersion && meta.Version != exportzip.IndexedVersion) || meta.Schema != schemaversion.Head {
		return ErrCorrupt
	}
	var manifest struct {
		Store   uuid.UUID         `json:"store_id"`
		Job     string            `json:"job"`
		Sealing map[string]string `json:"sealing"`
	}
	if json.Unmarshal(raw, &manifest) != nil || manifest.Store == uuid.Nil {
		return ErrCorrupt
	}
	for _, slot := range []struct {
		name string
		key  *sealedbox.PrivateKey
	}{{"SEALING_KEY", source}, {"PAYMENTS_SEALING_KEY", paymentSource}} {
		fingerprint, exists := manifest.Sealing[slot.name]
		if !exists {
			continue
		}
		if slot.key == nil {
			return ErrCorrupt
		}
		public := slot.key.Public()
		if fmt.Sprintf("%x", sha256.Sum256(public[:])) != fingerprint {
			return ErrCorrupt
		}
	}
	targetID := manifest.Store
	if newIdentity && expected == "" {
		return storeidentity.ErrArgument
	}
	if expected != "" {
		want, err := uuid.Parse(expected)
		if err != nil {
			return storeidentity.ErrArgument
		}
		if newIdentity {
			if want == uuid.Nil || want == manifest.Store {
				return storeidentity.ErrArgument
			}
			targetID = want
			ctx = storeexit.WithIdentityChange(ctx, storeexit.IdentityChange{Target: want, Apply: ReplaceStoreIdentity})
		} else if want != manifest.Store {
			return storeidentity.ErrIdentity
		}
	}
	if err = os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0600); err != nil {
		return err
	}
	digest := sha256.Sum256(raw)
	receipt := hex.EncodeToString(digest[:])
	prior := func() (bool, error) {
		state, err := exitrestore.New(db).RestoreArchiveStatus(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if state.Job != manifest.Job || state.ManifestSha256 != receipt {
			return true, ErrNonempty
		}
		var report storeexit.RestoreReport
		if err := json.Unmarshal(state.Report, &report); err != nil {
			return true, err
		}
		if err = checkTargetKeys(report.TargetKeys); err != nil {
			return true, err
		}
		_, err = storeidentity.Load(ctx, db, targetID.String())
		return true, err
	}
	if exists, err := prior(); exists || err != nil {
		return err
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	err = storeexit.RestoreBundle(ctx, db, manifest.Store, storeexit.Bundle{Directory: dir, ManifestSHA256: receipt}, filepath.Join(filepath.Dir(absolute), ".merqa-restore-"+uuid.NewString()))
	if errors.Is(err, ErrNonempty) {
		if exists, replayErr := prior(); exists || replayErr != nil {
			return replayErr
		}
	}
	if errors.Is(err, storeexit.ErrInvalidBundle) {
		return errors.Join(ErrCorrupt, err)
	}
	return err
}

// RestorePortable consumes the flat owner download and its independent
// receipt. Never infer identity or the digest from the supplied directory.
func RestorePortable(ctx context.Context, db *pgxpool.Pool, expected, dir, receipt string, source, target *sealedbox.PrivateKey) error {
	id, err := uuid.Parse(expected)
	if err != nil || id == uuid.Nil || id.String() != expected || !exportzip.ValidDigest(receipt) || source == nil || target == nil {
		return storeidentity.ErrArgument
	}
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if info, err := os.Lstat(absolute); err != nil || !info.IsDir() {
		return ErrCorrupt
	}
	ctx = storeexit.WithRestoreKeys(ctx, source, target.Public())
	b := storeexit.Bundle{Directory: absolute, ManifestSHA256: receipt}
	objects := filepath.Join(filepath.Dir(absolute), ".merqa-restore-"+uuid.NewString())
	err = storeexit.RestoreBundle(ctx, db, id, b, objects)
	if errors.Is(err, ErrNonempty) {
		state, e := exitrestore.New(db).RestoreArchiveStatus(ctx)
		if e != nil || state.ManifestSha256 != receipt {
			return ErrNonempty
		}
		var report storeexit.RestoreReport
		if json.Unmarshal(state.Report, &report) != nil || report.Source != id || report.RequiresReauthorization {
			return ErrNonempty
		}
		if e = checkTargetKeys(report.TargetKeys); e != nil {
			return e
		}
		_, e = storeidentity.Load(ctx, db, expected)
		return e
	}
	if errors.Is(err, storeexit.ErrInvalidBundle) {
		return errors.Join(ErrCorrupt, err)
	}
	return err
}

// RestoreSummary is the recorded outcome of a restore, as the command prints it.
type RestoreSummary struct {
	Job                     string    `json:"job"`
	ManifestSHA256          string    `json:"manifest_sha256"`
	Source                  uuid.UUID `json:"source_store_id"`
	Identity                string    `json:"identity"`
	Quarantined             bool      `json:"quarantined"`
	RequiresReauthorization bool      `json:"requires_reauthorization"`
	DiscardedMail           int64     `json:"discarded_mail"`
	DiscardedWebhooks       int64     `json:"discarded_webhooks"`
	MediaFiles              int       `json:"media_files"`
	RebuiltPaymentTasks     []string  `json:"rebuilt_payment_tasks"`
}

// Summary reads the outcome the restore transaction recorded in public.store_restore_state.
// A retry of the same archive reads the same record; of its fields only
// Quarantined follows the store, turning false once store open has succeeded.
func Summary(ctx context.Context, db *pgxpool.Pool) (RestoreSummary, error) {
	state, err := exitrestore.New(db).RestoreArchiveStatus(ctx)
	if err != nil {
		return RestoreSummary{}, err
	}
	var report storeexit.RestoreReport
	if err = json.Unmarshal(state.Report, &report); err != nil {
		return RestoreSummary{}, err
	}
	out := RestoreSummary{Job: state.Job, ManifestSHA256: state.ManifestSha256, Source: report.Source, Identity: "keep",
		Quarantined: state.Quarantined, RequiresReauthorization: report.RequiresReauthorization, DiscardedMail: report.DiscardedMail,
		DiscardedWebhooks: report.DiscardedWebhooks, MediaFiles: len(report.Media), RebuiltPaymentTasks: report.RebuiltPaymentTasks}
	if report.RequiresReauthorization {
		out.Identity = "new"
	}
	if out.RebuiltPaymentTasks == nil {
		out.RebuiltPaymentTasks = []string{}
	}
	return out, nil
}

// Open re-reads both media-bearing snapshot members from the configured live
// backends before releasing the restored store. No media read holds a PG lock.
func Open(ctx context.Context, db *pgxpool.Pool, expected string, hosted bool) error {
	id, err := storeidentity.Load(ctx, db, expected)
	if err != nil {
		return err
	}
	state, err := exitrestore.New(db).RestoreArchiveStatus(ctx)
	if err != nil {
		return err
	}
	var report storeexit.RestoreReport
	if err = json.Unmarshal(state.Report, &report); err != nil {
		return err
	}
	if err = checkTargetKeys(report.TargetKeys); err != nil {
		return err
	}
	if !state.Quarantined {
		slog.InfoContext(ctx, "store open", "rebuilt_payment_tasks", report.RebuiltPaymentTasks)
		return nil
	}
	reviews, err := assetstore.ReviewObjectsFromEnv()
	if err != nil {
		return err
	}
	themes, err := assetstore.ThemeObjectConfigFromEnv().Open()
	if err != nil {
		return err
	}
	live := storeexit.ThemeSource{Objects: themes, LegacyAssets: os.Getenv("ASSETS_DIR")}
	if err = storeexit.InstallSavedObjects(ctx, db, id, report, live, reviews); err != nil {
		return err
	}
	bundle, err := storeexit.WriteBundle(storeexit.WithIndexedBundle(ctx), db, id, "", reviews, storeexit.ThemeSource{Objects: themes, LegacyAssets: os.Getenv("ASSETS_DIR")})
	if err != nil {
		return err
	}
	defer os.RemoveAll(bundle.Directory)
	raw, err := os.ReadFile(filepath.Join(bundle.Directory, "manifest.json"))
	if err != nil {
		return err
	}
	var check struct {
		Digests map[string]string `json:"sha256"`
	}
	if err = json.Unmarshal(raw, &check); err != nil {
		return err
	}
	for _, name := range []string{"reviews.zip", "saved-themes.zip"} {
		if name == "reviews.zip" && report.Source != id {
			continue
		} // Review metadata embeds the destination UUID. WriteBundle has verified each receipt.
		if report.Digests[name] == "" || check.Digests[name] != report.Digests[name] {
			return errors.New("restored media differs from snapshot")
		}
	}
	if len(report.Media) > 0 {
		key, err := sealedbox.ParsePrivateKey(os.Getenv("SEALING_KEY"))
		if err != nil {
			return err
		}
		lib, err := storeexit.OpenLibrary(ctx, db, id, key)
		if err != nil {
			return err
		}
		root, err := os.OpenRoot(filepath.Join(report.Objects, "library"))
		if err != nil {
			return err
		}
		defer root.Close()
		for i, m := range report.Media {
			if !m.Valid(id) {
				return ErrCorrupt
			}
			f, err := root.Open(fmt.Sprint(i))
			if err != nil {
				return err
			}
			body, err := io.ReadAll(io.LimitReader(f, m.Size+1))
			f.Close()
			if err != nil {
				return err
			}
			if err = lib.Install(ctx, id, m, body); err != nil {
				return err
			}
			if err = lib.CopyVerified(ctx, id, m, io.Discard); err != nil {
				return err
			}
		}
	}
	if err := storerestore.Open(ctx, db, id, hosted); err != nil {
		return err
	}
	slog.InfoContext(ctx, "store open", "rebuilt_payment_tasks", report.RebuiltPaymentTasks)
	return nil
}

func checkTargetKeys(fingerprints map[string]string) error {
	for _, name := range []string{"SEALING_KEY", "PAYMENTS_SEALING_KEY"} {
		if expected := fingerprints[name]; expected != "" {
			key, err := sealedbox.ParsePrivateKey(os.Getenv(name))
			if err != nil {
				return ErrCorrupt
			}
			pub := key.Public()
			if fmt.Sprintf("%x", sha256.Sum256(pub[:])) != expected {
				return ErrCorrupt
			}
		}
	}
	return nil
}
