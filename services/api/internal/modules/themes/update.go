package themes

import (
	"bytes"
	"context"
	"errors"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
	"tabcommerce.io/themeproto/settings"
)

var (
	ErrNoLineage = errors.New("the theme has no official release base")
	ErrUpToDate  = errors.New("no newer eligible version is available")
)

// UpdateReport is an update's new theme and what it carried over.
type UpdateReport struct {
	Theme       Theme
	FromVersion string
	ToVersion   string
	// Merchant code edits kept and left out, and customization documents
	// reset to the starter's because they no longer validated.
	KeptCodeEdits       []string
	DroppedCodeEdits    []string
	ResetCustomizations []string
}

// UpgradeConflictError rejects an upgrade that would discard merchant code.
type UpgradeConflictError struct{ Paths []string }

func (e *UpgradeConflictError) Error() string {
	return "the theme update conflicts with custom code; resolve these files before updating"
}

// Update creates a validated unpublished copy. Merchant code is never discarded.
func (s *Service) Update(ctx context.Context, storeID, themeID uuid.UUID) (UpdateReport, error) {
	return s.UpdateToRelease(ctx, storeID, themeID, uuid.Nil, "en")
}

func (s *Service) UpdateToRelease(ctx context.Context, storeID, themeID, expected uuid.UUID, locale string) (UpdateReport, error) {
	ctx = client.WithTenant(ctx, storeID.String())
	q := sqlc.New(s.deps.DB)
	official, err := catalogSource(ctx, q, storeID, themeID)
	if err != nil {
		return UpdateReport{}, err
	}
	var theirs map[string][]byte
	if official.ReleaseID != uuid.Nil {
		if !s.CatalogAvailable(storeID) {
			return UpdateReport{}, ErrCatalogUnavailable
		}

		if theirs, err = s.prepareDirectoryRelease(ctx, storeID, official.EntryID, expected, 0, official.InstalledSequence); err != nil {
			return UpdateReport{}, err
		}
		original := official.ReleaseID
		official, err = catalogSource(ctx, q, storeID, themeID)
		if err != nil {
			return UpdateReport{}, err
		}
		if official.ReleaseID != original {
			return UpdateReport{}, ErrCatalogChanged
		}
		if !official.CanUpdate {
			return UpdateReport{}, ErrUpToDate
		}
		if expected != uuid.Nil && expected != official.CurrentReleaseID {
			return UpdateReport{}, ErrCatalogChanged
		}
	} else {
		if expected != uuid.Nil {
			return UpdateReport{}, ErrNoLineage
		}
		theirs, err = s.starterFiles()
		if err != nil {
			return UpdateReport{}, err
		}
		if err := s.storeAssets(theirs); err != nil {
			return UpdateReport{}, err
		}
		if err := s.StageFiles(ctx, storeID, theirs); err != nil {
			return UpdateReport{}, err
		}
	}
	theirsSums := map[string]string{}
	for p, body := range theirs {
		theirsSums[p] = hexSum(sumOf(body))
	}
	for range 3 {
		report, err := s.updateAttempt(ctx, storeID, themeID, official, theirs, theirsSums, locale)
		if !errors.Is(err, errThemeSnapshotChanged) {
			return report, err
		}
	}
	return UpdateReport{}, ErrUploadConflict
}

func updatedName(locale, name string) string {
	switch locale {
	case "de":
		return derivedName("Aktualisierte Kopie von ", name)
	case "es":
		return derivedName("Copia actualizada de ", name)
	case "fr":
		return derivedName("Copie mise à jour de ", name)
	case "zh-CN":
		return derivedName("更新后的副本 · ", name)
	default:
		return derivedName("Updated copy of ", name)
	}
}

