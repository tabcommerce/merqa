package translations

import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

const MaxCSVBytes = 2 << 20

var csvHeader = []string{"object_type", "object_id", "locale", "field", "source", "source_digest", "translation", "version", "action"}
var digestPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
var localePattern = regexp.MustCompile(`^[a-z]{2,3}(_[A-Z]{2})?$`)

type CSVRow struct{ ObjectType, ObjectID, Locale, Field, Source, SourceDigest, Translation, Version, Action string }
type InvalidTransfer struct{ Message string }

func (e *InvalidTransfer) Error() string { return e.Message }
func invalid(message string) error       { return &InvalidTransfer{message} }
func sourceDigest(source string) string {
	sum := sha256.Sum256([]byte(strings.ReplaceAll(source, "\r\n", "\n")))
	return hex.EncodeToString(sum[:])
}
func guarded(s string) bool { return s != "" && strings.ContainsRune("=+-@\t\r\n'", rune(s[0])) }
func csvGuard(s string) string {
	if guarded(s) {
		return "'" + s
	}
	return s
}
func csvUnguard(s string) string {
	if strings.HasPrefix(s, "'") && guarded(s[1:]) {
		return s[1:]
	}
	return s
}

func EncodeCSV(rows []CSVRow) (string, error) {
	var b strings.Builder
	w := csv.NewWriter(&b)
	if err := w.Write(csvHeader); err != nil {
		return "", err
	}
	for _, r := range rows {
		if err := w.Write([]string{r.ObjectType, r.ObjectID, r.Locale, r.Field, csvGuard(r.Source), r.SourceDigest, csvGuard(r.Translation), r.Version, r.Action}); err != nil {
			return "", err
		}
	}
	w.Flush()
	return b.String(), w.Error()
}
func DecodeCSV(body string) ([]CSVRow, error) {
	if len(body) > MaxCSVBytes || !utf8.ValidString(body) || strings.ContainsRune(body, 0) {
		return nil, invalid("Use a UTF-8 CSV file of at most 2 MiB.")
	}
	reader := csv.NewReader(strings.NewReader(strings.TrimPrefix(body, "\ufeff")))
	reader.FieldsPerRecord = len(csvHeader)
	head, err := reader.Read()
	if err != nil || strings.Join(head, ",") != strings.Join(csvHeader, ",") {
		return nil, invalid("The CSV columns must match an exported translation file.")
	}
	rows := []CSVRow{}
	seen := map[string]bool{}
	resources := map[string]bool{}
	for {
		cells, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, invalid(fmt.Sprintf("Invalid CSV near row %d.", len(rows)+2))
		}
		if len(rows) >= 1000 {
			return nil, invalid("A file can contain at most 1000 fields.")
		}
		r := CSVRow{cells[0], cells[1], cells[2], cells[3], csvUnguard(cells[4]), cells[5], csvUnguard(cells[6]), cells[7], cells[8]}
		validType := slices.Contains(strings.Split(Types, ","), r.ObjectType)
		if r.ObjectType == "theme" {
			_, err = uuid.Parse(r.ObjectID)
			validType = err == nil
		} else {
			id, e := strconv.ParseInt(r.ObjectID, 10, 64)
			validType = validType && e == nil && id > 0 && strconv.FormatInt(id, 10) == r.ObjectID
		}
		if !validType || !localePattern.MatchString(r.Locale) || r.Field == "" || len(r.Field) > 600 || !digestPattern.MatchString(r.SourceDigest) || (r.Version != "" && !digestPattern.MatchString(r.Version)) || (r.ObjectType != "theme" && r.Version == "") || len(r.Translation) > 200000 || (r.Action != "set" && r.Action != "clear") || (r.Action == "clear" && r.Translation != "") {
			return nil, invalid(fmt.Sprintf("Invalid identity, version or action at CSV row %d.", len(rows)+2))
		}
		if sourceDigest(r.Source) != r.SourceDigest {
			return nil, invalid(fmt.Sprintf("The original text or source digest was changed at row %d. Keep exported source columns unchanged.", len(rows)+2))
		}
		key := r.ObjectType + ":" + r.ObjectID + ":" + r.Locale
		resources[key] = true
		if len(resources) > 50 {
			return nil, invalid("A file can contain at most 50 resources.")
		}
		key += ":" + r.Field
		if seen[key] {
			return nil, invalid("The file contains a duplicate field.")
		}
		seen[key] = true
		rows = append(rows, r)
	}
	if len(rows) == 0 {
		return nil, invalid("The file has no translation rows.")
	}
	return rows, nil
}

