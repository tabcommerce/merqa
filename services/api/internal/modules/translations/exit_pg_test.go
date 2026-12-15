package translations

import (
	"bytes"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func TestTranslationExitPristineFieldRoundTrip(t *testing.T) {
	tx, store := fieldTx(t)
	ctx := t.Context()
	peer, other := fieldTx(t)
	// A store's fields are its own: one source per store, the one Storefront and the Admin read.
	k := FieldTarget{StoreID: store, ObjectType: "product", ObjectID: 33, Locale: "fr_FR", Field: "description"}
	// A savepoint makes the target pristine again without mutating another
	// fixture or asking the test harness to migrate or truncate a database.
	seed, err := tx.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	text := "<!-- wp:html --><em>Crème</em><script>bad()</script><!-- /wp:html -->"
	save := func(id FieldTarget, v string) {
		t.Helper()
		snapshot := SourceField{Text: "<p>Cream</p>"}
		if _, err := WriteField(ctx, seed, id, snapshot, emptyEdit(t, seed, id, snapshot, &v)); err != nil {
			t.Fatal(err)
		}
	}
	save(k, text)
	old := k
	old.MarketID = "ca"
	save(old, "<p>Historic</p>")
	// Cross the page/insert batch boundary before introducing a bad trailer.
	for i := int64(100); i < 164; i++ {
		row := k
		row.ObjectID, row.Field = i, "title"
		save(row, "Deux")
	}
	b := k
	b.StoreID = other
	v := "Do not export"
	snapshot := SourceField{Text: "<p>Cream</p>"}
	if _, err := WriteField(ctx, peer, b, snapshot, emptyEdit(t, peer, b, snapshot, &v)); err != nil {
		t.Fatal(err)
	}
	mustExport := func(tx pgx.Tx) []byte {
		t.Helper()
		var out bytes.Buffer
		if err := ExportFieldMember(ctx, tx, store, &out); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	archive := mustExport(seed)
	if !bytes.Contains(archive, []byte("Crème")) || !bytes.Contains(archive, []byte("Historic")) || bytes.Contains(archive, []byte("Do not export")) || bytes.Contains(archive, []byte("bad()")) {
		t.Fatalf("wrong export: %s", archive)
	}
	if err := seed.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := RestoreFieldMember(ctx, tx, other, bytes.NewReader(archive)); err == nil {
		t.Fatal("wrong destination accepted")
	}
	if err := RestoreFieldMember(ctx, tx, store, strings.NewReader(string(archive)+"{bad")); err == nil {
		t.Fatal("partial member accepted")
	}
	// An archive whose rows name another source (what a Woo connection's source id used to be) restores as
	// the store's own fields: the re-export below is the native archive, byte for byte.
	foreign := bytes.ReplaceAll(archive, []byte(`{"source_id":"`+store.String()+`"`), []byte(`{"source_id":"`+uuid.NewString()+`"`))
	if bytes.Equal(foreign, archive) {
		t.Fatal("the fixture archive carries no source to replace")
	}
	if err := RestoreFieldMember(ctx, tx, store, bytes.NewReader(foreign)); err != nil {
		t.Fatal(err)
	}
	if err := RestoreFieldMember(ctx, tx, store, bytes.NewReader(archive)); err == nil {
		t.Fatal("nonpristine overwrite")
	}
	if !bytes.Equal(archive, mustExport(tx)) {
		t.Fatal("different member after re-export")
	}
	f, err := ReadField(ctx, tx, old, SourceField{Text: "Changed"})
	if err != nil || !f.Outdated || f.Value == nil || !strings.Contains(*f.Value, "Historic") {
		t.Fatalf("historical projection not restored: %+v, %v", f, err)
	}
}