// updateAttempt merges and validates the update against one version of the
// source with no transaction open, then creates the copy in one short
// transaction if the source is still that version.
func (s *Service) updateAttempt(ctx context.Context, storeID, themeID uuid.UUID, official sqlc.StoreThemeCatalogSourcesRow, theirs map[string][]byte, theirsSums map[string]string, locale string) (UpdateReport, error) {
	snap, err := s.snapshot(ctx, storeID, themeID)
	if err != nil {
		return UpdateReport{}, err
	}
	source := snap.theme
	base := map[string]string{}
	fromVersion := source.StarterVersion.String
	q := sqlc.New(s.deps.DB)
	if official.ReleaseID != uuid.Nil {
		// The installed release's files never change; the catalog itself is
		// checked again under the locks.
		rows, err := q.ListOfficialThemeFiles(ctx, sqlc.ListOfficialThemeFilesParams{EntryID: official.EntryID, ReleaseID: official.ReleaseID})
		if err != nil {
			return UpdateReport{}, err
		}
		for _, f := range rows {
			base[f.Path] = hexSum(f.Sha256)
		}
		fromVersion = official.InstalledVersion
	} else {
		if !source.StarterVersion.Valid {
			return UpdateReport{}, ErrNoLineage
		}
		if bytes.Equal(source.StarterRelease, s.digest) {
			return UpdateReport{}, ErrUpToDate
		}
		rows, err := q.ListStarterReleaseFiles(ctx, source.StarterRelease)
		if err != nil {
			return UpdateReport{}, err
		}
		for _, f := range rows {
			base[f.Path] = hexSum(f.Sha256)
		}
	}
	if len(base) == 0 {
		return UpdateReport{}, ErrRevisionIncomplete
	}
	ours := map[string]string{}
	oursFiles := map[string]sqlc.ListThemeFilesRow{}
	for _, f := range snap.files {
		ours[f.Path] = hexSum(f.Sha256)
		oursFiles[f.Path] = f
	}
	oursDocs := snap.docs

	plan := merge(base, ours, theirsSums)
	if len(plan.conflicts) > 0 {
		return UpdateReport{}, &UpgradeConflictError{Paths: plan.conflicts}
	}
	validate := func() (memTheme, []themeproto.Issue, error) {
		mem := plan.assemble(oursDocs, theirs)
		// Merchant values carried over unchanged render as defaults where
		// they no longer fit; they never block or reset the update.
		issues, err := mem.validate(ctx)
		return mem, settings.WithoutUnchangedSettingIssues(issues, mem.docs, oursDocs), err
	}
	mem, issues, err := validate()
	if err != nil {
		return UpdateReport{}, err
	}
	if len(issues) > 0 && len(plan.keptCode) > 0 {
		return UpdateReport{}, &UpgradeConflictError{Paths: append([]string(nil), plan.keptCode...)}
	}
	var reset []string
	for len(issues) > 0 {
		before := len(reset)
		for _, issue := range issues {
			p := issue.Path
			if isCustomization(p) && plan.files[p] == fromOurs && ours[p] != theirsSums[p] {
				plan.take(p, fromTheirs, nil, theirsSums)
				reset = append(reset, p)
			}
		}
		if len(reset) == before {
			return UpdateReport{}, &InvalidError{Issues: issues}
		}
		mem, issues, err = validate()
		if err != nil {
			return UpdateReport{}, err
		}
	}
	sort.Strings(reset)

	var m manifest
	for _, p := range unionPaths(ours, theirsSums) {
		switch plan.files[p] {
		case fromOurs:
			m.paths, m.sums, m.sizes = append(m.paths, p), append(m.sums, oursFiles[p].Sha256), append(m.sizes, oursFiles[p].Size)
		case fromTheirs:
			m.paths, m.sums, m.sizes = append(m.paths, p), append(m.sums, sumOf(theirs[p])), append(m.sizes, int32(len(theirs[p])))
		}
	}

	var report UpdateReport
	err = s.inTx(ctx, storeID, func(q *sqlc.Queries) error {
		// Locks every theme of the store, so the source cannot be saved
		// while the copy is written.
		existing, err := q.LockStoreThemes(ctx)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(existing, func(t sqlc.Theme) bool { return t.ID == themeID })
		if i < 0 {
			return ErrNotFound
		}
		if existing[i].Version != source.Version {
			return errThemeSnapshotChanged
		}
		if len(existing) >= MaxThemesPerStore {
			return ErrLibraryFull
		}
		if official.ReleaseID != uuid.Nil {
			target, err := q.CatalogInstallTarget(ctx, official.EntryID)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrCatalogChanged
			}
			if err != nil {
				return err
			}
			if target.ReleaseID != official.CurrentReleaseID || target.Generation != official.Generation {
				return ErrCatalogChanged
			}
			currentSource, err := catalogSource(ctx, q, storeID, themeID)
			if err != nil {
				return err
			}
			if currentSource.ReleaseID != official.ReleaseID || !currentSource.CanUpdate {
				return ErrCatalogChanged
			}
		} else {
			// A legacy mapping may have appeared while this update was preparing.
			currentSource, err := catalogSource(ctx, q, storeID, themeID)
			if err != nil {
				return err
			}
			if currentSource.ReleaseID != uuid.Nil {
				return ErrCatalogChanged
			}
		}
		version := s.deps.Starter.Version
		params := sqlc.CreateThemeParams{Name: updatedName(locale, source.Name), Role: "unpublished"}
		if official.ReleaseID != uuid.Nil {
			version = official.CurrentVersion
			params.CatalogEntryID = catalogUUID(official.EntryID)
			params.CatalogReleaseID = catalogUUID(official.CurrentReleaseID)
		} else {
			if err := recordRelease(ctx, q, s.digest, version, manifestOf(theirs)); err != nil {
				return err
			}
			params.StarterRelease = s.digest
			params.StarterVersion = pgtype.Text{String: version, Valid: true}
		}
		t, err := q.CreateTheme(ctx, params)
		if err != nil {
			return err
		}
		if err := s.writeManifest(ctx, q, storeID, t.ID, m, mem.docs); err != nil {
			return err
		}
		if err := recordOrigin(ctx, q, storeID, t.ID, source.ID, uuid.Nil); err != nil {
			return err
		}
		if err := q.CopyThemePlacements(ctx, sqlc.CopyThemePlacementsParams{TargetID: t.ID, SourceID: source.ID}); err != nil {
			return err
		}
		if err := recordRevision(ctx, q, storeID, t.ID, "update"); err != nil {
			return err
		}
		nextSource, err := catalogSource(ctx, q, storeID, t.ID)
		if err != nil {
			return err
		}
		report = UpdateReport{Theme: applyCatalogSource(s.toTheme(t), nextSource, s.CatalogAvailable(storeID)), FromVersion: fromVersion, ToVersion: version,
			KeptCodeEdits: plan.keptCode, DroppedCodeEdits: plan.droppedCode, ResetCustomizations: reset}
		return nil
	})
	return report, err
}