type Export struct {
	CSV       string `json:"csv"`
	HasMore   bool   `json:"has_more"`
	Resources int    `json:"resources"`
}
type TransferField struct {
	Field        string  `json:"field"`
	SourceDigest string  `json:"source_digest"`
	Value        *string `json:"value"`
}
type TransferItem struct {
	ObjectType      string          `json:"object_type"`
	ObjectID        int64           `json:"object_id"`
	Locale          string          `json:"locale"`
	ExpectedVersion string          `json:"expected_version"`
	Fields          []TransferField `json:"fields"`
}
type TransferChange struct {
	Field  string  `json:"field"`
	Source string  `json:"source"`
	Value  *string `json:"value"`
}
type TransferResult struct {
	ObjectType string           `json:"object_type"`
	ObjectID   int64            `json:"object_id"`
	Locale     string           `json:"locale"`
	Status     string           `json:"status"`
	Message    string           `json:"message"`
	Title      string           `json:"-"`
	Changes    []TransferChange `json:"changes"`
}
type TransferResults struct {
	Items []TransferResult `json:"items"`
}

func csvStorageType(kind string) string {
	if kind == "page" {
		return kind
	}
	return catalogType(kind)
}

// Keep the editor's revision (including a cleared override) and source binding
// while using the CSV format's fixed hexadecimal version.
func csvPage(ctx context.Context, tx pgx.Tx, key FieldTarget, title string) (Translation, uuid.UUID, error) {
	f, err := ReadField(ctx, tx, key, SourceField{Text: title})
	if err != nil {
		return Translation{}, uuid.Nil, err
	}
	return Translation{ObjectType: key.ObjectType, ObjectID: key.ObjectID, Locale: key.Locale, Version: sourceDigest(titleVersion(f)),
		Fields: []TranslationField{{Field: key.Field, Source: title, Value: f.Value, Outdated: f.Outdated}}}, f.Revision, nil
}

func (s *Service) Export(ctx context.Context, store uuid.UUID, objectType, locale, query string, page, perPage int) (Export, error) {
	if s.deps.DB == nil {
		return Export{}, ErrScopeUnavailable
	}
	kind := csvStorageType(objectType)
	if kind == "" || !localePattern.MatchString(locale) || page < 1 || perPage < 1 || perPage > 50 || int64(page-1) > math.MaxInt64/int64(perPage) {
		return Export{}, ErrInvalidField
	}
	search, size, start := strings.TrimSpace(query), int32(perPage+1), int64(page-1)*int64(perPage)
	var out Export
	var rows []CSVRow
	add := func(tr Translation) {
		out.Resources++
		for _, f := range tr.Fields {
			row := CSVRow{
				ObjectType: objectType, ObjectID: strconv.FormatInt(tr.ObjectID, 10), Locale: locale,
				Field: f.Field, Source: f.Source, SourceDigest: sourceDigest(f.Source),
				Version: tr.Version, Action: "set",
			}
			if f.Value != nil {
				row.Translation = *f.Value
			}
			rows = append(rows, row)
		}
	}
	err := pgx.BeginTxFunc(ctx, s.deps.DB, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := catalogLocale(ctx, q, store, locale); err != nil {
			return err
		}
		if kind == "page" {
			pages, err := q.ListPageTitles(ctx, sqlc.ListPageTitlesParams{Locale: locale, Search: search, PageSize: size, StartAt: start})
			if err != nil {
				return err
			}
			out.HasMore = len(pages) > perPage
			for _, p := range pages[:min(len(pages), perPage)] {
				key := FieldTarget{StoreID: store, ObjectType: kind, ObjectID: p.EntityID, Locale: locale, Field: "title"}
				tr, _, err := csvPage(ctx, tx, key, p.Title)
				if err != nil {
					return err
				}
				add(tr)
			}
			return nil
		}
		fields, err := q.CatalogEditorFields(ctx, sqlc.CatalogEditorFieldsParams{Kind: kind, Locale: locale, Search: search, Size: size, StartAt: start})
		if err != nil {
			return err
		}
		// CatalogEditorFields pages before expanding and orders by ID, field.
		for len(fields) > 0 && out.Resources < perPage {
			id := fields[0].ID
			n := 1
			for n < len(fields) && fields[n].ID == id {
				n++
			}
			add(catalogTranslation(objectType, id, locale, fields[:n]))
			fields = fields[n:]
		}
		out.HasMore = len(fields) > 0
		return nil
	})
	if err != nil {
		return Export{}, err
	}
	out.CSV, err = EncodeCSV(rows)
	if len(rows) > 1000 || len(out.CSV) > MaxCSVBytes {
		return Export{}, invalid("The export exceeds 1000 fields or 2 MiB.")
	}
	return out, err
}

type csvResource struct {
	id   int64
	rows []CSVRow
}

