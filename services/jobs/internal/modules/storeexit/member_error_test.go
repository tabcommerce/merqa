package storeexit

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/domain/commerce/pricing"
	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
	"tabcommerce.io/platform/pgtest"
)

// secret stands for store data in a rejected line. No error may repeat it.
const secret = "Geheimnis-4711"

func located(t *testing.T, err error) *MemberError {
	t.Helper()
	var e *MemberError
	if !errors.Is(err, ErrInvalidBundle) || !errors.As(err, &e) {
		t.Fatalf("expected a located bundle error, got %v", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error repeats store data: %v", err)
	}
	return e
}

// A store that holds a translation the destination would refuse is told so at
// export, with the keys of the row, and no bundle is written. The values come
// from the regression run: rich text with a trailing space, written past the editor.
func TestExportRefusesTranslationsRestoreWouldRefuse(t *testing.T) {
	for name, tc := range map[string]struct{ field, value, reason string }{
		"trailing space":   {"description", "<p>" + secret + "</p> ", "white space"},
		"unsaved markup":   {"description", "<p>" + secret + "</p><script>x</script>", "editor"},
		"upper-case slug":  {"slug", secret, "slug"},
		"slug with spaces": {"slug", "geheimnis 4711", "slug"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newArchiveFixture(t)
			store := pgtest.Store(t, f.db)
			f.exec(`INSERT INTO commerce.translation_fields SELECT $1,'product',i,'','de_DE','title','Titel',repeat('a',64),gen_random_uuid() FROM generate_series(1,3) i`, store)
			f.exec(`INSERT INTO commerce.translation_fields VALUES($1,'product',2,'','de_DE',$2,$3,repeat('a',64),gen_random_uuid())`, store, tc.field, tc.value)
			root := t.TempDir()
			_, err := WriteBundle(t.Context(), f.db, store, root, f.builder.Reviews)
			e := located(t, err)
			// Header, product 1 title, then product 2: its description or slug sorts before its title.
			if e.Member != "translations.zip" || e.Entry != "fields.ndjson" || e.Line != 3 || !strings.Contains(e.Reason, tc.reason) ||
				e.Record != "product 2, de_DE, field "+tc.field {
				t.Fatalf("%+v", e)
			}
			if !strings.HasPrefix(err.Error(), "the store holds data a restore would refuse: invalid exit bundle: member translations.zip (fields.ndjson) line 3 (product 2, de_DE, field "+tc.field+"): ") {
				t.Fatalf("message %q", err)
			}
			if left := dirEntries(t, root); len(left) != 0 {
				t.Fatalf("a refused export left %v", left)
			}
			// Corrected the way the editor would save it, the store exports and restores.
			f.exec(`UPDATE commerce.translation_fields SET value=$2 WHERE field=$1`, tc.field, map[string]string{"description": "<p>Text</p>", "slug": "geheimnis-4711"}[tc.field])
			bundle, err := WriteBundle(t.Context(), f.db, store, root, f.builder.Reviews)
			if err != nil {
				t.Fatal(err)
			}
			if err := RestoreBundle(t.Context(), pgtest.PristinePool(t), store, bundle, t.TempDir()+"/objects"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func translationsMember(t *testing.T, lines ...string) []byte {
	t.Helper()
	var member bytes.Buffer
	z := zip.NewWriter(&member)
	entry, err := translationEntry(z)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range lines {
		if _, err := entry.Write([]byte(line + "\n")); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return member.Bytes()
}

// A bundle made by an older export, or altered, is refused with the member,
// the file in it, the line and the rule; the line's content stays out.
func TestRestoreLocatesRefusedTranslation(t *testing.T) {
	db := pgtest.PristinePool(t)
	store := pgtest.Store(t, db)
	field := func(object int64, name, value string) string {
		b, err := json.Marshal(translationField{store, "product", object, "", "de_DE", name, value, strings.Repeat("a", 64), uuid.New()})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	good := field(1, "title", "Titel")
	for name, tc := range map[string]struct {
		lines  []string
		want   int64
		line   int64
		reason string
	}{
		"trailing space":  {[]string{`{"version":1}`, good, field(2, "description", "<p>"+secret+"</p> "), `{"fields":2}`}, 2, 3, "white space"},
		"rich text":       {[]string{`{"version":1}`, field(2, "content", "<p>"+secret+"</p><script>x</script>"), `{"fields":1}`}, 1, 2, "editor"},
		"slug":            {[]string{`{"version":1}`, good, good, field(3, "slug", secret), `{"fields":3}`}, 3, 4, "slug"},
		"not a field":     {[]string{`{"version":1}`, good, `"` + secret + `"`, `{"fields":2}`}, 2, 3, "not a translation field"},
		"not canonical":   {[]string{`{"version":1}`, strings.Replace(good, `"field"`, ` "field"`, 1), `{"fields":1}`}, 1, 2, "canonical form"},
		"header":          {[]string{`{"version":2}`, good, `{"fields":1}`}, 1, 1, "header"},
		"fewer than said": {[]string{`{"version":1}`, good}, 2, 3, "ends before"},
		"closing count":   {[]string{`{"version":1}`, good, `{"fields":7}`}, 1, 3, "closing count"},
		"trailing line":   {[]string{`{"version":1}`, good, `{"fields":1}`, secret}, 1, 4, "continues after"},
	} {
		t.Run(name, func(t *testing.T) {
			err := pgx.BeginFunc(t.Context(), db, func(tx pgx.Tx) error {
				return RestoreTranslations(t.Context(), exitrestore.New(tx), store, time.Now(), bytes.NewReader(translationsMember(t, tc.lines...)), tc.want)
			})
			// RestoreBundle names the member around every codec.
			e := located(t, inMember("translations.zip", err))
			if e.Member != "translations.zip" || e.Entry != "fields.ndjson" || e.Line != tc.line || !strings.Contains(e.Reason, tc.reason) || e.Record != "" {
				t.Fatalf("%+v", e)
			}
			if want := fmt.Sprintf("invalid exit bundle: member translations.zip (fields.ndjson) line %d: ", tc.line); !strings.HasPrefix(err.Error(), want) {
				t.Fatalf("message %q", err)
			}
		})
	}
}

func TestRowMembersReportLineAndRule(t *testing.T) {
	type row struct {
		ID   int64  `json:"id"`
		Note string `json:"note"`
	}
	valid := func(r row) bool { return r.ID > 0 }
	for name, tc := range map[string]struct {
		member string
		want   int64
		line   int64
		reason string
	}{
		"no list":       {`{"id":1,"note":"` + secret + `"}` + "\n", 1, 1, "does not open"},
		"rule":          {"[\n" + `{"id":1,"note":""}` + "\n" + `,{"id":0,"note":"` + secret + `"}` + "\n]\n", 2, 3, "breaks a rule"},
		"not a record":  {"[\n" + `{"id":"` + secret + `"}` + "\n]\n", 1, 2, "not a record"},
		"not canonical": {"[\n" + `{"note":"` + secret + `","id":1}` + "\n]\n", 1, 2, "canonical form"},
		"separator":     {"[\n" + `{"id":1,"note":""}` + "\n" + `{"id":2,"note":"` + secret + `"}` + "\n]\n", 2, 3, "not separated"},
		"too few":       {"[\n" + `{"id":1,"note":""}` + "\n]\n", 2, 3, "another count"},
		"too many":      {"[\n" + `{"id":1,"note":""}` + "\n" + `,{"id":2,"note":"` + secret + `"}` + "\n]\n", 1, 3, "more rows"},
		"after list":    {"[\n" + `{"id":1,"note":""}` + "\n]\n" + secret + "\n", 1, 4, "continues after"},
		"unclosed":      {"[\n" + `{"id":1,"note":""}` + "\n", 1, 3, "ends before"},
	} {
		t.Run(name, func(t *testing.T) {
			inserted := 0
			err := restoreRows(strings.NewReader(tc.member), tc.want, valid, func(_ []byte, n int) error { inserted += n; return nil })
			e := located(t, inMember("example.json", err))
			if e.Line != tc.line || !strings.Contains(e.Reason, tc.reason) || inserted != 0 {
				t.Fatalf("%+v inserted=%d", e, inserted)
			}
			if want := fmt.Sprintf("invalid exit bundle: member example.json line %d: ", tc.line); !strings.HasPrefix(err.Error(), want) {
				t.Fatalf("message %q", err)
			}
		})
	}
	// Other failures keep their identity and gain the member's name.
	cause := errors.New("connection lost")
	if err := inMember("example.json", cause); !errors.Is(err, cause) || errors.Is(err, ErrInvalidBundle) || !strings.Contains(err.Error(), "example.json") {
		t.Fatalf("%v", err)
	}
	if err := inMember("example.json", ErrInvalidBundle); located(t, err).Member != "example.json" {
		t.Fatalf("%v", err)
	}
}

// Export judges row members with the code restore runs, and never the database.
func TestExportChecksRowMembersAsRestoreWould(t *testing.T) {
	codec := func(name string) bundleCodec {
		for _, c := range bundleCodecs {
			if c.name == name {
				return c
			}
		}
		t.Fatalf("no member %s", name)
		return bundleCodec{}
	}
	check := func(name, member string, rows int64) error {
		return checkExported(t.Context(), codec(name), uuid.New(), time.Now(), strings.NewReader(member), rows)
	}
	// Every member is judged at export: translations.zip while it is written, the others here.
	for _, c := range bundleCodecs {
		if c.name != "translations.zip" && !exportChecked[c.name] {
			t.Errorf("%s is not checked at export", c.name)
		}
	}
	empty := map[string]string{
		"analytics.json":            `{"consent_counts":[` + "\n]\n" + `,"undelivered_counts":[` + "\n]\n" + `,"session_buckets":[` + "\n]\n}\n",
		"storefront-redirects.json": `{"version":1,"scopes":[]}` + "\n",
	}
	for name := range exportChecked {
		member, ok := empty[name]
		if !ok {
			member = "[\n]\n"
		}
		if err := check(name, member, 0); err != nil {
			t.Fatalf("%s: empty member: %v", name, err)
		}
		// A member that does not parse is refused by the member's own reader, without a statement.
		err := check(name, "[\n\""+secret+"\"\n]\n", 1)
		if errors.Is(err, errNoDatabase) {
			t.Fatalf("%s reaches the database before judging its rows", name)
		}
		if err == nil && name == "shipping-labels.json" {
			continue // Any JSON value is a row here; its shape is the destination table's to judge.
		}
		if e := located(t, err); e.Member != name {
			t.Fatalf("%s: %+v", name, e)
		}
	}
	unsupported := fmt.Sprintf("[\n"+`{"section":"discounts","row_key":[1],"fact":{"definition":{"version":%d,"action":{"kind":"free_shipping"}}}}`+"\n]\n", pricing.DefinitionVersion+1)
	e := located(t, check("discounts.json", unsupported, 1))
	if e.Member != "discounts.json" || e.Line != 2 || !strings.Contains(e.Reason, "rule") {
		t.Fatalf("%+v", e)
	}
}

// The members whose restore also runs statements around its rows: export
// accepts what export writes, refuses what restore would refuse, at the same
// line with the same words, and runs none of those statements.
func TestExportChecksMembersWithStatementsAroundTheirRows(t *testing.T) {
	codec := func(name string) bundleCodec {
		for _, c := range bundleCodecs {
			if c.name == name {
				return c
			}
		}
		t.Fatalf("no member %s", name)
		return bundleCodec{}
	}
	rows := func(lines ...string) string { return "[\n" + strings.Join(lines, "\n,") + "\n]\n" }
	scope := "11111111-1111-4111-8111-111111111111"
	redirects := func(lines ...string) string {
		return `{"version":1,"scopes":[{"source_id":"` + scope + `","revision":1,"last_id":9,"rows":[` + strings.Join(lines, "\n,") + "\n]}]}\n"
	}
	redirect := func(id, source string) string {
		return `{"id":"` + id + `","source":"` + source + `","target":"","kind":"product","resource_id":"7"}`
	}
	analytics := func(consent []string, tail string) string {
		return `{"consent_counts":` + rows(consent...) + `,"undelivered_counts":` + rows(`{"day":"2026-12-01","sessions":3}`) + `,"session_buckets":` + "[\n]\n" + tail
	}
	consent := `{"accepted":1,"day":"2026-12-01","market":"","rejected":0,"shown":2}`
	subscriber := func(id int, email, digest string) string {
		return fmt.Sprintf(`{"id":%d,"email":"%s","confirmed":"2026-12-01T00:00:00Z","digest":"%s"}`, id, email, digest)
	}
	digest := strings.Repeat("ab", 32)
	entry := func(fact string) string { return `{"kind":"entry","fact":` + fact + `}` }
	commerce := func(section string) string {
		if section == "orders" {
			return `{"section":"orders","row_key":[1],"fact":{"id":1,"archived":false,"tags":[],"guest_checkout":true,"business_purchase":{},"note":"` + secret + `"}}`
		}
		return `{"section":"` + section + `","row_key":[1],"fact":{"note":"` + secret + `"}}`
	}
	for name, tc := range map[string]struct {
		good     string
		goodRows int64
		bad      string
		badRows  int64
		line     int64
		reason   string
	}{
		"analytics.json row": {analytics([]string{consent, consent}, "}\n"), 3,
			analytics([]string{consent, `{"day":` + secret + `}`}, "}\n"), 3, 3, "not a record"},
		"analytics.json count": {analytics([]string{consent}, "}\n"), 2,
			analytics([]string{consent, consent}, "}\n"), 2, 6, "more rows"},
		"analytics.json tail": {analytics([]string{consent}, "}\n"), 2,
			analytics([]string{consent}, "}\n\""+secret+"\"\n"), 2, 10, "continues after"},
		"storefront-redirects.json path": {redirects(redirect("1", "/old"), redirect("2", "/older")), 3,
			redirects(redirect("1", "/old"), redirect("2", "/"+secret+"//x")), 3, 2, "canonical form"},
		"storefront-redirects.json order": {redirects(redirect("3", "/old")), 2,
			redirects(redirect("3", "/old"), redirect("4", "/b"), redirect("4", "/c")), 4, 3, "out of order"},
		"storefront-redirects.json record": {redirects(redirect("9", "/old")), 2,
			redirects(redirect("1", "/old"), `{"id":"2","note":"`+secret+`"}`), 3, 2, "not a redirect record"},
		"storefront-redirects.json count": {redirects(), 1,
			redirects(redirect("1", "/old"), redirect("2", "/b")), 2, 2, "more scopes and rows"},
		"custom-data.json": {rows(`{"kind":"definition","fact":{}}`, entry(`{"Values":{"a":1}}`), entry(`{"Values":{},"Deleted":"2026-12-01T00:00:00Z"}`)), 3,
			rows(`{"kind":"definition","fact":{}}`, entry(`{"note":"`+secret+`"}`)), 2, 3, "breaks a rule"},
		"custom-data.json native copy": {rows(`{"kind":"native_field","fact":{"copy_to_order":false,"targets":[],"choices":[]}}`), 1,
			rows(`{"kind":"native_field","fact":{"targets":[],"choices":[]}}`), 1, 2, "breaks a rule"},
		"custom-data.json native targets": {rows(`{"kind":"native_field","fact":{"copy_to_order":true,"targets":[2],"choices":[]}}`), 1,
			rows(`{"kind":"native_field","fact":{"copy_to_order":false,"targets":null,"choices":[]}}`), 1, 2, "breaks a rule"},
		"custom-data.json native choices": {rows(`{"kind":"native_field","fact":{"copy_to_order":false,"targets":[],"choices":["red"]}}`), 1,
			rows(`{"kind":"native_field","fact":{"copy_to_order":false,"targets":[]}}`), 1, 2, "breaks a rule"},
		"payments.json": {rows(commerce("payment_captures"), commerce("payment_refunds")), 2,
			rows(commerce("payment_captures"), commerce("")), 2, 3, "breaks a rule"},
		"native-commerce.json": {rows(commerce("products")), 1,
			rows(commerce("products"), commerce("orders"), strings.Replace(commerce("orders"), `"section"`, ` "section"`, 1)), 3, 4, "canonical form"},
		"marketing-subscriptions.json": {rows(subscriber(1, "a@example.com", digest), subscriber(2, "b@example.com", digest)), 2,
			rows(subscriber(1, "a@example.com", digest), subscriber(2, secret+"@example.com", "abcd")), 2, 3, "breaks a rule"},
		"forms.json": {rows(`{"id":1,"name":"a"}`, `{"id":2,"name":"b"}`), 2,
			rows(`{"id":2,"name":"a"}`, `{"id":2,"name":"`+secret+`"}`), 2, 3, "breaks a rule"},
		"form-submissions.json": {rows(`{"id":5}`), 1,
			rows(`{"id":5}`, `{"id":6}`, `{"id":1,"email":"`+secret+`"}`), 3, 4, "breaks a rule"},
		"shipping-labels.json": {rows(`{"id":1,"tracking":"x"}`), 1,
			rows(`{"id":1}`, `{"id":2, "tracking":"`+secret+`"}`), 2, 3, "canonical form"},
	} {
		t.Run(name, func(t *testing.T) {
			member := strings.Fields(name)[0]
			c := codec(member)
			if !exportChecked[member] {
				t.Fatal("not checked at export")
			}
			run := func(body string, n int64) error {
				return checkExported(t.Context(), c, uuid.New(), time.Now(), strings.NewReader(body), n)
			}
			if err := run(tc.good, tc.goodRows); err != nil {
				t.Fatalf("a member as export writes it: %v", err)
			}
			err := run(tc.bad, tc.badRows)
			if errors.Is(err, errNoDatabase) {
				t.Fatalf("reached the database: %v", err)
			}
			e := located(t, err)
			if e.Member != member || e.Line != tc.line || !strings.Contains(e.Reason, tc.reason) || e.Record != "" {
				t.Fatalf("%+v", e)
			}
			if want := fmt.Sprintf("invalid exit bundle: member %s line %d: ", member, tc.line); !strings.HasPrefix(err.Error(), want) {
				t.Fatalf("message %q", err)
			}
			// Restore refuses the same member at the same place with the same words. Where it first
			// asks the database (redirects) or inserts an earlier batch, that is as far as this goes.
			restored := inMember(member, c.restore(t.Context(), exitrestore.New(noDatabase{}), uuid.New(), time.Now(), strings.NewReader(tc.bad), tc.badRows))
			if !errors.Is(restored, errNoDatabase) && restored.Error() != err.Error() {
				t.Fatalf("restore says %q, export says %q", restored, err)
			}
		})
	}
}

// The line reader names the line of the next element however far the decoder has read ahead.
func TestLineReaderFollowsADecoder(t *testing.T) {
	l := newLineReader(strings.NewReader("{\"a\":[1\n,2\n\n , 3\n]\n}\n"))
	if _, err := io.ReadAll(l); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ offset, line int64 }{{0, 1}, {6, 1}, {7, 2}, {8, 2}, {10, 4}, {15, 4}, {16, 5}, {18, 6}, {20, 7}, {21, 7}} {
		if got := l.lineAt(tc.offset); got != tc.line {
			t.Fatalf("offset %d: line %d, want %d", tc.offset, got, tc.line)
		}
	}
	if len(l.buf) != 0 {
		t.Fatalf("%d bytes kept after the end", len(l.buf))
	}
}

func dirEntries(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name()
	}
	return names
}
