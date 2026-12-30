package storeexit

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/jobs/internal/modules/reviews"
	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/exportzip"
	"tabcommerce.io/platform/schemaversion"
)

// Bundle is a private generation and its trusted receipt. The caller obtains
// the digest out of band, never from the archive it is about to restore.
type Bundle struct{ Directory, ManifestSHA256 string }

type RestoreReport struct {
	RebuiltPaymentTasks     []string          `json:"rebuilt_payment_tasks"`
	TargetKeys              map[string]string `json:"target_keys"`
	RequiresReauthorization bool              `json:"requires_reauthorization"`
	Source                  uuid.UUID         `json:"source"`
	Digests                 map[string]string `json:"sha256"`
	Media                   []MediaFile       `json:"media"`
	Objects                 string            `json:"objects"`
	DiscardedMail           int64             `json:"discarded_mail"`
	DiscardedWebhooks       int64             `json:"discarded_webhooks"`
}
type bundleManifest struct {
	MoveChallenge     string           `json:"move_challenge,omitempty"`
	Index             *exportzip.Index `json:"index,omitempty"`
	PaymentDispatch   string           `json:"payment_dispatch_sha256,omitempty"`
	Sequences         map[string]int64 `json:"sequences,omitempty"`
	Instance          []bundleMember   `json:"instance,omitempty"`
	DiscardedMail     int64            `json:"discarded_mail"`
	DiscardedWebhooks int64            `json:"discarded_webhooks"`
	Media             []MediaFile      `json:"media"`
	ExportMetadata
	FormatVersion int               `json:"format_version"`
	SchemaVersion int               `json:"schema_version"`
	Digests       map[string]string `json:"sha256"`
	Format        string            `json:"format"`
	Store         uuid.UUID         `json:"store_id"`
	Name          string            `json:"store_name"`
	Cutoff        time.Time         `json:"snapshot_at"`
	PartBytes     int64             `json:"part_bytes"`
	ReviewSources string            `json:"review_sources_sha256"`
	Members       []bundleMember    `json:"members"`
}
type bundleFile = exportzip.Part
type bundleMember struct {
	bundleFile
	Rows     int64        `json:"rows"`
	Relation string       `json:"relation"`
	Parts    []bundleFile `json:"parts"`
}

const bundleFormat = "merqa/store-export"
const FormatVersion = exportzip.Version
const partBytes = 8 << 20
const maxManifest = 4 << 20

var ErrInvalidBundle = errors.New("invalid exit bundle")
var ErrNonempty = errors.New("exit restore requires an empty target")

func digest(data []byte) string            { return fmt.Sprintf("%x", sha256.Sum256(data)) }
func partName(member string, n int) string { return fmt.Sprintf("%s.part-%06d", member, n+1) }

func libraryPartName(index, part int) string {
	return fmt.Sprintf("library-%08d.part-%06d", index, part+1)
}

type moveKey struct{}

func WithMoveChallenge(ctx context.Context, challenge string) context.Context {
	return context.WithValue(ctx, moveKey{}, challenge)
}

func MoveChallenge(ctx context.Context) string {
	value, _ := ctx.Value(moveKey{}).(string)
	return value
}

type indexedBundleKey struct{}
type preflightKey struct{}

// WithPreflight skips object retention writes for a disposable capacity check.
// Never publish this snapshot. A concurrent deletion can interrupt its reads.
func WithPreflight(ctx context.Context) context.Context {
	return context.WithValue(ctx, preflightKey{}, true)
}

// WithIndexedBundle explicitly selects indexed output. Existing jobs keep v2.
func WithIndexedBundle(ctx context.Context) context.Context {
	return context.WithValue(ctx, indexedBundleKey{}, true)
}

// WriteBundle stages a private generation; the receipt is not permission to serve it.
// The snapshot holds its ready media before commit, then reads their immutable bytes.
func WriteBundle(ctx context.Context, db *pgxpool.Pool, store uuid.UUID, privateRoot string, objects reviews.ExitObjectReader, themes ...ThemeSource) (Bundle, error) {
	return writeBundle(ctx, db, store, privateRoot, partBytes, time.Time{}, objects, themes...)
}

