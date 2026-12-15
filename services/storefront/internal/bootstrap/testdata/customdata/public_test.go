package customdata

import (
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"regexp"
	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/pgtest/roletest"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/storefront/internal/bootstrap"
	"tabcommerce.io/storefront/internal/svc"
)

func TestReadEnrolledMetaobjects(t *testing.T) {
	store, peer := uuid.MustParse(os.Getenv("CUSTOM_STORE")), uuid.MustParse(os.Getenv("CUSTOM_PEER"))
	for _, s := range []uuid.UUID{store, peer} {
		env := "CUSTOM_DSN"
		if s == peer {
			env = "CUSTOM_PEER_DSN"
		}
		cfg, err := pgxpool.ParseConfig(os.Getenv(env))
		if err != nil || !regexp.MustCompile(`^pgtest_c_[0-9]+_[0-9]+$`).MatchString(cfg.ConnConfig.Database) {
			t.Fatal("expected a disposable clone")
		}
		admin, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(admin.Close)
		db := roletest.Committed(t, admin, "../../../../../../db/roles/storefront.sql", "p5_cd_public_")
		key, _ := sealedbox.GenerateKey()
		sc := &svc.ServiceContext{DB: db, Logger: slog.New(slog.DiscardHandler), Now: time.Now, SealingKey: key, Config: svc.Config{Environment: "development", Secure: true, PreviewDomain: "preview.test"}}
		router := bootstrap.NewRouter(sc, bootstrap.NewModules(sc))
		r := httptest.NewRequest("POST", "https://"+s.String()+".test/api/storefront/v1/metaobjects/query", strings.NewReader(`{"type":"guide","include_total":true,"first":2,"select":[[{"key":"title"}],[{"key":"note"}]]}`))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		var result struct{ Data data.MetaobjectQueryResult }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") || strings.Contains(w.Body.String(), "merchant-only") {
			t.Fatalf("query: %d %s", w.Code, w.Body)
		}
		out := result.Data
		n := 1
		if s == store && os.Getenv("CUSTOM_PHASE") == "draft" {
			n = 0
		}
		if out.Total == nil || *out.Total != n || len(out.Nodes) != n || len(out.Graph.Nodes) != n {
			t.Fatalf("wrong visibility: %+v", out)
		}
		if n == 0 {
			continue
		}
		node := out.Nodes[0]
		if node.ID != os.Getenv("CUSTOM_ENTRY") {
			t.Fatal(node)
		}
		if s == store {
			if node.Fields["title"].Value != "Public guide" || len(node.Fields) != 1 {
				t.Fatal(node)
			}
		} else if node.Fields["title"].Value != "Peer guide" || node.Fields["note"].Value != "peer-only" {
			t.Fatal(node)
		}
	}
}