// side is where a file of an updated theme comes from.
type side int

const (
	fromOurs side = iota + 1
	fromTheirs
)

// mergePlan is a three-way merge of a theme onto a new starter build. files
// maps each path of the result to its side; a path that is not there is not
// in the result.
type mergePlan struct {
	files       map[string]side
	keptCode    []string // merchant code edits carried over
	droppedCode []string // always empty; retained for response compatibility
	conflicts   []string
}

// isCustomization reports the documents the editor and content saves write
// (architecture §4.2). Everything else in a theme is code.
func isCustomization(p string) bool {
	switch {
	case strings.HasPrefix(p, "templates/") && path.Ext(p) == ".json",
		strings.HasPrefix(p, "sections/") && path.Ext(p) == ".json",
		p == "config/settings_data.json", p == "config/checkout.json", p == "config/accounts.json",
		strings.HasPrefix(p, "config/content.") && path.Ext(p) == ".json":
		return true
	}
	return false
}

// merge plans the updated theme from the release it was installed from
// (base), the theme now (ours) and the new starter (theirs), each path →
// sha256. A file only one side changed takes that side; when both changed,
// customizations keep ours and code conflicts reject the operation.
func merge(base, ours, theirs map[string]string) mergePlan {
	plan := mergePlan{files: map[string]side{}}
	var edits []string
	for _, p := range unionPaths(base, ours, theirs) {
		b, o, t := base[p], ours[p], theirs[p]
		var from side
		switch {
		case o == t, t == b:
			from = fromOurs
		case o == b:
			from = fromTheirs
		case isCustomization(p):
			from = fromOurs
		default:
			plan.conflicts = append(plan.conflicts, p)
			from = fromOurs
		}
		if !isCustomization(p) && o != b && o != t {
			edits = append(edits, p)
		}
		plan.take(p, from, ours, theirs)
	}
	plan.keptCode = edits
	return plan
}

// take sets p to come from one side, or leaves it out when that side has no
// such file.
func (m *mergePlan) take(p string, from side, ours, theirs map[string]string) {
	present := ours
	if from == fromTheirs {
		present = theirs
	}
	if _, ok := present[p]; ok {
		m.files[p] = from
	} else {
		delete(m.files, p)
	}
}

func unionPaths(sets ...map[string]string) []string {
	seen := map[string]bool{}
	var out []string
	for _, set := range sets {
		for p := range set {
			if !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	sort.Strings(out)
	return out
}

// assemble is the planned theme in memory for validation: document bodies
// from their side, plus asset paths.
func (m *mergePlan) assemble(oursDocs, theirs map[string][]byte) memTheme {
	mem := memTheme{docs: map[string][]byte{}, assets: map[string]bool{}}
	for p, from := range m.files {
		switch {
		case themeproto.IsAsset(p):
			mem.assets[p] = true
		case from == fromOurs:
			mem.docs[p] = oursDocs[p]
		default:
			mem.docs[p] = theirs[p]
		}
	}
	return mem
}
