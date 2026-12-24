package externalapps

import (
	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"strings"
	"tabcommerce.io/domain/placements"
	"testing"
)

func TestPlacementOwnerRoutes(t *testing.T) {
	f := fixture(t)
	r := chi.NewRouter()
	RegisterPlacements(humachi.New(r, huma.DefaultConfig("test", "1")), placements.New(f.db, true))
	f.router = r
	const slot = "/placements/checkout"
	const save = `{"action":"save","idempotency_key":"one","expected_revision":0,"draft":[]}`
	const preview = `{"target":"checkout.shipping"}`
	for _, in := range [][3]string{{"GET", "/extensions", ""}, {"GET", slot, ""}, {"POST", slot, save}, {"POST", slot + "/preview", preview}} {
		for user, want := range map[uuid.UUID]int{uuid.Nil: 401, uuid.New(): 403} {
			w := f.admin(in[0], in[1], in[2], user)
			if w.Code != want {
				t.Fatal(in, w.Code, w.Body.String())
			}
		}
		success(t, f.admin(in[0], in[1], in[2], f.owner))
	}
	for _, in := range []struct {
		path, body string
		want       int
	}{
		{slot, save, 200},
		{slot, strings.Replace(save, "one", "two", 1), 409},
		{slot, strings.Replace(save, `,"draft":[]`, "", 1), 422},
		{slot, strings.Replace(save, `"draft":[]`, `"draft":[{"id":"shipping","target":"checkout.shipping","path":"checkout/x.txt","installation_id":"`+uuid.NewString()+`"}]`, 1), 409},
		{slot + "/preview", `{"target":"theme.embed"}`, 422},
		{"/placements/" + uuid.NewString(), save, 404},
	} {
		if w := f.admin("POST", in.path, in.body, f.owner); w.Code != in.want {
			t.Fatal(in, w.Code, w.Body.String())
		}
	}
	if state := success(t, f.admin("GET", slot, "", f.owner)); !strings.Contains(state, `"revision":1`) || !strings.Contains(state, `"draft":[]`) {
		t.Fatal(state)
	}
	if f.calls.Load() != 0 {
		t.Fatal("contacted publisher")
	}
}