// ReexportRestoredBundle reads fresh rows from the offline target, using only
// the trusted source manifest for the cutoff, volume size and expected digest.
func ReexportRestoredBundle(ctx context.Context, db *pgxpool.Pool, store uuid.UUID, privateRoot string, source Bundle, restoredObjects string) (Bundle, error) {
	root, err := os.OpenRoot(source.Directory)
	if err != nil {
		return Bundle{}, err
	}
	defer root.Close()
	m, err := readManifest(root, store, source.ManifestSHA256)
	if err != nil {
		return Bundle{}, err
	}
	if m.MoveChallenge != "" {
		ctx = WithMoveChallenge(ctx, m.MoveChallenge)
	}
	if m.Index != nil {
		ctx = WithIndexedBundle(ctx)
	}
	b, err := writeBundleProfile(WithExportMetadata(ctx, m.ExportMetadata), db, store, privateRoot, m.PartBytes, m.Cutoff, privateReviewDir(restoredObjects), offlineThemeSource(restoredObjects), m.PaymentDispatch)
	if err != nil {
		return Bundle{}, err
	}
	if b.ManifestSHA256 != source.ManifestSHA256 {
		return Bundle{}, errors.Join(ErrInvalidBundle, os.RemoveAll(b.Directory))
	}
	return b, nil
}

func writeBundle(ctx context.Context, db *pgxpool.Pool, store uuid.UUID, root string, limit int64, cutoff time.Time, objects reviews.ExitObjectReader, themes ...ThemeSource) (Bundle, error) {
	var source ThemeSource
	if len(themes) > 1 {
		return Bundle{}, ErrInvalidBundle
	}
	if len(themes) == 1 {
		source = themes[0]
	}
	return writeBundleProfile(ctx, db, store, root, limit, cutoff, objects, source, "")
}

func paymentDispatchDigest(ctx context.Context, q *exitrestore.Queries) (string, error) {
	h := sha256.New()
	var cursor pgtype.UUID
	for {
		page, err := q.ExitPaymentDispatch(ctx, cursor)
		if err != nil {
			return "", err
		}
		if len(page) == 0 {
			return hex.EncodeToString(h.Sum(nil)), nil
		}
		for _, row := range page {
			h.Write(row.RowDigest)
		}
		cursor = pgtype.UUID{Bytes: page[len(page)-1].EventID, Valid: true}
	}
}

