package storeexit

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/domain/commerce/richtext"
	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
)

// The EE editor is not a Jobs dependency. This is its fields.ndjson v1
// interchange format; exiting a store must not require an active entitlement.
type translationHeader struct {
	Version int `json:"version"`
}

type translationField struct {
	SourceID     uuid.UUID `json:"source_id"`
	ObjectType   string    `json:"object_type"`
	ObjectID     int64     `json:"object_id"`
	MarketID     string    `json:"market_id"`
	Locale       string    `json:"locale"`
	Field        string    `json:"field"`
	Value        string    `json:"value"`
	SourceDigest string    `json:"source_digest"`
	Revision     uuid.UUID `json:"revision"`
}

const translationEntryName = "fields.ndjson"

type translationEnd struct {
	Fields int64 `json:"fields"`
}

func translationEntry(z *zip.Writer) (io.Writer, error) {
	return z.CreateHeader(&zip.FileHeader{Name: translationEntryName, Method: zip.Store})
}

// WriteTranslations runs in the caller's repeatable-read snapshot. The cutoff
// is shared with time-sensitive codecs; translation fields themselves never expire.
func WriteTranslations(ctx context.Context, q *sqlc.Queries, store uuid.UUID, _ time.Time, w io.Writer) (int64, error) {
	if store == uuid.Nil {
		return 0, ErrInvalidBundle
	}
	z := zip.NewWriter(w)
	entry, err := translationEntry(z)
	if err != nil {
		return 0, err
	}
	enc := json.NewEncoder(entry)
	if err := enc.Encode(translationHeader{1}); err != nil {
		return 0, err
	}
	groups, err := q.ExitTranslationFieldGroups(ctx)
	if err != nil {
		return 0, err
	}
	// One page per pass: an empty page moves on to the next (source, object type) group.
	var n int64
	group, p := 0, sqlc.ExitTranslationFieldsPageParams{}
	for group < len(groups) {
		if p.ObjectType == "" {
			p = sqlc.ExitTranslationFieldsPageParams{SourceID: groups[group].SourceID, ObjectType: groups[group].ObjectType}
		}
		rows, err := q.ExitTranslationFieldsPage(ctx, p)
		if err != nil {
			return 0, err
		}
		if len(rows) == 0 {
			group, p = group+1, sqlc.ExitTranslationFieldsPageParams{}
			continue
		}
		for i, row := range rows {
			f := translationField{row.SourceID, row.ObjectType, row.ObjectID, row.MarketID, row.Locale, row.Field, row.Value, row.SourceDigest, row.Revision}
			// Restore refuses such a value. Refuse it here, where it can still be corrected.
			if reason := f.valueProblem(); reason != "" {
				return 0, &MemberError{Entry: translationEntryName, Line: n + int64(i) + 2, Reason: reason, Record: f.key()}
			}
			if err := enc.Encode(f); err != nil {
				return 0, err
			}
		}
		n += int64(len(rows))
		r := rows[len(rows)-1]
		p.AfterID, p.AfterMarket, p.AfterLocale, p.AfterField = r.ObjectID, r.MarketID, r.Locale, r.Field
	}
	if err := enc.Encode(translationEnd{n}); err != nil {
		return 0, err
	}
	if err := z.Close(); err != nil {
		return 0, err
	}
	return n, nil
}

