package themes

import (
	"fmt"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/themes"
	platformhttp "tabcommerce.io/platform/http"
)

type ThemeCatalogSource struct {
	EntryID          uuid.UUID  `json:"entry_id"`
	ReleaseID        uuid.UUID  `json:"release_id"`
	InstalledVersion string     `json:"installed_version"`
	UpdateReleaseID  *uuid.UUID `json:"update_release_id,omitempty"`
	Generation       int64      `json:"generation,omitempty"`
	ImageURL         string     `json:"image_url,omitempty"`
	DemoURL          string     `json:"demo_url,omitempty"`
}

type Theme struct {
	CatalogSource   *ThemeCatalogSource `json:"catalog_source,omitempty"`
	ID              uuid.UUID           `json:"id"`
	Name            string              `json:"name"`
	Role            string              `json:"role" enum:"main,unpublished"`
	Version         int64               `json:"version" doc:"Save counter: every save adds one"`
	CreatedAt       time.Time           `json:"created_at"`
	UpdatedAt       time.Time           `json:"updated_at"`
	StarterVersion  *string             `json:"starter_version" nullable:"true" doc:"Starter release the theme was installed from; null when it has none (added before lineage was recorded)"`
	UpdateVersion   *string             `json:"update_version" nullable:"true" doc:"Newer starter release the theme can be updated to with POST /update; null when it is current or has no lineage"`
	SnapshotURL     string              `json:"snapshot_url,omitempty" doc:"Authenticated endpoint for the latest desktop snapshot when ready"`
	SnapshotState   string              `json:"snapshot_state,omitempty" enum:"pending,capturing,ready,failed,unavailable" doc:"Background desktop snapshot status; unavailable when this server takes no previews"`
	SnapshotVersion int64               `json:"snapshot_version,omitempty" doc:"Theme version reflected by the latest desktop snapshot"`
}

type File struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int    `json:"size"`
}

type ThemeWithFiles struct {
	Theme Theme  `json:"theme"`
	Files []File `json:"files"`
}

func ToTheme(t themes.Theme) Theme {
	out := Theme{ID: t.ID, Name: t.Name, Role: t.Role, Version: t.Version, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
		StarterVersion: optional(t.StarterVersion), UpdateVersion: optional(t.UpdateVersion),
		SnapshotState: t.SnapshotState, SnapshotVersion: t.SnapshotVersion}
	if t.HasSnapshot {
		out.SnapshotURL = fmt.Sprintf("/api/v1/themes/%s/snapshot?v=%d", t.ID, t.SnapshotVersion)
	}
	if src := t.CatalogSource; src != nil {
		out.CatalogSource = &ThemeCatalogSource{
			EntryID: src.EntryID, ReleaseID: src.ReleaseID, InstalledVersion: src.InstalledVersion,
			Generation: src.Generation, ImageURL: src.ImageURL, DemoURL: src.DemoURL,
		}
		if src.UpdateReleaseID != uuid.Nil {
			out.CatalogSource.UpdateReleaseID = &src.UpdateReleaseID
		}
	}
	return out
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func toFiles(files []themes.File) []File {
	out := make([]File, 0, len(files))
	for _, f := range files {
		out = append(out, File{Path: f.Path, SHA256: f.SHA256, Size: f.Size})
	}
	return out
}

type themeIDPath struct {
	ThemeID uuid.UUID `path:"theme_id"`
}

type listOutput struct {
	Body platformhttp.Envelope[[]Theme]
}

type themeOutput struct {
	Body platformhttp.Envelope[Theme]
}

type createdThemeOutput struct {
	Status int
	Body   platformhttp.Envelope[Theme]
}

type themeFilesOutput struct {
	Body platformhttp.Envelope[ThemeWithFiles]
}

type createInput struct {
	Body struct {
		Source string `json:"source" enum:"starter" doc:"Only the Project W starter theme for now"`
		Name   string `json:"name,omitempty" maxLength:"100"`
	}
}

type renameInput struct {
	ThemeID uuid.UUID `path:"theme_id"`
	Body    struct {
		Name string `json:"name" minLength:"1" maxLength:"100"`
	}
}

type copyInput struct {
	ThemeID uuid.UUID `path:"theme_id"`
	Body    struct {
		Name string `json:"name,omitempty" maxLength:"100"`
	}
}

type publishInput struct {
	ThemeID uuid.UUID `path:"theme_id"`
	Body    themes.PublishRequest
}
type publicationReviewInput struct {
	ThemeID    uuid.UUID `path:"theme_id"`
	RevisionID uuid.UUID `query:"revision"`
}
type publicationInput struct {
	OperationID uuid.UUID `path:"operation_id"`
}
type publicationReviewOutput struct {
	Body platformhttp.Envelope[themes.PublicationReview]
}
type publicationOutput struct {
	Body platformhttp.Envelope[themes.Publication]
}

type FileChange struct {
	Path           string  `json:"path" minLength:"1" maxLength:"200"`
	Content        *string `json:"content,omitempty" doc:"New content; omit together with delete=true to remove the file"`
	Delete         bool    `json:"delete,omitempty"`
	ExpectedSHA256 string  `json:"expected_sha256" pattern:"^([0-9a-f]{64})?$" doc:"Hash the editor last read; empty when creating the file"`
}

type themeSaveInput struct {
	ThemeID uuid.UUID `path:"theme_id"`
	Body    struct {
		Files []FileChange `json:"files" minItems:"1" maxItems:"100"`
	}
}

// ThemeUpdate is an updated copy of a theme and what it carried over.
type ThemeUpdate struct {
	Theme               Theme    `json:"theme" doc:"The new unpublished theme"`
	FromVersion         string   `json:"from_version"`
	ToVersion           string   `json:"to_version"`
	KeptCodeEdits       []string `json:"kept_code_edits" doc:"Paths of code edits carried into the new theme"`
	DroppedCodeEdits    []string `json:"dropped_code_edits" doc:"Paths of code edits left out because the starter changed the same code or they no longer validate; the source theme keeps them"`
	ResetCustomizations []string `json:"reset_customizations" doc:"Templates and settings reset to the starter's because they no longer validate; the source theme keeps them"`
}

func toUpdate(r themes.UpdateReport) ThemeUpdate {
	list := func(paths []string) []string {
		if paths == nil {
			return []string{}
		}
		return paths
	}
	return ThemeUpdate{Theme: ToTheme(r.Theme), FromVersion: r.FromVersion, ToVersion: r.ToVersion,
		KeptCodeEdits: list(r.KeptCodeEdits), DroppedCodeEdits: list(r.DroppedCodeEdits), ResetCustomizations: list(r.ResetCustomizations)}
}

type updateOutput struct {
	Status int
	Body   platformhttp.Envelope[ThemeUpdate]
}