func writeBundleProfile(ctx context.Context, db *pgxpool.Pool, store uuid.UUID, root string, limit int64, cutoff time.Time, objects reviews.ExitObjectReader, source ThemeSource, originalDispatch string) (Bundle, error) {
	if store == uuid.Nil || limit < 1 || limit > partBytes || objects == nil {
		return Bundle{}, ErrInvalidBundle
	}
	spool, err := os.MkdirTemp(root, "merqa-exit-")
	if err != nil {
		return Bundle{}, err
	}
	defer os.RemoveAll(spool)
	stage := filepath.Join(spool, "review-stage")
	if err = os.Mkdir(stage, 0700); err != nil {
		return Bundle{}, err
	}
	metadata, ok := ctx.Value(exportMetadataKey{}).(ExportMetadata)
	if !ok {
		metadata = ExportMetadata{EngineVersion: "dev"}
	}
	m := bundleManifest{ExportMetadata: metadata, FormatVersion: FormatVersion, SchemaVersion: schemaversion.Head, Digests: map[string]string{}, Format: bundleFormat, Store: store, Cutoff: cutoff, PartBytes: limit}
	if challenge := MoveChallenge(ctx); challenge != "" {
		if ctx.Value(instanceModeKey{}) != true || !exportzip.ValidDigest(challenge) {
			return Bundle{}, ErrInvalidBundle
		}
		m.MoveChallenge = challenge
	}
	opts := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	pin := cutoff.IsZero() && ctx.Value(preflightKey{}) != true
	if pin {
		opts.AccessMode = pgx.ReadWrite
	}
	var readUntil time.Time
	var themes *stagedThemes
	err = pgx.BeginTxFunc(ctx, db, opts, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.SetExitCommerceUTC(ctx); err != nil {
			return err
		}
		if m.Cutoff.IsZero() {
			at, err := q.ExitSnapshotCutoff(ctx)
			if err != nil {
				return err
			}
			m.Cutoff = at.Time.UTC()
		}
		counts, e := q.ArchiveBacklogCounts(ctx)
		if e != nil {
			return e
		}
		m.DiscardedMail, m.DiscardedWebhooks = counts.Mail, counts.Webhooks
		m.Media, e = mediaInventory(ctx, tx, store, m.Cutoff)
		if e != nil {
			return e
		}
		m.Name, e = q.ExitStoreName(ctx, store)
		if e != nil {
			return e
		}
		for _, codec := range bundleCodecs {
			f, e := os.Create(filepath.Join(spool, codec.name))
			if e != nil {
				return e
			}
			w := bufio.NewWriter(f)
			rows, e := codec.write(ctx, q, store, m.Cutoff, w)
			if e = errors.Join(e, w.Flush(), f.Close()); e != nil {
				return refusedExport(inMember(codec.name, e))
			}
			// What restore would refuse is refused now, while the source can still be corrected.
			written, e := os.Open(f.Name())
			if e != nil {
				return e
			}
			e = checkExported(ctx, codec, store, m.Cutoff, bufio.NewReader(written), rows)
			if e = errors.Join(e, written.Close()); e != nil {
				return refusedExport(e)
			}
			m.Members = append(m.Members, bundleMember{bundleFile: bundleFile{Name: codec.name}, Rows: rows, Relation: codec.relation})
		}
		if full, _ := ctx.Value(instanceModeKey{}).(bool); full {
			// Only the source transaction sees ephemeral dispatch state. An
			// offline re-export keeps the authenticated original commitment.
			m.PaymentDispatch = originalDispatch
			if cutoff.IsZero() {
				m.PaymentDispatch, e = paymentDispatchDigest(ctx, exitrestore.New(tx))
				if e != nil {
					return e
				}
			}
			if e = checkPaymentRecipient(ctx, tx, metadata); e != nil {
				return e
			}
			m.Sequences, e = snapshotSequences(ctx, tx)
			if e != nil {
				return e
			}
			m.Instance, e = stageInstance(ctx, tx, spool)
			if e != nil {
				return e
			}
		}
		m.ReviewSources, e = reviewSources(ctx, q, store)
		if e != nil {
			return e
		}
		n, e := reviews.StageExit(ctx, tx, store, stage)
		if e != nil {
			return e
		}
		themes, e = stageExitThemes(ctx, q, store, spool)
		if e != nil {
			return e
		}
		m.Members = append(m.Members, bundleMember{bundleFile: bundleFile{Name: savedThemesName}, Relation: savedThemesRelations, Rows: themes.rows})
		m.Members = append(m.Members, bundleMember{bundleFile: bundleFile{Name: reviewName}, Relation: reviewRelations, Rows: n})
		if pin {
			const hold = 15 * time.Minute
			readUntil = time.Now().Add(hold) // Begins before PG's statement clock, so a slow commit cannot extend the read.
			if themes != nil {
				if err := holdExitThemes(ctx, q, themes, int32(hold/time.Second)); err != nil {
					return err
				}
			}
			return q.PinReviewExitObjects(ctx, int32(hold/time.Second))
		}
		if themes != nil {
			return holdExitThemes(ctx, q, themes, 0)
		}
		return nil
	})
	if err != nil {
		return Bundle{}, err
	}
	if err := sizePublishedMedia(ctx, m.Media); err != nil {
		return Bundle{}, err
	}
	f, err := os.Create(filepath.Join(spool, reviewName))
	if err != nil {
		return Bundle{}, err
	}
	readCtx := ctx
	if !readUntil.IsZero() {
		var cancel context.CancelFunc
		readCtx, cancel = context.WithDeadline(ctx, readUntil)
		defer cancel()
	}
	if err = errors.Join(reviews.MaterializeExit(readCtx, store, stage, objects, f), readCtx.Err(), f.Close()); err != nil {
		return Bundle{}, err
	}
	if themes != nil {
		if err = materializeExitThemes(readCtx, themes, source, filepath.Join(spool, savedThemesName)); err != nil {
			return Bundle{}, err
		}
	}
	dir, err := os.MkdirTemp(root, "exit-")
	if err != nil {
		return Bundle{}, err
	}
	published := false
	defer func() {
		if !published {
			os.RemoveAll(dir)
		}
	}()
	for i := range m.Members {
		if err = writeParts(ctx, dir, spool, &m.Members[i], limit); err != nil {
			return Bundle{}, err
		}
	}
	for i := range m.Instance {
		if err = writeParts(ctx, dir, spool, &m.Instance[i], limit); err != nil {
			return Bundle{}, err
		}
	}
	if m.Job == "" {
		m.Job = store.String() + "/" + m.Cutoff.Format(time.RFC3339Nano)
	}
	for _, member := range slices.Concat(m.Members, m.Instance) {
		m.Digests[member.Name] = member.SHA256
	}
	if ctx.Value(indexedBundleKey{}) == true {
		if err = m.writeIndex(dir); err != nil {
			return Bundle{}, err
		}
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return Bundle{}, err
	}
	if len(raw) > maxManifest {
		return Bundle{}, errors.New("exit manifest too large")
	}
	if err = os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0600); err != nil {
		return Bundle{}, err
	}
	published = true
	return Bundle{dir, digest(raw)}, nil
}

