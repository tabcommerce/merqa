package stores_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	routes "tabcommerce.io/api/internal/http/routes/stores"
	"tabcommerce.io/api/internal/modules/stores"
	"tabcommerce.io/api/internal/modules/stores/initcmd"
	"tabcommerce.io/platform/pgtest"
)

func TestPrimaryDomainReplacesTemplatePlaceholder(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	id := pgtest.Store(t, db)
	if _, err := db.Exec(t.Context(), "INSERT INTO domains(host,kind) VALUES ('starter.invalid','platform')"); err != nil {
		t.Fatal(err)
	}
	if err := initcmd.Run(t.Context(), db, id.String(), []string{"--primary-domain", "shop.example.com"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	origin, err := stores.ParseOrigin("https://{handle}.example.com")
	if err != nil {
		t.Fatal(err)
	}
	svc := stores.New(stores.Deps{DB: db, Origin: origin, InstallTheme: func(context.Context, uuid.UUID) error { return nil }})
	user := uuid.New()
	if _, err := db.Exec(t.Context(), "INSERT INTO users(id,email,name,password_hash) VALUES ($1,'owner@example.com','Owner','test')", user); err != nil {
		t.Fatal(err)
	}
	created, err := svc.Create(t.Context(), user, "Owner shop")
	if err != nil || len(created.Domains) != 1 || created.Domains[0].Host != "shop.example.com" {
		t.Fatal(created, err)
	}
}

func TestWizardAndCommandShareSetupService(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	id := pgtest.Store(t, db)
	user := uuid.New()
	svc := stores.New(stores.Deps{DB: db})
	router := chi.NewRouter()
	routes.NewHandler(svc).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	request := func(method, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/v1/store/setup", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r = r.WithContext(identity.WithStore(r.Context(), user, id))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	response := request(http.MethodPatch, `{"name":"Vienna","locale":"de_AT","country":"AT","currency":"EUR","timezone":"Europe/Vienna","contact_email":"hi@example.com"}`)
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body)
	}
	other := pgtest.IsolatedPool(t)
	peer := pgtest.Store(t, other)
	err := initcmd.Run(t.Context(), other, peer.String(), []string{"--name", "Vienna", "--locale", "de_AT", "--country", "AT", "--currency", "EUR", "--timezone", "Europe/Vienna", "--contact-email", "hi@example.com"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	got, err := stores.New(stores.Deps{DB: other}).SetupPrefill(t.Context(), user, true)
	if err != nil {
		t.Fatal(err)
	}
	var read struct{ Data stores.SetupSettings }
	got.Prefilled = []string{}
	if err := json.Unmarshal(request(http.MethodGet, "").Body.Bytes(), &read); err != nil || !reflect.DeepEqual(read.Data, got) || got.Locale != "de_AT" {
		t.Fatal(read, got, err)
	}
	var included bool
	if err := db.QueryRow(t.Context(), `SELECT coalesce(checkout_settings #>> '{taxes,display_shop}'='incl' AND checkout_settings #>> '{taxes,display_cart}'='incl',false) FROM commerce.store_settings`).Scan(&included); err != nil || !included {
		t.Fatal("EU display defaults", err)
	}
	var marketName string
	if err := db.QueryRow(t.Context(), "SELECT jsonb_path_query_first(markets,'$[*] ? (@.primary == true)')->>'name' FROM store_markets").Scan(&marketName); err != nil || marketName != "Österreich" {
		t.Fatal(marketName, err)
	}
	bad := request(http.MethodPatch, `{"name":"unsafe","contact_email":"invalid"}`)
	if bad.Code != 422 {
		t.Fatal(bad.Code, bad.Body)
	}
	unchanged, _ := svc.SetupPrefill(t.Context(), user, true)
	if !reflect.DeepEqual(unchanged, got) {
		t.Fatal(unchanged)
	}
}

func TestSetupPublishesPrimaryMarketWithoutDroppingLanguages(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	id := pgtest.Store(t, db)
	for _, args := range [][]string{{"--locale", "fr_FR", "--country", "FR", "--currency", "EUR"}, {"--locale", "de_DE"}} {
		if err := initcmd.Run(t.Context(), db, id.String(), args, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	var languages, currency string
	var count int
	err := db.QueryRow(t.Context(), `SELECT jsonb_path_query_first(markets,'$[*] ? (@.primary == true)')->'languages',jsonb_path_query_first(markets,'$[*] ? (@.primary == true)')->>'currency',jsonb_array_length(markets) FROM store_markets`).Scan(&languages, &currency, &count)
	if err != nil || languages != `["de_DE", "fr_FR"]` || currency != "EUR" || count != 2 {
		t.Fatal(languages, currency, count, err)
	}
	var applied bool
	if err := db.QueryRow(t.Context(), "SELECT directory_revision=revision AND revision>0 FROM store_runtime").Scan(&applied); err != nil || !applied {
		t.Fatal(applied, err)
	}
}

func TestWizardCompletionAndHostPrefill(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	id := pgtest.Store(t, db)
	user := uuid.New()
	if _, err := db.Exec(t.Context(), "INSERT INTO users(id,email,name,password_hash) VALUES ($1,'owner@example.net','Owner','test')", user); err != nil {
		t.Fatal(err)
	}
	svc := stores.New(stores.Deps{DB: db})
	if err := initcmd.Run(t.Context(), db, id.String(), []string{"--contact-email", "first@example.net"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	read, err := svc.SetupPrefill(t.Context(), user, false)
	if err != nil || !reflect.DeepEqual(read.Prefilled, []string{"contact_email"}) || read.CompletedAt != nil {
		t.Fatal(read, err)
	}
	if _, err := svc.SetupPrefill(t.Context(), uuid.New(), false); !errors.Is(err, stores.ErrSetupAccess) {
		t.Fatal(err)
	}
	if _, err := db.Exec(t.Context(), "INSERT INTO memberships(user_id,role) VALUES($1,'owner')", user); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetupPrefill(t.Context(), user, false); !errors.Is(err, stores.ErrSetupAccess) {
		t.Fatal(err)
	}
	complete := true
	email := "new@example.net"
	languages := []string{"de_DE", "fr_FR", "nl_NL"}
	patch := stores.SetupPatch{WizardSetupPatch: stores.WizardSetupPatch{Complete: &complete, ContactEmail: &email, Languages: &languages}}
	saved, err := svc.ApplySetup(t.Context(), id, patch, false)
	if err != nil || len(saved.Settings.Prefilled) != 0 || saved.Settings.CompletedAt == nil || !reflect.DeepEqual(saved.Settings.Languages, languages) {
		t.Fatal(saved, err)
	}
	var locationName string
	if err := db.QueryRow(t.Context(), "SELECT name FROM commerce.stock_locations WHERE location_id=1 AND active").Scan(&locationName); err != nil || locationName != saved.Settings.Name {
		t.Fatal(locationName, err)
	}
	var brandName string
	if err := db.QueryRow(t.Context(), "SELECT checkout_settings #>> '{brand,name}' FROM commerce.store_settings").Scan(&brandName); err != nil || brandName != saved.Settings.Name {
		t.Fatal(brandName, err)
	}

	again, err := svc.ApplySetup(t.Context(), id, patch, false)
	if err != nil || len(again.Changed) != 0 || !reflect.DeepEqual(again.Settings.CompletedAt, saved.Settings.CompletedAt) {
		t.Fatal(again, err)
	}
	summary, err := svc.List(t.Context(), user)
	if err != nil || len(summary) != 1 || !summary[0].SetupCompleted {
		t.Fatal(summary, err)
	}
}