var translationSlug = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N}_-]*$`)

// The table enforces sparse keys, type/field pairs, revision/digest and value
// bounds. Additionally require the same canonical values as the editor.
func (f translationField) canonicalValue() bool { return f.valueProblem() == "" }

// valueProblem names the rule a value breaks, in words that hold for any
// value. Export and restore share it, so they cannot disagree.
func (f translationField) valueProblem() string {
	v := f.Value
	if v == "" {
		return "" // A cleared value retains its absence revision.
	}
	if len(v) > 200000 {
		return "the translated value is longer than 200000 bytes"
	}
	if strings.TrimSpace(v) != v {
		return "the translated value begins or ends with white space"
	}
	switch f.Field {
	case "slug":
		if strings.ToLower(v) != v || !translationSlug.MatchString(v) {
			return "the translated slug is not lower-case letters, digits, hyphens and underscores"
		}
	case "description", "short_description", "content":
		if strings.TrimSpace(richtext.RenderHTML("<!-- wp:html -->"+v, nil)) != v {
			return "the translated rich text is not in the form the editor saves"
		}
	}
	return ""
}

// key locates a field for the operator of the source store. It holds
// identifiers only, never the translated value.
func (f translationField) key() string {
	at := f.Locale
	if f.MarketID != "" {
		at += ", market " + f.MarketID
	}
	return fmt.Sprintf("%s %d, %s, field %s", f.ObjectType, f.ObjectID, at, f.Field)
}

// RestoreTranslations consumes the verified seekable local spool inside the caller's
// restore transaction. The caller MUST roll back that transaction on any error,
// including a bad CRC, directory, or count discovered after earlier batches.
func RestoreTranslations(ctx context.Context, q *exitrestore.Queries, store uuid.UUID, _ time.Time, r io.Reader, want int64) error {
	if store == uuid.Nil || want < 0 {
		return ErrInvalidBundle
	}
	f, err := translationZIPFile(r)
	if err != nil {
		return err
	}
	entry, err := f.Open()
	if err != nil {
		return err
	}
	defer entry.Close()
	crc := crc32.NewIEEE() // Check even a zero directory CRC without a data descriptor.
	in := bufio.NewReaderSize(io.TeeReader(entry, crc), 6*200000+4096)
	line := func() ([]byte, error) {
		b, err := in.ReadSlice('\n')
		if err != nil {
			return nil, err
		}
		return b[:len(b)-1], nil
	}
	at := func(n int64, reason string) error {
		return &MemberError{Entry: translationEntryName, Line: n, Reason: reason}
	}
	header, _ := json.Marshal(translationHeader{1})
	if b, err := line(); err != nil || !bytes.Equal(b, header) {
		return at(1, "the file does not begin with the version 1 header")
	}
	if err := q.LockExitTranslationFields(ctx, store); err != nil {
		return err
	}
	pristine, err := q.ExitTranslationTargetPristine(ctx)
	if err != nil {
		return err
	}
	if !pristine {
		return &MemberError{Reason: "the destination already holds translations"}
	}
	batch := []byte{'['}
	flush := func() error {
		err := q.RestoreExitTranslationFields(ctx, append(batch, ']'))
		batch = batch[:1]
		return err
	}
	for i := int64(0); i < want; i++ {
		// The header is line 1, so field i is line i+2.
		b, err := line()
		var f translationField
		if err != nil {
			return at(i+2, "the file ends before the number of fields the manifest states")
		}
		if json.Unmarshal(b, &f) != nil {
			return at(i+2, "the line is not a translation field")
		}
		if reason := f.valueProblem(); reason != "" {
			return at(i+2, reason)
		}
		wire, _ := json.Marshal(f)
		if !bytes.Equal(wire, b) {
			return at(i+2, "the line is not written in canonical form")
		}
		if len(batch) > 1 {
			batch = append(batch, ',')
		}
		batch = append(batch, b...)
		if (i+1)%64 == 0 || len(batch) >= 1<<20 {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	end, _ := json.Marshal(translationEnd{want})
	if b, err := line(); err != nil || !bytes.Equal(b, end) {
		return at(want+2, "the closing count line is missing or differs from the manifest")
	}
	if _, err := in.ReadByte(); err != io.EOF {
		return at(want+3, "the file continues after its closing count line")
	}
	if crc.Sum32() != f.CRC32 {
		return &MemberError{Entry: translationEntryName, Reason: "the checksum does not match"}
	}
	if len(batch) > 1 {
		if err := flush(); err != nil {
			return err
		}
	}
	overlap, err := q.ExitTranslationSlugsOverlap(ctx)
	if err != nil {
		return err
	}
	if overlap {
		return &MemberError{Reason: "two translated slugs of one kind and language are equal"}
	}
	return nil
}