func writeParts(ctx context.Context, dir, spool string, m *bundleMember, limit int64) error {
	f, err := os.Open(filepath.Join(spool, m.Name))
	if err != nil {
		return err
	}
	defer f.Close()
	r := bufio.NewReader(f)
	whole := sha256.New()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := r.Peek(1); err == io.EOF {
			break
		} else if err != nil {
			return err
		}
		p := bundleFile{Name: partName(m.Name, len(m.Parts))}
		out, err := os.OpenFile(filepath.Join(dir, p.Name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		h := sha256.New()
		p.Bytes, err = io.Copy(io.MultiWriter(out, h, whole), io.LimitReader(r, limit))
		if err = errors.Join(err, out.Close()); err != nil {
			return err
		}
		p.SHA256 = hex.EncodeToString(h.Sum(nil))
		m.Parts = append(m.Parts, p)
		m.Bytes += p.Bytes
	}
	m.SHA256 = hex.EncodeToString(whole.Sum(nil))
	return nil
}

func readManifest(root *os.Root, store uuid.UUID, receipt string) (bundleManifest, error) {
	var m bundleManifest
	f, err := regularFile(root, "manifest.json")
	if err != nil {
		return m, err
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxManifest+1))
	f.Close()
	if err != nil {
		return m, err
	}
	if len(raw) > maxManifest || digest(raw) != receipt {
		return m, ErrInvalidBundle
	}
	if err = json.Unmarshal(raw, &m); err != nil {
		return m, ErrInvalidBundle
	}
	canonical, _ := json.Marshal(m)
	members := len(bundleCodecs) + 2
	if (m.FormatVersion != FormatVersion && m.FormatVersion != exportzip.IndexedVersion) || m.SchemaVersion != schemaversion.Head || m.Job == "" || len(m.Digests) != members+len(m.Instance) {
		return m, ErrInvalidBundle
	}
	for _, member := range slices.Concat(m.Members, m.Instance) {
		if m.Digests[member.Name] != member.SHA256 {
			return m, ErrInvalidBundle
		}
	}
	if !bytes.Equal(raw, canonical) || m.Format != bundleFormat || store == uuid.Nil || m.Store != store || len(m.Members) != members || m.PartBytes < 1 || m.PartBytes > partBytes || m.Cutoff.IsZero() || m.Cutoff.Location() != time.UTC || m.Cutoff.Nanosecond()%1000 != 0 {
		return m, ErrInvalidBundle
	}
	if m.FormatVersion == exportzip.IndexedVersion {
		if err = m.expandIndex(root); err != nil {
			return m, err
		}
	} else if m.Index != nil {
		return m, ErrInvalidBundle
	}
	return m, nil
}

