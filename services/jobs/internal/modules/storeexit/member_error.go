package storeexit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
)

// MemberError says where a bundle was rejected: the member, the line in it and
// the rule that failed. It never carries the bytes of the line. Record is set
// only while exporting, where the operator owns the data and needs to find the
// row; it holds keys, not values.
type MemberError struct {
	Member string // as listed in the manifest, e.g. translations.zip
	Entry  string // a file inside the member, when the member is an archive
	Line   int64  // 1-based line of the member or entry; 0 when the member as a whole is rejected
	Reason string
	Record string
}

func (e *MemberError) Error() string {
	var b strings.Builder
	b.WriteString(ErrInvalidBundle.Error())
	if e.Member != "" {
		b.WriteString(": member " + e.Member)
	}
	if e.Entry != "" {
		b.WriteString(" (" + e.Entry + ")")
	}
	if e.Line > 0 {
		fmt.Fprintf(&b, " line %d", e.Line)
	}
	if e.Record != "" {
		b.WriteString(" (" + e.Record + ")")
	}
	if e.Reason != "" {
		b.WriteString(": " + e.Reason)
	}
	return b.String()
}

func (e *MemberError) Unwrap() error { return ErrInvalidBundle }

func rowError(line int64, reason string) error { return &MemberError{Line: line, Reason: reason} }

// inMember names the member an error came from. A located error keeps its
// line and reason; other errors keep their identity for errors.Is and As.
func inMember(member string, err error) error {
	if err == nil {
		return nil
	}
	var located *MemberError
	if errors.As(err, &located) {
		if located.Member == "" {
			located.Member = member
		}
		return err
	}
	if errors.Is(err, ErrInvalidBundle) {
		return errors.Join(&MemberError{Member: member}, err)
	}
	return fmt.Errorf("exit bundle member %s: %w", member, err)
}

// refusedExport tells the operator of the source that the store's own data is
// at fault, not an archive.
func refusedExport(err error) error {
	var located *MemberError
	if errors.As(err, &located) {
		return fmt.Errorf("the store holds data a restore would refuse: %w", err)
	}
	return err
}

// checkOnly marks a member read for its own rules alone: rows are decoded and
// judged exactly as on restore, and nothing is inserted.
type checkOnly struct{ io.Reader }

// checking reports a read for the member's own rules alone. Statements around
// the rows (sequence resets, rebuilt indexes, cross-row queries) belong to the
// destination database and are skipped.
func checking(r io.Reader) bool {
	_, check := r.(checkOnly)
	return check
}

// lineReader lets a token decoder, which reads ahead, say on which line the
// element it is about to read begins.
type lineReader struct {
	r    io.Reader
	buf  []byte // bytes from offset base on that the decoder may not have consumed
	base int64
	line int64 // 1-based line of offset base
}

func newLineReader(r io.Reader) *lineReader { return &lineReader{r: r, line: 1} }

func (l *lineReader) Read(p []byte) (int, error) {
	n, err := l.r.Read(p)
	l.buf = append(l.buf, p[:n]...)
	return n, err
}

// lineAt returns the line of the first element at or after offset, which must
// not decrease between calls. Separators before the element are passed over.
func (l *lineReader) lineAt(offset int64) int64 {
	skip := min(max(offset-l.base, 0), int64(len(l.buf)))
	l.line += int64(bytes.Count(l.buf[:skip], []byte{'\n'}))
	l.buf = l.buf[skip:]
	l.base += skip
	line := l.line
	for _, c := range l.buf {
		switch c {
		case '\n':
			line++
		case ' ', '\t', '\r', ',':
		default:
			return line
		}
	}
	return line
}

var errNoDatabase = errors.New("exit bundle check reached the database")

// noDatabase fails any statement of a member whose restore is not bytes-only.
type noDatabase struct{}

func (noDatabase) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errNoDatabase
}
func (noDatabase) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, errNoDatabase
}
func (noDatabase) QueryRow(context.Context, string, ...any) pgx.Row { return noRow{} }

type noRow struct{}

func (noRow) Scan(...any) error { return errNoDatabase }

// Members whose restore judges each row in Go before the first statement.
// Export runs that same code over what it just wrote, so a row the destination
// would refuse stops the export instead of the move. translations.zip applies
// its rule while writing (WriteTranslations); with it this is every row member.
// What only the destination database can decide (uniqueness, references,
// redirect chains, row counts it reports) stays with the restore.
var exportChecked = map[string]bool{
	"conversion-receipts.json": true, "migrator-receipts.json": true, "feed-identifiers.json": true,
	"customer-accounts.json": true, "checkout-recovery.json": true, "feed-rules.json": true,
	"tracking-settings.json": true, "media-storage.json": true, "inventory.json": true,
	"discounts.json": true, "discount-codes.json": true, "catalogs.json": true, "price-history.json": true,
	"klaviyo-settings.json": true, "shipping-connections.json": true,
	"discount-usage.json": true, "discount-redemptions.json": true, "order-discount-allocations.json": true,
	"payment-reconciliation-findings.json": true,
	"analytics.json":                       true, "storefront-redirects.json": true, "custom-data.json": true,
	"payments.json": true, "native-commerce.json": true, "marketing-subscriptions.json": true,
	"forms.json": true, "form-submissions.json": true, "shipping-labels.json": true,
}

func checkExported(ctx context.Context, codec bundleCodec, store uuid.UUID, cutoff time.Time, r io.Reader, rows int64) error {
	if !exportChecked[codec.name] {
		return nil
	}
	return inMember(codec.name, codec.restore(ctx, exitrestore.New(noDatabase{}), store, cutoff, checkOnly{r}, rows))
}
