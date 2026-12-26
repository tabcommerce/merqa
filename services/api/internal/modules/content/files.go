package content

import (
	"context"
	"encoding/json"
	"io"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

const MaxFileBytes = 20 << 20

type FileReference struct {
	ID    int64  `json:"id"`
	Kind  string `json:"kind" enum:"product,page,article"`
	Title string `json:"title"`
}

type FileEntry struct {
	DeliveryStatus string          `json:"delivery_status,omitempty"`
	DeliveryError  string          `json:"delivery_error,omitempty"`
	References     []FileReference `json:"references"`
	ID             int64           `json:"id"`
	Name           string          `json:"name"`
	Filename       string          `json:"filename"`
	MimeType       string          `json:"mime_type"`
	URL            string          `json:"url"`
	PreviewURL     string          `json:"preview_url"`
	AltText        string          `json:"alt_text"`
	Size           *int64          `json:"size"`
	Width          int             `json:"width"`
	Height         int             `json:"height"`
	CreatedAt      string          `json:"created_at"`
	Version        string          `json:"version"`
}
type FileInput struct {
	Name    string `json:"name" minLength:"1" maxLength:"200"`
	AltText string `json:"alt_text" maxLength:"2000"`
}
type FileList struct {
	Items []FileEntry `json:"items"`
	Total int         `json:"total"`
	Pages int         `json:"pages"`
}

func (s *Service) ListFiles(ctx context.Context, store uuid.UUID, q, kind, sort string, page, per int) (FileList, error) {
	return readFiles(ctx, sqlc.New(s.deps.DB), sqlc.ReadMediaLibraryParams{Kind: kind, Search: q, Sort: sort, PageOffset: int64(page-1) * int64(per), PageSize: int32(per)})
}
func readFiles(ctx context.Context, queries *sqlc.Queries, in sqlc.ReadMediaLibraryParams) (FileList, error) {
	row, err := queries.ReadMediaLibrary(ctx, in)
	if err != nil {
		return FileList{}, err
	}
	out := FileList{Total: int(row.Total), Pages: int((row.Total + int64(in.PageSize) - 1) / int64(in.PageSize))}
	if err = json.Unmarshal(row.Items, &out.Items); err != nil {
		return FileList{}, err
	}
	return out, nil
}
func (s *Service) GetFile(ctx context.Context, store uuid.UUID, id int64) (FileEntry, error) {
	out, err := readFiles(ctx, sqlc.New(s.deps.DB), sqlc.ReadMediaLibraryParams{FileID: id, PageSize: 1})
	if err != nil {
		return FileEntry{}, err
	}
	if id < 1 || len(out.Items) == 0 {
		return FileEntry{}, &adminerr.Error{Status: 404, Message: "File not found."}
	}
	return out.Items[0], nil
}
func (s *Service) SaveFile(ctx context.Context, a audit.Actor, id int64, version string, in FileInput) (FileEntry, error) {
	rev, err := strconv.ParseInt(version, 10, 64)
	var before, after FileEntry
	if err != nil {
		err = &adminerr.ConflictError{}
	} else {
		err = pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
			q := sqlc.New(tx)
			args := sqlc.ReadMediaLibraryParams{FileID: id, PageSize: 1}
			old, err := readFiles(ctx, q, args)
			if err != nil {
				return err
			}
			if id <= 0 || len(old.Items) == 0 {
				return &adminerr.Error{Status: 404, Message: "File not found."}
			}
			before = old.Items[0]
			altChanged := before.AltText != in.AltText
			if altChanged {
				// Serialize with catalog writers that copy the file into new references.
				if err := q.LockNativeCatalogWrites(ctx); err != nil {
					return err
				}
			}
			count, err := q.UpdateMediaMetadata(ctx, sqlc.UpdateMediaMetadataParams{FileID: id, ExpectedVersion: rev, Name: in.Name, AltText: in.AltText})
			if err != nil {
				return err
			}
			if count == 0 {
				return &adminerr.ConflictError{}
			}
			if altChanged {
				if err := q.SyncMediaAltText(ctx, id); err != nil {
					return err
				}
			}
			saved, err := readFiles(ctx, q, args)
			if err != nil {
				return err
			}
			after = saved.Items[0]
			return nil
		})
	}
	s.deps.Audit.Record(ctx, a, audit.Write{Action: "file.update", ResourceType: "file", ResourceID: adminerr.ID(id), Request: in, Before: fileSummary(before), After: fileSummary(after)}, err)
	return after, err
}
func (s *Service) DeleteFile(ctx context.Context, a audit.Actor, id int64, version string) error {
	err := s.deps.Library.Delete(ctx, a.StoreID, id, version)
	s.deps.Audit.Record(ctx, a, audit.Write{Action: "file.delete", ResourceType: "file", ResourceID: adminerr.ID(id)}, err)
	return err
}
func (s *Service) UploadFile(ctx context.Context, a audit.Actor, name, mime, key string, body io.ReadSeeker, size int64) (FileEntry, error) {
	id, err := s.deps.Library.UploadReader(ctx, a.StoreID, name, mime, key, body, size)
	return s.uploadResult(ctx, a, id, err)
}
func (s *Service) uploadResult(ctx context.Context, a audit.Actor, id int64, err error) (FileEntry, error) {
	var out FileEntry
	if err == nil {
		out, err = s.GetFile(ctx, a.StoreID, id)
	}
	s.deps.Audit.Record(ctx, a, audit.Write{Action: "file.upload", ResourceType: "file", ResourceID: adminerr.ID(id), After: fileSummary(out)}, err)
	return out, err
}
func fileSummary(e FileEntry) any {
	return map[string]any{"name": e.Name, "alt_text": e.AltText, "filename": e.Filename, "version": e.Version}
}

func (s *Service) ImportFile(ctx context.Context, a audit.Actor, url, key string) (FileEntry, error) {
	id, err := s.deps.Library.Import(ctx, a.StoreID, url, key)
	return s.uploadResult(ctx, a, id, err)
}