// RestoreBundle accepts an offline PG target. It has no Bridge, queue,
// payment, mail or object client. Verify and privately spool every volume
// before opening one insert-only transaction. newObjects must be an unused
// path in an exclusively owned offline directory, never a live bucket. Do not
// enable this generation unless restore succeeds. On uncertain commit retain
// its private bytes for reconciliation rather than deleting referenced data.
func RestoreBundle(ctx context.Context, db *pgxpool.Pool, store uuid.UUID, b Bundle, newObjects string) error {
	root, err := os.OpenRoot(b.Directory)
	if err != nil {
		return err
	}
	defer root.Close()
	m, err := readManifest(root, store, b.ManifestSHA256)
	if err != nil {
		return err
	}
	if m.MoveChallenge != MoveChallenge(ctx) || m.MoveChallenge != "" && ctx.Value(instanceModeKey{}) != true {
		return ErrInvalidBundle
	}
	spool, err := os.MkdirTemp("", "merqa-restore-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(spool)
	full, _ := ctx.Value(instanceModeKey{}).(bool)
	flat, libraryFiles, err := libraryLayout(root, m, full)
	if err != nil {
		return err
	}
	files := 1 + libraryFiles
	if m.Index != nil {
		files += m.Index.Pages
	}
	codecs := bundleCodecs
	for i, member := range m.Members {
		name, relation := reviewName, reviewRelations
		if i < len(codecs) {
			name, relation = codecs[i].name, codecs[i].relation
		} else if i == len(codecs) {
			name, relation = savedThemesName, savedThemesRelations
		}
		if member.Name != name || member.Relation != relation || member.Rows < 0 || len(member.Parts) == 0 {
			return ErrInvalidBundle
		}
		if err = verifyParts(ctx, root, spool, member, m.PartBytes); err != nil {
			return inMember(member.Name, err)
		}
		files += len(member.Parts)
	}
	if full && len(m.Instance) != len(instanceTables) || !full && len(m.Instance) != 0 {
		return ErrInvalidBundle
	}
	for i, member := range m.Instance {
		table := instanceTables[i]
		if member.Relation != table || member.Name != instanceName(table) || member.Rows < 0 || len(member.Parts) == 0 {
			return ErrInvalidBundle
		}
		if err = verifyParts(ctx, root, spool, member, m.PartBytes); err != nil {
			return err
		}
		files += len(member.Parts)
	}
	entries, err := root.Open(".")
	if err != nil {
		return err
	}
	defer entries.Close()
	names, err := entries.Readdirnames(files + 1)
	if err != nil && err != io.EOF {
		return err
	}
	if len(names) != files {
		return ErrInvalidBundle
	}
	if full {
		if err := validateInstanceSeals(ctx, spool); err != nil {
			return err
		}
	}
	if err := preflightKeys(ctx, spool); err != nil {
		return errors.Join(ErrInvalidBundle, err)
	}
	stage := filepath.Join(spool, "input")
	check := filepath.Join(spool, "check")
	for _, dir := range []string{stage, check, newObjects} {
		if err = os.Mkdir(dir, 0700); err != nil {
			return err
		}
	}
	prepared := false
	defer func() {
		if !prepared {
			os.RemoveAll(newObjects)
		}
	}()
	if err = reviews.PrepareExitRestore(ctx, store, filepath.Join(spool, reviewName), stage, newObjects); err != nil {
		return err
	}
	if len(m.Media) > 0 {
		if err := os.Mkdir(filepath.Join(newObjects, "library"), 0700); err != nil {
			return err
		}
		for i, item := range m.Media {
			if !item.Valid(store) {
				return ErrInvalidBundle
			}
			if err = restoreLibraryItem(ctx, root, newObjects, flat, i, item); err != nil {
				return err
			}
		}
	}
	zipHash := sha256.New()
	if err = reviews.MaterializeExit(ctx, store, stage, privateReviewDir(newObjects), zipHash); err != nil {
		return err
	}
	review := m.Members[len(m.Members)-1]
	if hex.EncodeToString(zipHash.Sum(nil)) != review.SHA256 {
		return ErrInvalidBundle
	}
	themes, err := prepareExitThemes(ctx, sqlc.New(db), store, m.Members[len(codecs)], spool, newObjects)
	if err != nil {
		return err
	}
	tables, err := targetTables(ctx, db)
	if err != nil {
		return err
	}
	err = pgx.BeginTxFunc(ctx, db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		targetID := store
		if change, ok := ctx.Value(identityKey{}).(IdentityChange); ok {
			targetID = change.Target
		}
		if err := lockEmptyTarget(ctx, tx, tables, targetID); err != nil {
			return err
		}
		if err := sqlc.New(tx).SetExitCommerceUTC(ctx); err != nil {
			return err
		}
		if full {
			if err := protectSequences(ctx, tx); err != nil {
				return err
			}
		}
		q := exitrestore.New(tx)

		n, err := q.RestoreExitStore(ctx, exitrestore.RestoreExitStoreParams{StoreID: store, Name: m.Name})
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrNonempty
		}
		// Linking profiles is a checkout action. Replaying it can create a
		// customer or turn an anonymized account order into a guest checkout.
		// Keep FK checks active and restore this trigger in the same transaction.
		const pauseLink = "ALTER TABLE commerce.orders DISABLE TRIGGER link_order_profile"
		const resumeLink = "ALTER TABLE commerce.orders ENABLE TRIGGER link_order_profile"
		if _, err := tx.Exec(ctx, pauseLink); err != nil {
			return err
		}
		for i, member := range m.Members[:len(codecs)] {
			f, err := os.Open(filepath.Join(spool, member.Name))
			if err != nil {
				return err
			}
			err = inMember(member.Name, codecs[i].restore(ctx, q, store, m.Cutoff, f, member.Rows))
			if err = errors.Join(err, f.Close()); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, resumeLink); err != nil {
			return err
		}
		if themes != nil {
			if err := restoreExitThemes(ctx, q, sqlc.New(tx), store, themes, check); err != nil {
				return err
			}
		}
		if err = reviews.RestoreExit(ctx, tx, store, stage); err != nil {
			return err
		}
		n, err = q.RestoreExitReadyMediaUsage(ctx)
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrInvalidBundle
		}
		// Verify the final state of every member, including parents whose
		// children were restored later, before making any of them visible.
		read := sqlc.New(tx)
		for i, member := range m.Members[:len(codecs)] {
			h := sha256.New()
			rows, err := codecs[i].write(ctx, read, store, m.Cutoff, h)
			if err != nil {
				return err
			}
			if rows != member.Rows || hex.EncodeToString(h.Sum(nil)) != member.SHA256 {
				return &MemberError{Member: member.Name, Reason: "the restored rows read back differently from the bundle"}
			}
		}
		sources, err := reviewSources(ctx, read, store)
		if err != nil {
			return err
		}
		if sources != m.ReviewSources {
			return ErrInvalidBundle
		}
		rows, err := reviews.StageExit(ctx, tx, store, check)
		if err != nil {
			return err
		}
		if rows != review.Rows {
			return ErrInvalidBundle
		}
		for _, name := range []string{"reviews.json", "reviews.csv"} {
			actual, err := reviewStageDigest(check, name)
			if err != nil {
				return err
			}
			want, err := reviewStageDigest(stage, name)
			if err != nil {
				return err
			}
			if actual != want {
				return ErrInvalidBundle
			}
		}
		if err := q.AdvanceCustomIdentitySequences(ctx); err != nil {
			return err
		}
		if err := restoreInstance(ctx, tx, spool, m.Instance); err != nil {
			return err
		}
		if err := q.RebuildMetafieldFilters(ctx); err != nil {
			return err
		}
		actualMedia, err := mediaInventory(ctx, tx, store, m.Cutoff)
		if err != nil {
			return err
		}
		for i := range actualMedia {
			if i < len(m.Media) && strings.HasPrefix(actualMedia[i].Key, "stores/") {
				actualMedia[i].Size = m.Media[i].Size
			}
		}
		if !slices.Equal(actualMedia, m.Media) {
			return ErrInvalidBundle
		}
		if keys, ok := ctx.Value(restoreKeyContext{}).(restoreKeys); ok {
			if err := resealArchive(ctx, q, keys, m.Sealing["STOREFRONT_SEALING_PUBLIC_KEY"]); err != nil {
				return err
			}
		}
		if full {
			if err := q.DiscardPendingFormMail(ctx); err != nil {
				return err
			}
			if err := restoreSequences(ctx, tx, m.Sequences); err != nil {
				return err
			}
		}
		mode := "keep"
		if change, ok := ctx.Value(identityKey{}).(IdentityChange); ok {
			if err := q.DropActivePaymentGrants(ctx); err != nil {
				return err
			}
			if err := change.Apply(ctx, tx, store, change.Target); err != nil {
				return err
			}
			mode = "new"
			for i := range m.Media {
				m.Media[i].Key = strings.Replace(m.Media[i].Key, "/"+store.String()+"/", "/"+change.Target.String()+"/", 1)
			}
		}
		report := RestoreReport{Source: store, Digests: m.Digests, Media: m.Media, Objects: newObjects, DiscardedMail: m.DiscardedMail, DiscardedWebhooks: m.DiscardedWebhooks, RequiresReauthorization: mode == "new", TargetKeys: map[string]string{}}
		if full && mode == "keep" {
			report.RebuiltPaymentTasks, err = q.RebuildPaymentRechecks(ctx)
			if err != nil {
				return err
			}
		}
		for _, slot := range []struct {
			name string
			key  any
		}{{"SEALING_KEY", restoreKeyContext{}}, {"PAYMENTS_SEALING_KEY", paymentKeysKey{}}} {
			if keys, ok := ctx.Value(slot.key).(restoreKeys); ok {
				report.TargetKeys[slot.name] = fmt.Sprintf("%x", sha256.Sum256(keys.target[:]))
			}
		}
		receipt, err := json.Marshal(report)
		if err != nil {
			return err
		}
		if err := q.QuarantinePurchases(ctx); err != nil {
			return err
		}
		if err := q.RecordStoreRestore(ctx, exitrestore.RecordStoreRestoreParams{Job: m.Job, ManifestSha256: b.ManifestSHA256, IdentityMode: mode, Report: receipt}); err != nil {
			return err
		}
		prepared = true
		return nil
	})
	// A rejected COMMIT must discard its staged private bytes. On an unknown
	// commit (e.g. a lost connection) keep them private for reconciliation:
	// deleting them could corrupt a target that actually committed.
	var rejected *pgconn.PgError
	if errors.Is(err, pgx.ErrTxCommitRollback) || errors.As(err, &rejected) && rejected.Severity == "ERROR" && rejected.Code != "40003" && rejected.Code != "08007" {
		prepared = false
	}
	return err
}

