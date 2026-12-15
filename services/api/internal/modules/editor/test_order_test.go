package editor

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/modules/commercepreview"
	"tabcommerce.io/api/internal/modules/themes"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
)

// An editor preview of a store that has only its own rows (no connection row) opens, draws its commerce
// sample from those rows and places no order: the test-order capability is never advertised and a confirmed
// request is refused without writing anything.
func TestEditorPreviewReadsNativeSampleAndPlacesNoOrder(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	peerDB := pgtest.IsolatedPool(t)
	store, empty := pgtest.Store(t, db), pgtest.Store(t, peerDB)
	if _, err := db.Exec(ctx, `INSERT INTO commerce.products(title,slug,product_kind,status,regular_price) VALUES('Mug','mug','simple','active',12)`); err != nil {
		t.Fatal(err)
	}
	acquired := map[uuid.UUID]commercepreview.Sample{}
	instance := func(db *pgxpool.Pool) (*Service, *themes.Service) {
		themeService := themes.New(themes.Deps{DB: db, Assets: assetstore.Dir{Root: t.TempDir()}})
		samples := &commercepreview.Service{DB: db}

		s := New(Deps{DB: db, Documents: themeService.Documents, Now: time.Now, PreviewOrigin: "https://{token}.preview.test",
			AcquireSample: func(ctx context.Context, storeID, themeID, revisionID, sessionID uuid.UUID) error {
				refs, err := themeService.PreviewRefs(ctx, storeID, themeID, revisionID)
				if err != nil {
					return err
				}
				sample, err := samples.Open(ctx, storeID, sessionID, refs)
				acquired[sessionID] = sample
				return err
			}})
		return s, themeService
	}
	s, ts := instance(db)
	peer, peerThemes := instance(peerDB)
	open := func(s *Service, themeService *themes.Service, store uuid.UUID, kind string) PreviewSession {
		t.Helper()
		th, err := themeService.InstallStarter(ctx, store, "")
		if err != nil {
			t.Fatal(err)
		}
		session, err := s.CreatePreviewSession(ctx, store, th.ID, kind)
		if err != nil {
			t.Fatalf("open %s preview: %v", kind, err)
		}
		return session
	}
	edit := open(s, ts, store, "editor")
	sample := acquired[edit.ID]
	if sample.Empty() || !sample.Discovered || len(sample.Entries) != 1 || sample.Entries[0].Handle != "mug" {
		t.Fatalf("native sample of the editor preview: %+v", sample)
	}
	// A store with an empty catalog opens its preview too: its sample has no product.
	bare := open(peer, peerThemes, empty, "editor")
	if got := acquired[bare.ID]; !got.Empty() || len(got.Entries) != 0 {
		t.Fatalf("sample of an empty catalog: %+v", got)
	}
	if edit.CanCreateTestOrder || bare.CanCreateTestOrder {
		t.Fatal("a preview advertised test orders")
	}
	command := uuid.New()
	for _, c := range []struct {
		command   uuid.UUID
		confirmed bool
		want      error
	}{{command, false, ErrTestOrderUnconfirmed}, {uuid.Nil, true, ErrTestOrderUnconfirmed}, {command, true, ErrTestOrderNotAdmitted}} {
		if id, err := s.CreatePreviewTestOrder(ctx, store, edit.ID, c.command, c.confirmed); !errors.Is(err, c.want) || id != 0 {
			t.Fatalf("test order (confirmed %v): %d %v, want %v", c.confirmed, id, err, c.want)
		}
	}
	var orders int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM commerce.orders WHERE true`).Scan(&orders); err != nil || orders != 0 {
		t.Fatalf("%d orders: %v", orders, err)
	}
}
