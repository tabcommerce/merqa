package themes

import (
	"bytes"
	"context"
	"errors"
	"sort"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
	"tabcommerce.io/themeproto/settings"
)

// MaxChangesPerSave bounds one save request.
const MaxChangesPerSave = 100

// Change is one file write in a save. Content nil deletes the file.
// ExpectedSHA256 is the hash the editor last read ("" = the file must not
// exist yet); any other current hash rejects the whole save.
type Change struct {
	Path           string
	Content        []byte
	ExpectedSHA256 string
}

// Save applies changes to a theme: per-file compare-and-swap and full-theme
// validation with no transaction open, then one short transaction that writes
// only if the theme is still the version validated, and bumps it. Saving the
// live theme publishes immediately (architecture §4.2, §4.5).
//
// ponytail: assets cannot be changed through Save; only the starter writes
// assets. Upgrade path: asset uploads with the P1 theme code editor.
func (s *Service) Save(ctx context.Context, storeID, themeID uuid.UUID, changes []Change) (Theme, []File, error) {
	return s.save(ctx, storeID, themeID, changes, "save", nil)
}

// guard runs against the document snapshot the save is validated on.
func (s *Service) save(ctx context.Context, storeID, themeID uuid.UUID, changes []Change, source string, guard func(memTheme) error) (Theme, []File, error) {
	ctx = client.WithTenant(ctx, storeID.String())
	if len(changes) == 0 || len(changes) > MaxChangesPerSave {
		return Theme{}, nil, &InvalidError{Issues: []themeproto.Issue{{Message: "a save holds 1-100 file changes"}}}
	}
	seen := map[string]bool{}
	var issues []themeproto.Issue
	for _, c := range changes {
		if len(c.Content) > themeproto.MaxFileBytes {
			issues = append(issues, themeproto.Issue{Path: c.Path, Message: "file exceeds size limit"})
		}
		if seen[c.Path] {
			issues = append(issues, themeproto.Issue{Path: c.Path, Message: "the same file appears twice in one save"})
		}
		seen[c.Path] = true
		if err := themeproto.ValidatePath(c.Path); err != nil {
			issues = append(issues, themeproto.Issue{Path: c.Path, Message: err.Error()})
		} else if themeproto.IsAsset(c.Path) {
			issues = append(issues, themeproto.Issue{Path: c.Path, Message: "assets cannot be changed in the editor"})
		}
	}
	if len(issues) > 0 {
		return Theme{}, nil, &InvalidError{Issues: issues}
	}
	for _, c := range changes {
		if c.Content != nil {
			if err := s.checkMarketFiles(c.Path); err != nil {
				return Theme{}, nil, err
			}
		}
	}

	// Validate the in-memory candidate without locks. Only accepted bodies need
	// a generation lease; keep that staging result across snapshot retries.
	staged := false
	for range 3 {
		c, err := s.saveCandidate(ctx, storeID, themeID, changes, guard)
		if err != nil {
			return Theme{}, nil, err
		}
		if !staged && len(c.written) > 0 && s.writerObjects() != nil {
			if err := s.stageCandidate(ctx, storeID, c); err != nil {
				if errors.Is(err, errThemeSnapshotChanged) {
					continue
				}
				return Theme{}, nil, err
			}
			staged = true
		}
		saved, files, err := s.commitSave(ctx, storeID, themeID, source, c)
		if !errors.Is(err, errThemeSnapshotChanged) {
			return saved, files, err
		}
	}
	return Theme{}, nil, ErrUploadConflict
}

// Validation can be slow. Refuse a candidate already stale before starting
// storage I/O; commit repeats this check under the theme row lock.
func (s *Service) stageCandidate(ctx context.Context, storeID uuid.UUID, c candidate) error {
	target := c.snapshot.theme
	q := sqlc.New(s.deps.DB)
	current, err := q.GetTheme(ctx, target.ID)
	if err != nil {
		return notFound(err)
	}
	if err := c.checkVersion(ctx, q, current); err != nil {
		return err
	}
	return s.StageFiles(ctx, storeID, c.written)
}

// errThemeSnapshotChanged: the theme changed after the candidate was read and
// validated; the save starts again from the current version.
var errThemeSnapshotChanged = errors.New("the theme changed while the save was validated")

// candidate is a save applied to one version of the theme and validated,
// outside any transaction. commitSave writes it only while that version is
// still the current one.
type candidate struct {
	snapshot themeSnapshot
	changes  []Change
	mem      memTheme
	written  map[string][]byte
	deleted  []string
}

