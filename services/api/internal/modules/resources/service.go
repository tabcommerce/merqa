package resources

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"io"
	"math"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/modules/media"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// Kinds a picker can search.
var Kinds = []string{"product", "collection", "page", "menu", "image", "article", "blog"}

// MaxUploadBytes limits picker image uploads. Browsers downscale first
// (long edge 2560 px, architecture §2.1).
const MaxUploadBytes = 20 << 20

var (
	ErrUnsupported = errors.New("only PNG, JPEG, WebP and GIF images can be uploaded")
)

type Deps struct {
	DB      *pgxpool.Pool
	Library *media.Library
}

type Service struct {
	deps Deps
}

func New(deps Deps) *Service {
	return &Service{deps: deps}
}

// Summary describes one resource for a picker.
type Summary struct {
	Kind     string `json:"kind" enum:"product,collection,page,menu,image,article,blog"`
	ID       string `json:"id"`
	Title    string `json:"title"`
	Subtitle string `json:"subtitle"`
	// URL is the storefront path of products, collections, pages, articles
	// and the blog.
	URL string `json:"url,omitempty"`
	// ImageURL is a small thumbnail, straight from the media origin.
	ImageURL string `json:"image_url,omitempty"`
}

type Ref struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

func (s *Service) Search(ctx context.Context, storeID uuid.UUID, kind, query string, page int) ([]Summary, bool, error) {
	const size = 20
	if page < 1 || page > math.MaxInt64/size {
		return []Summary{}, false, nil
	}
	rows, err := s.picker(ctx, sqlc.ReadPickerResourcesParams{Kind: kind, Search: strings.TrimSpace(query), PageSize: size + 1, PageOffset: int64(page-1) * size, Refs: []byte("[]")})
	return rows[:min(len(rows), size)], len(rows) > size, err
}

func (s *Service) Lookup(ctx context.Context, storeID uuid.UUID, refs []Ref) ([]Summary, error) {
	if len(refs) == 0 {
		return []Summary{}, nil
	}
	raw, err := json.Marshal(refs)
	if err != nil {
		return nil, err
	}
	return s.picker(ctx, sqlc.ReadPickerResourcesParams{Refs: raw, PageSize: int32(len(refs))})
}

func (s *Service) picker(ctx context.Context, args sqlc.ReadPickerResourcesParams) ([]Summary, error) {
	rows, err := sqlc.New(s.deps.DB).ReadPickerResources(ctx, args)
	if err != nil {
		return nil, err
	}
	result := make([]Summary, 0, len(rows))
	for _, r := range rows {
		result = append(result, Summary{Kind: r.RKind, ID: r.RID, Title: html.UnescapeString(r.Title), Subtitle: html.UnescapeString(r.Subtitle), URL: r.Url, ImageURL: r.ImageUrl})
	}
	return result, nil
}

var uploadTypes = map[string]bool{"image/png": true, "image/jpeg": true, "image/webp": true, "image/gif": true}

func (s *Service) Upload(ctx context.Context, storeID uuid.UUID, filename, contentType string, body io.ReadSeeker, size int64) (Summary, error) {
	if !uploadTypes[contentType] {
		return Summary{}, ErrUnsupported
	}
	id, err := s.deps.Library.UploadReader(ctx, storeID, filename, contentType, "", body, size)
	if err != nil {
		return Summary{}, err
	}
	rows, err := s.Lookup(ctx, storeID, []Ref{{Kind: "image", ID: strconv.FormatInt(id, 10)}})
	if err != nil {
		return Summary{}, err
	}
	if len(rows) == 0 {
		return Summary{}, errors.New("uploaded image unavailable")
	}
	return rows[0], nil
}
