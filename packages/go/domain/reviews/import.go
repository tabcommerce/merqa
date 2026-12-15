package reviews

import (
	"bufio"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Review import files (product-reviews.md "Import"): a CSV in Merqa's columns or a Judge.me export.
// The file is parsed here and never stored; the Admin sends the normalized rows back in batches.

const (
	MaxImportBytes = 5 << 20
	MaxImportRows  = 5000
	MaxImportBatch = 25
)

// ImportProduct names the reviewed product by ID (a product or one of its variants), SKU or handle
// (the first that is set).
type ImportProduct struct {
	ID     int64  `json:"id,omitempty" minimum:"0"`
	SKU    string `json:"sku,omitempty" maxLength:"100"`
	Handle string `json:"handle,omitempty" maxLength:"200"`
}

// ImportRow is one normalized review of an import. The key is the stable hash of the review
// (ImportKey): a row whose key the store already holds is not written again.
type ImportRow struct {
	Line     int           `json:"line" minimum:"0" doc:"The row's line in the uploaded file, for the report"`
	Key      string        `json:"key" pattern:"^[a-f0-9]{64}$"`
	Product  ImportProduct `json:"product"`
	Rating   int           `json:"rating" minimum:"1" maximum:"5"`
	Title    string        `json:"title,omitempty" maxLength:"200"`
	Body     string        `json:"body" minLength:"1" maxLength:"5000"`
	Author   string        `json:"author" minLength:"1" maxLength:"100"`
	Email    string        `json:"email,omitempty" maxLength:"254"`
	Date     string        `json:"date" minLength:"1" maxLength:"40" doc:"When the review was written (RFC 3339 or YYYY-MM-DD)"`
	Verified bool          `json:"verified,omitempty"`
	Reply    string        `json:"reply,omitempty" maxLength:"5000"`
	Photos   []string      `json:"photos,omitempty" maxItems:"5" doc:"Public HTTPS URLs of the review's photos"`
	Source   string        `json:"source,omitempty" enum:"csv,judgeme"`
}

// ImportProblem is one row of the file that was skipped, and why.
type ImportProblem struct {
	Line    int    `json:"line"`
	Field   string `json:"field"`
	Message string `json:"message"`
}

// ImportFile is a parsed upload: the rows that can be imported and the rows that cannot.
type ImportFile struct {
	Format   string          `json:"format" enum:"csv,judgeme"`
	Total    int             `json:"total" doc:"Data rows in the file, including skipped ones"`
	Rows     []ImportRow     `json:"rows"`
	Problems []ImportProblem `json:"problems"`
}

// columns maps a header to the field it fills; the first matching header wins.
var columns = map[string][]string{
	"product_id": {"product_id", "product id", "woo_product_id"},
	"sku":        {"product_sku", "sku"},
	"handle":     {"product_handle", "handle", "product_slug", "slug"},
	"rating":     {"rating", "stars", "score"},
	"title":      {"title", "review_title"},
	"body":       {"body", "review", "content", "review_body", "text"},
	"author":     {"author", "reviewer_name", "reviewer", "name"},
	"email":      {"email", "reviewer_email"},
	"date":       {"date", "review_date", "created_at"},
	"verified":   {"verified", "verified_purchase", "verified_buyer"},
	"reply":      {"reply", "store_reply", "reply_content"},
	"photos":     {"photo_urls", "picture_urls", "photos", "images"},
}

var (
	spaces     = regexp.MustCompile(`\s+`)
	photoSplit = regexp.MustCompile(`[\s,|]+`)
	emailShape = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
	dateLayout = []string{time.RFC3339, "2006-01-02 15:04:05 MST", "2006-01-02 15:04:05", "2006-01-02T15:04:05", "2006-01-02"}
)

// counted reads at most limit+1 bytes and remembers how many it read, so a file over the limit is
// refused rather than parsed truncated.
type counted struct {
	r io.Reader
	n int64
}

func (c *counted) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// ErrImportFile wraps every reason a whole file is refused (not CSV, a missing column, too large).
var ErrImportFile = errors.New("review import file refused")

func refused(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrImportFile}, args...)...)
}

// ParseImport reads a review CSV. A row that cannot be imported becomes a problem and the rest of
// the file is still read; only a file that cannot be read at all is an error (ErrImportFile).
func ParseImport(r io.Reader) (ImportFile, error) {
	src := &counted{r: io.LimitReader(r, MaxImportBytes+1)}
	out, err := parseRecords(src)
	if src.n > MaxImportBytes {
		return ImportFile{}, refused("the file is larger than %d MB; split it", MaxImportBytes>>20)
	}
	return out, err
}