func (s *Service) saveCandidate(ctx context.Context, storeID, themeID uuid.UUID, changes []Change, guard func(memTheme) error) (candidate, error) {
	snap, err := s.snapshot(ctx, storeID, themeID)
	if err != nil {
		return candidate{}, err
	}
	c := candidate{snapshot: snap, changes: changes, mem: memTheme{docs: snap.docs, assets: map[string]bool{}}, written: map[string][]byte{}}
	mem := c.mem
	current := map[string]string{}
	for _, f := range snap.files {
		current[f.Path] = hexSum(f.Sha256)
		if themeproto.IsAsset(f.Path) {
			mem.assets[f.Path] = true
		}
	}
	if guard != nil {
		if err := guard(mem); err != nil {
			return candidate{}, err
		}
	}
	if err := fileConflicts(changes, current); err != nil {
		return candidate{}, err
	}

	// Values stored before a setting value check existed stay saveable
	// (they render as defaults); only new or changed values must pass.
	stored := make(map[string][]byte, len(mem.docs))
	for p, body := range mem.docs {
		stored[p] = body
	}
	for _, ch := range changes {
		if ch.Content == nil {
			if _, exists := mem.docs[ch.Path]; exists {
				delete(mem.docs, ch.Path)
				c.deleted = append(c.deleted, ch.Path)
			}
			continue
		}
		if old, exists := mem.docs[ch.Path]; exists && bytes.Equal(old, ch.Content) {
			continue
		}
		mem.docs[ch.Path] = ch.Content
		c.written[ch.Path] = ch.Content
	}

	// Worker validation also checks the data plan of every JSON template.
	validation, err := mem.validate(ctx)
	if err != nil {
		return candidate{}, err
	}
	if issues := settings.WithoutUnchangedSettingIssues(validation, mem.docs, stored); len(issues) > 0 {
		return candidate{}, &InvalidError{Issues: issues}
	}
	return c, nil
}

// fileConflicts is the per-file compare-and-swap of a save.
func fileConflicts(changes []Change, current map[string]string) error {
	var conflicts []FileConflict
	for _, c := range changes {
		if current[c.Path] != c.ExpectedSHA256 {
			conflicts = append(conflicts, FileConflict{Path: c.Path, Expected: c.ExpectedSHA256, Current: current[c.Path]})
		}
	}
	if len(conflicts) > 0 {
		return &ConflictError{Files: conflicts}
	}
	return nil
}

// checkVersion preserves per-file conflict details when another save won.
func (c candidate) checkVersion(ctx context.Context, q *sqlc.Queries, current sqlc.Theme) error {
	if current.Version == c.snapshot.theme.Version && current.Role == c.snapshot.theme.Role {
		return nil
	}
	files, err := q.ListThemeFiles(ctx, current.ID)
	if err != nil {
		return err
	}
	hashes := make(map[string]string, len(files))
	for _, file := range files {
		hashes[file.Path] = hexSum(file.Sha256)
	}
	if err := fileConflicts(c.changes, hashes); err != nil {
		return err
	}
	return errThemeSnapshotChanged
}

// commitSave writes a validated candidate in one short transaction. Every
// write to an existing theme's files bumps its version, so an unchanged
// version under the theme row lock means the candidate was built from the
// files that are there now.
func (s *Service) commitSave(ctx context.Context, storeID, themeID uuid.UUID, source string, c candidate) (Theme, []File, error) {
	var saved Theme
	var manifest []File
	err := s.inTx(ctx, storeID, func(q *sqlc.Queries) error {
		locked, err := q.LockTheme(ctx, themeID)
		if err != nil {
			return notFound(err)
		}
		if err := c.checkVersion(ctx, q, locked); err != nil {
			return err
		}
		if len(c.written) > 0 {
			if err := s.writeFiles(ctx, q, storeID, themeID, c.written); err != nil {
				return err
			}
		}
		if len(c.deleted) > 0 {
			if err := q.DeleteThemeFiles(ctx, sqlc.DeleteThemeFilesParams{ThemeID: themeID, Paths: c.deleted}); err != nil {
				return err
			}
		}
		t := locked
		if len(c.written)+len(c.deleted) > 0 {
			t, err = q.BumpThemeVersion(ctx, themeID)
			if err != nil {
				return err
			}
			if err = recordRevision(ctx, q, storeID, t.ID, source); err != nil {
				return err
			}
			if t.Role == "main" {
				if err = notifyChanged(ctx, q, t); err != nil {
					return err
				}
			}
		}

		saved = s.toTheme(t)

		for _, f := range c.snapshot.files {
			if c.mem.assets[f.Path] {
				manifest = append(manifest, File{Path: f.Path, SHA256: hexSum(f.Sha256), Size: int(f.Size)})
			}
		}
		for p, body := range c.mem.docs {
			manifest = append(manifest, File{Path: p, SHA256: hexSum(sumOf(body)), Size: len(body)})
		}
		sort.Slice(manifest, func(i, j int) bool { return manifest[i].Path < manifest[j].Path })
		return nil
	})
	return saved, manifest, err
}