func groupCSV(rows []CSVRow, kind, locale, mode string) ([]csvResource, error) {
	var groups []csvResource
	index := make(map[string]int)
	for _, r := range rows {
		if r.ObjectType != kind || r.Locale != locale {
			return nil, invalid("The file must match this content type and language.")
		}
		if r.Action == "clear" && mode != "overwrite" {
			return nil, invalid("Explicit clearing requires overwrite mode.")
		}
		i, ok := index[r.ObjectID]
		if !ok {
			id, _ := strconv.ParseInt(r.ObjectID, 10, 64) // validated by DecodeCSV
			i = len(groups)
			index[r.ObjectID] = i
			groups = append(groups, csvResource{id: id})
		} else if groups[i].rows[0].Version != r.Version {
			return nil, invalid("Rows for the same resource have different versions.")
		}
		groups[i].rows = append(groups[i].rows, r)
	}
	return groups, nil
}

func (s *Service) Transfer(ctx context.Context, a audit.Actor, body, objectType, locale, mode string, apply bool) (TransferResults, error) {
	var out TransferResults
	if s.deps.DB == nil {
		return out, ErrScopeUnavailable
	}
	kind := csvStorageType(objectType)
	if kind == "" || !localePattern.MatchString(locale) {
		return out, ErrInvalidField
	}
	if mode != "fill_missing" && mode != "overwrite" {
		return out, invalid("Choose fill missing or overwrite.")
	}
	rows, err := DecodeCSV(body)
	if err != nil {
		return out, err
	}
	groups, err := groupCSV(rows, objectType, locale, mode)
	if err != nil {
		return out, err
	}
	if err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		return catalogLocale(ctx, sqlc.New(tx), a.StoreID, locale)
	}); err != nil {
		return out, err
	}

	plannedSlugs := map[string]bool{}
	for _, g := range groups {
		key := FieldTarget{StoreID: a.StoreID, ObjectType: kind, ObjectID: g.id, Locale: locale}
		result, err := s.transferResource(ctx, key, g.rows, mode, apply, plannedSlugs)
		if err != nil {
			return TransferResults{}, err
		}
		out.Items = append(out.Items, result)
	}
	out.Items = withTitles(out.Items, rows)
	if apply && s.deps.Audit != nil {
		s.deps.Audit.Record(ctx, a, out.importAudit(objectType, locale, mode), nil)
	}
	return out, nil
}

func (out TransferResults) importAudit(objectType, locale, mode string) audit.Write {
	ids := make([]string, 0, len(out.Items))
	var fields []string
	counts := map[string]int{}
	for _, item := range out.Items {
		ids = append(ids, strconv.FormatInt(item.ObjectID, 10))
		counts[item.Status]++
		for _, change := range item.Changes {
			fields = append(fields, change.Field)
		}
	}
	slices.Sort(fields)
	// Audit minimizes composite values, so keep each count at the top level.
	return audit.Write{
		Action: "translation.import", ResourceType: objectType, ResourceID: strings.Join(ids, ","),
		Request: map[string]any{"locale": locale, "mode": mode, "fields": slices.Compact(fields),
			"applied": counts["applied"], "skipped": counts["skipped"], "conflict": counts["conflict"], "error": counts["error"]},
	}
}

func csvCurrent(ctx context.Context, tx pgx.Tx, key FieldTarget, kind string) (Translation, uuid.UUID, error) {
	q := sqlc.New(tx)
	if key.ObjectType == "page" {
		title, err := q.LockPageTranslationContent(ctx, key.ObjectID)
		if err != nil {
			return Translation{}, uuid.Nil, err
		}
		return csvPage(ctx, tx, key, title)
	}
	rows, err := q.CatalogEditorFields(ctx, sqlc.CatalogEditorFieldsParams{Kind: key.ObjectType, ID: key.ObjectID, Locale: key.Locale, Size: 1})
	if err != nil {
		return Translation{}, uuid.Nil, err
	}
	if len(rows) == 0 {
		return Translation{}, uuid.Nil, pgx.ErrNoRows
	}
	return catalogTranslation(kind, key.ObjectID, key.Locale, rows), uuid.Nil, nil
}