func regularFile(root *os.Root, name string) (*os.File, error) {
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil, ErrInvalidBundle
	}
	return f, nil
}

func verifyParts(ctx context.Context, root *os.Root, spool string, m bundleMember, limit int64) error {
	out, err := os.OpenFile(filepath.Join(spool, m.Name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer out.Close()
	whole := sha256.New()
	var total int64
	for i, p := range m.Parts {
		if err := ctx.Err(); err != nil {
			return err
		}
		if p.Name != partName(m.Name, i) || p.Bytes <= 0 || p.Bytes > limit || (i < len(m.Parts)-1 && p.Bytes != limit) {
			return ErrInvalidBundle
		}
		f, err := regularFile(root, p.Name)
		if err != nil {
			return err
		}
		h := sha256.New()
		n, err := io.Copy(io.MultiWriter(out, h, whole), io.LimitReader(f, p.Bytes+1))
		f.Close()
		if err != nil {
			return err
		}
		if n != p.Bytes || hex.EncodeToString(h.Sum(nil)) != p.SHA256 {
			return ErrInvalidBundle
		}
		total += n
	}
	if total != m.Bytes || hex.EncodeToString(whole.Sum(nil)) != m.SHA256 {
		return ErrInvalidBundle
	}
	return out.Sync()
}