func parseRecords(src io.Reader) (ImportFile, error) {
	reader := csv.NewReader(bufio.NewReader(src))
	reader.FieldsPerRecord = -1
	header, err := reader.Read()
	if err != nil || !utf8.ValidString(strings.Join(header, "")) {
		return ImportFile{}, refused("the file is empty or not a CSV")
	}
	index := map[string]int{}
	for i, h := range header {
		h = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(h, "\ufeff")))
		if _, seen := index[h]; !seen {
			index[h] = i
		}
	}
	col := map[string]int{}
	for field, names := range columns {
		for _, n := range names {
			if i, ok := index[n]; ok {
				col[field] = i
				break
			}
		}
	}
	_, hasProduct := col["product_id"]
	_, hasSKU := col["sku"]
	_, hasHandle := col["handle"]
	for _, required := range []string{"rating", "body", "author", "date"} {
		if _, ok := col[required]; !ok {
			return ImportFile{}, refused("the file has no %s column", required)
		}
	}
	if !hasProduct && !hasSKU && !hasHandle {
		return ImportFile{}, refused("the file has no product_id, product_sku or product_handle column")
	}
	_, curated := index["curated"]
	_, pictures := index["picture_urls"]
	_, reviewer := index["reviewer_name"]
	out := ImportFile{Format: "csv", Rows: []ImportRow{}, Problems: []ImportProblem{}}
	if curated || pictures && reviewer && hasHandle {
		out.Format = "judgeme"
	}
	seen := map[string]int{}
	for {
		line, _ := reader.FieldPos(0)
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			var parse *csv.ParseError
			if errors.As(err, &parse) && parse.Err == csv.ErrFieldCount {
				continue
			}
			return ImportFile{}, refused("the file could not be read as CSV: %s", err.Error())
		}
		line, _ = reader.FieldPos(0)
		get := func(field string) string {
			if i, ok := col[field]; ok && i < len(record) {
				return strings.TrimSpace(record[i])
			}
			return ""
		}
		if strings.Join(record, "") == "" {
			continue
		}
		out.Total++
		if out.Total > MaxImportRows {
			return ImportFile{}, refused("the file has more than %d reviews; split it", MaxImportRows)
		}
		if text := strings.Join(record, ""); !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
			out.Problems = append(out.Problems, ImportProblem{Line: line, Field: "row", Message: "The row is not valid UTF-8 text. Save the file as UTF-8."})
			continue
		}
		row, problem := normalizeRow(line, out.Format, get)
		if problem != nil {
			out.Problems = append(out.Problems, *problem)
			continue
		}
		if first, dup := seen[row.Key]; dup {
			out.Problems = append(out.Problems, ImportProblem{Line: line, Field: "row", Message: fmt.Sprintf("Same review as line %d.", first)})
			continue
		}
		seen[row.Key] = line
		out.Rows = append(out.Rows, row)
	}
	return out, nil
}

func normalizeRow(line int, format string, get func(string) string) (ImportRow, *ImportProblem) {
	bad := func(field, message string) (ImportRow, *ImportProblem) {
		return ImportRow{}, &ImportProblem{Line: line, Field: field, Message: message}
	}
	row := ImportRow{Line: line, Source: format, Title: get("title"), Body: strings.TrimSpace(get("body")), Author: spaces.ReplaceAllString(get("author"), " "), Reply: get("reply")}
	row.Product.SKU, row.Product.Handle = get("sku"), strings.ToLower(get("handle"))
	if id := get("product_id"); id != "" && !(format == "judgeme" && row.Product.Handle != "") {
		n, err := strconv.ParseInt(id, 10, 64)
		if err != nil || n < 1 {
			return bad("product", "Product ID must be a positive number.")
		}
		row.Product.ID = n
	}
	if row.Product.ID == 0 && row.Product.SKU == "" && row.Product.Handle == "" {
		return bad("product", "Name the product by ID, SKU or handle.")
	}
	rating, err := strconv.ParseFloat(get("rating"), 64)
	if err != nil || rating != float64(int(rating)) || rating < 1 || rating > 5 {
		return bad("rating", "Rating must be a whole number from 1 to 5.")
	}
	row.Rating = int(rating)
	if row.Body == "" || utf8.RuneCountInString(row.Body) > 5000 {
		return bad("body", "Review text must be 1 to 5000 characters.")
	}
	if utf8.RuneCountInString(row.Title) > 200 {
		return bad("title", "Title must be at most 200 characters.")
	}
	if row.Author == "" || utf8.RuneCountInString(row.Author) > 100 {
		return bad("author", "Reviewer name must be 1 to 100 characters.")
	}
	if utf8.RuneCountInString(row.Reply) > 5000 {
		return bad("reply", "Reply must be at most 5000 characters.")
	}
	if email := strings.ToLower(get("email")); email != "" {
		if !emailShape.MatchString(email) || len(email) > 254 {
			return bad("email", "Email is not valid.")
		}
		row.Email = email
	}
	raw := get("date")
	var when time.Time
	for _, layout := range dateLayout {
		if when, err = time.Parse(layout, raw); err == nil {
			break
		}
	}
	if err != nil || when.Year() < 1995 || when.After(time.Now().Add(24*time.Hour)) {
		return bad("date", "Use a date like 2025-04-01.")
	}
	row.Date = when.UTC().Format(time.RFC3339)
	switch strings.ToLower(get("verified")) {
	case "1", "true", "yes", "y", "verified", "buyer", "verified buyer":
		row.Verified = true
	}
	for _, url := range photoSplit.Split(get("photos"), -1) {
		if url == "" {
			continue
		}
		if !strings.HasPrefix(strings.ToLower(url), "https://") || len(url) > 2000 {
			return bad("photo_urls", "Photo URLs must start with https://.")
		}
		row.Photos = append(row.Photos, url)
	}
	if len(row.Photos) > 5 {
		return bad("photo_urls", "Use at most five photos per review.")
	}
	row.Key = ImportKey(row)
	return row, nil
}

// ImportKey identifies a review across re-runs and file formats: product, rating, day, author and
// text, ignoring case and spacing.
func ImportKey(r ImportRow) string {
	product := "id:" + strconv.FormatInt(r.Product.ID, 10)
	if r.Product.SKU != "" {
		product = "sku:" + strings.ToLower(r.Product.SKU)
	} else if r.Product.Handle != "" {
		product = "handle:" + strings.ToLower(r.Product.Handle)
	}
	day := r.Date
	if len(day) >= 10 {
		day = day[:10]
	}
	norm := func(s string) string { return strings.ToLower(strings.TrimSpace(spaces.ReplaceAllString(s, " "))) }
	sum := sha256.Sum256([]byte(strings.Join([]string{"review-import-v1", product, strconv.Itoa(r.Rating), day, norm(r.Author), norm(r.Body)}, "\n")))
	return hex.EncodeToString(sum[:])
}