func (s *Service) transferResource(ctx context.Context, key FieldTarget, rows []CSVRow, mode string, apply bool, plannedSlugs map[string]bool) (TransferResult, error) {
	result := TransferResult{ObjectType: rows[0].ObjectType, ObjectID: key.ObjectID, Locale: key.Locale, Changes: []TransferChange{}}
	if key.ObjectType == "page" {
		key.Field = "title"
	}
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if apply {
			if err := q.LockTranslationFields(ctx); err != nil {
				return err
			}
		}
		current, revision, err := csvCurrent(ctx, tx, key, result.ObjectType)
		if errors.Is(err, pgx.ErrNoRows) {
			result.Status, result.Message = "error", "Resource not found."
			return nil
		}
		if err != nil {
			return err
		}
		edits := result.planCSV(current, key.ObjectType, rows, mode)
		if result.Status != "" {
			return nil
		}
		if !apply {
			for _, edit := range edits {
				if edit.Field != "slug" || edit.Value == "" {
					continue
				}
				taken, err := csvSlugTaken(ctx, q, edit)
				if err != nil {
					return err
				}
				if taken || plannedSlugs[edit.Value] {
					result.Status, result.Message = "conflict", "The translated URL handle is already in use."
					return nil
				}
				plannedSlugs[edit.Value] = true
			}
			result.Status = "ready"
			return nil
		}
		if key.ObjectType == "page" {
			change := result.Changes[0]
			_, err := WriteField(ctx, tx, key, SourceField{Text: change.Source}, FieldEdit{ExpectedRevision: revision, SourceDigest: edits[0].Digest, Value: change.Value})
			return err
		}
		return (writer{q}).write(ctx, edits)
	})
	// A slug collision can be discovered after the upsert. Classify it only
	// after BeginFunc has rolled back every edit for this object.
	// Exact-scope duplicates hit the unique index before the writer can
	// check overlapping market and locale scopes.
	var pgErr *pgconn.PgError
	duplicateSlug := errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "translation_fields_slug"
	switch {
	case errors.Is(err, ErrFieldConflict), duplicateSlug:
		result.Status, result.Message = "conflict", "The source, translation, or URL handle conflicted. Export again."
	case errors.Is(err, ErrInvalidField):
		result.Status, result.Message = "error", "Invalid translation field."
	case err != nil:
		return TransferResult{}, err
	case result.Status == "":
		result.Status = "applied"
	}
	return result, nil
}

func (result *TransferResult) planCSV(current Translation, kind string, rows []CSVRow, mode string) []importRow {
	known := map[string]TranslationField{}
	for _, f := range current.Fields {
		known[f.Field] = f
	}
	var edits []importRow
	for _, r := range rows {
		f, ok := known[r.Field]
		if !ok {
			result.Status, result.Message = "error", fmt.Sprintf("Unsupported field %q.", r.Field)
			return nil
		}
		if r.Action == "set" && strings.TrimSpace(r.Translation) == "" {
			continue
		}
		if sourceDigest(f.Source) != r.SourceDigest {
			result.Status, result.Message = "conflict", "The original changed. Export again."
			return nil
		}
		edit := ImportField{ObjectType: kind, ObjectID: current.ObjectID, Locale: current.Locale, Field: r.Field}
		var desired *string
		if r.Action == "set" {
			v, err := fieldValue(FieldTarget{ObjectType: kind, Field: r.Field}, r.Translation)
			if err != nil {
				result.Status, result.Message = "error", fmt.Sprintf("Invalid translation for %q.", r.Field)
				return nil
			}
			edit.Value = v
			desired = &v
		}
		if (mode == "fill_missing" && f.Value != nil) ||
			(desired == nil && f.Value == nil) ||
			(desired != nil && f.Value != nil && *desired == *f.Value && !f.Outdated) {
			continue
		}
		result.Changes = append(result.Changes, TransferChange{Field: r.Field, Source: f.Source, Value: desired})
		edits = append(edits, importRow{edit, r.SourceDigest})
	}
	// A successful retry has nothing left to do, even with the old version.
	if len(edits) == 0 {
		result.Status, result.Message = "skipped", "No changes needed."
	} else if current.Version != rows[0].Version {
		result.Status, result.Message = "conflict", "The translation changed. Export again and review."
	}
	return edits
}

func csvSlugTaken(ctx context.Context, q *sqlc.Queries, edit importRow) (bool, error) {
	batch, err := json.Marshal([]importRow{edit})
	if err != nil {
		return false, err
	}
	taken, err := q.ImportSlugUsesNativeRoute(ctx, batch)
	if err != nil || taken {
		return taken, err
	}
	return q.TranslationSlugClaimed(ctx, sqlc.TranslationSlugClaimedParams{ObjectType: edit.ObjectType, ObjectID: edit.ObjectID, Locale: edit.Locale, Value: edit.Value})
}

// Name each preview by its source title, name or label. Image alt text stays unnamed.
func withTitles(items []TransferResult, rows []CSVRow) []TransferResult {
	titles := map[string]string{}
	for _, r := range rows {
		if r.Field == "title" || r.Field == "name" || r.Field == "label" {
			titles[r.ObjectType+":"+r.ObjectID] = r.Source
		}
	}
	for i := range items {
		items[i].Title = titles[items[i].ObjectType+":"+strconv.FormatInt(items[i].ObjectID, 10)]
	}
	return items
}
