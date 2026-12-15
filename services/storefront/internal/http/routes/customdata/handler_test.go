package customdata

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
	"tabcommerce.io/platform/riverqueue"
	"tabcommerce.io/platform/sealedbox"
	module "tabcommerce.io/storefront/internal/modules/customdata"
	"tabcommerce.io/storefront/internal/modules/sites"
	themerefs "tabcommerce.io/themeproto/refs"
)

func TestPublicMetaobjectQueryHTTP(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(t.Context(), `INSERT INTO commerce.metaobject_definitions(id,type,name,storefront_access) VALUES(1,'guide','Guide','public_read')`); err != nil {
		t.Fatal(err)
	}
	svc := module.New(module.Deps{Projection: module.Projection{DB: db, CursorKey: key, Now: time.Now}, Host: func(_ context.Context, host string) (uuid.UUID, error) {
		if host != "shop.test" {
			return uuid.Nil, sites.ErrUnknownHost
		}
		return store, nil
	}})
	r := chi.NewRouter()
	Register(r, svc, slog.New(slog.NewTextHandler(io.Discard, nil)))
	for _, tc := range []struct {
		host, body string
		status     int
	}{{"shop.test", `{"type":"guide","select":[]}`, 200}, {"other.test", `{"type":"guide","select":[]}`, 404}, {"shop.test", `{"type":"guide","select":[],"first":500}`, 422}, {"shop.test", `{"store_id":"injected"}`, 422}} {
		req := httptest.NewRequest("POST", "http://"+tc.host+"/api/storefront/v1/metaobjects/query", strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != tc.status {
			t.Fatalf("%s: %d %s", tc.body, w.Code, w.Body.String())
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("query response cacheable")
		}
		if tc.status == 200 && !strings.Contains(w.Body.String(), `"data"`) {
			t.Fatal("missing envelope")
		}
	}

}

func TestEnrolledPublicMetaobjectKeyset(t *testing.T) {
	db := pgtest.PristinePool(t)
	if err := eventbus.Initialize(t.Context(), db, eventbus.Topic); err != nil {
		t.Fatal(err)
	}
	if err := riverqueue.Migrate(t.Context(), db, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	store, peer := pgtest.Store(t, db), uuid.New()
	execSQL := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	execSQL(`INSERT INTO commerce.metaobject_definitions(id,type,name,storefront_access) VALUES(1,'guide','Guide','public_read'),(2,'private_type','Private','none')`)
	execSQL(`INSERT INTO commerce.custom_field_definitions(id,definition_id,key,name,value_type,public) VALUES
			(1,1,'title','Title','single_line_text_field',true),(2,1,'note','Note','single_line_text_field',false)`)
	// Handle order differs from ID order.
	execSQL(`INSERT INTO commerce.metaobject_entries(id,definition_id,handle,status,values_json) VALUES
			(1,1,'guide-z','active','{"title":"Zulu","note":"private-note"}'),
			(2,1,'guide-a','active','{"title":"Alpha","note":"private-note"}'),
			(3,1,'guide-m','active','{"title":"Mike","note":"private-note"}'),
			(4,1,'guide-0','draft','{}'),(5,1,'other','active','{}'),(6,2,'guide-b','active','{}')`)
	read := roletest.Committed(t, db, "../../../../../../db/roles/storefront.sql", "public_customdata_keyset_")
	write := roletest.Committed(t, db, "../../../../../../db/roles/api.sql", "admin_customdata_keyset_")
	var canTouchStamp bool
	if err := write.QueryRow(t.Context(), `SELECT
		has_function_privilege(current_user, 'commerce.touch_metaobject_cursor_revision()', 'EXECUTE') OR
		has_column_privilege(current_user, 'commerce.metaobject_definitions', 'cursor_revision', 'UPDATE')`).Scan(&canTouchStamp); err != nil || canTouchStamp {
		t.Fatalf("API stamp privileges: granted=%v, %v", canTouchStamp, err)
	}
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	r := chi.NewRouter()
	Register(r, module.New(module.Deps{
		Projection: module.Projection{DB: read, CursorKey: key, Now: func() time.Time { return now }},
		Host: func(_ context.Context, host string) (uuid.UUID, error) {
			switch host {
			case "shop.test":
				return store, nil
			case "peer.test":
				return peer, nil
			default:
				return uuid.Nil, sites.ErrUnknownHost
			}
		},
	}), slog.New(slog.DiscardHandler))
	base := data.MetaobjectQuery{Type: "guide", First: 1, Query: "guide-", Sort: "handle", IncludeTotal: true, Select: [][]themerefs.DataStep{{{Key: "title"}}, {{Key: "note"}}}}
	request := func(t *testing.T, host string, in data.MetaobjectQuery, status int) data.MetaobjectQueryResult {
		t.Helper()
		body, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "https://"+host+"/api/storefront/v1/metaobjects/query", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var out struct {
			Data  data.MetaobjectQueryResult
			Error struct{ Code string }
		}
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &out) != nil || strings.Contains(w.Body.String(), "private-note") {
			t.Fatalf("%s %s: %d %s; want %d and no private data", host, body, w.Code, w.Body, status)
		}
		if status == 409 && out.Error.Code != "merqa_custom_data_cursor_invalid" {
			t.Fatalf("expected cursor error, got %s", w.Body)
		}
		return out.Data
	}
	page := func(t *testing.T, in data.MetaobjectQuery, id string, more bool) string {
		t.Helper()
		out := request(t, "shop.test", in, 200)
		if len(out.Nodes) != 1 || out.Nodes[0].ID != id || len(out.Graph.Nodes) != 1 || len(out.Nodes[0].Fields) != 1 || out.Total == nil || *out.Total != 3 || out.PageInfo.EndCursor == nil || out.PageInfo.HasNextPage != more {
			t.Fatalf("page want ID %s, total 3, has next %v; got %+v", id, more, out)
		}
		return *out.PageInfo.EndCursor
	}
	t.Run("one-hop public references", func(t *testing.T) {
		execSQL(`INSERT INTO commerce.metaobject_definitions(id,type,name,storefront_access) VALUES(11,'detail','Detail','public_read')`)
		execSQL(`INSERT INTO commerce.custom_field_definitions(id,definition_id,key,name,value_type,public) VALUES
				(11,1,'detail','Detail','metaobject_reference',true),(12,11,'label','Label','single_line_text_field',true),
				(13,11,'extra','Extra','single_line_text_field',true),(14,11,'note','Note','single_line_text_field',false)`)
		execSQL(`INSERT INTO commerce.custom_field_definitions(id,definition_id,key,name,value_type,public,is_list) VALUES
				(15,1,'details','Details','metaobject_reference',true,true)`)
		execSQL(`INSERT INTO commerce.custom_reference_targets(field_id,target_definition_id) VALUES(11,11),(15,11)`)
		label := "same-store label"
		execSQL(`INSERT INTO commerce.metaobject_entries(id,definition_id,handle,status,values_json)
				VALUES(11,11,'catalog-detail','active',jsonb_build_object('label',$1::text,'extra','unselected','note','private-note'))`, label)
		execSQL(`UPDATE commerce.metaobject_entries SET values_json=values_json||'{"detail":{"kind":"metaobject","id":"11"},"details":[{"kind":"metaobject","id":"11"}]}' WHERE id IN (2,3)`)
		execSQL(`INSERT INTO commerce.custom_reference_edges(definition_id,entry_id,field_id,position,target_definition_id,target_id)
				VALUES(1,2,11,0,11,11),(1,3,11,0,11,11),(1,2,15,0,11,11)`)
		in := base
		in.Select = [][]themerefs.DataStep{{{Key: "title"}}, {{Key: "detail"}, {Key: "label", OnType: "detail"}}, {{Key: "details"}, {Key: "extra"}}}
		out := request(t, "shop.test", in, 200)
		if len(out.Nodes) != 1 || out.Nodes[0].ID != "2" || out.Total == nil || *out.Total != 3 || out.PageInfo.EndCursor == nil {
			t.Fatalf("reference changed root pagination: %+v", out)
		}
		target := out.Graph.Nodes["metaobject:11"]
		if target.ID != "11" || len(target.Fields) != 1 || target.Fields["label"].Value != "same-store label" {
			t.Fatalf("target projection crossed a store or field boundary: %+v", target)
		}
		ref, ok := themerefs.ParseRef(out.Nodes[0].Fields["detail"].Value)
		if !ok || ref.Kind != "metaobject" || ref.ID != "11" || out.Nodes[0].Fields["detail"].Type != "metaobject_reference" ||
			out.Nodes[0].Fields["detail"].IsList || len(out.Nodes[0].Fields) != 2 || len(out.Graph.Nodes) != 2 || len(out.Graph.Roots) != 1 {
			t.Fatalf("wrong graph shape: %+v", out)
		}
		in.After = *out.PageInfo.EndCursor
		execSQL(`UPDATE commerce.metaobject_entries SET values_json=jsonb_set(values_json,'{note}','"private-note changed"') WHERE id=11`)
		request(t, "shop.test", in, 200)
		execSQL(`UPDATE commerce.metaobject_entries SET values_json=jsonb_set(values_json,'{label}','"New label"') WHERE id=11`)
		request(t, "shop.test", in, 409)
		in.After = ""
		out = request(t, "shop.test", in, 200)
		if out.Graph.Nodes["metaobject:11"].Fields["label"].Value != "New label" || out.PageInfo.EndCursor == nil {
			t.Fatalf("fresh query did not pick up target edit: %+v", out)
		}
		// Removing a root edge without changing any scalar or the public target
		// must invalidate the graph cursor, but leave a scalar cursor intact.
		scalar := base
		scalar.After = page(t, scalar, "2", true)
		in.After = *out.PageInfo.EndCursor
		execSQL(`UPDATE commerce.metaobject_entries SET values_json=values_json-'detail' WHERE id=2`)
		execSQL(`DELETE FROM commerce.custom_reference_edges WHERE entry_id=2 AND field_id=11`)
		request(t, "shop.test", in, 409)
		page(t, scalar, "3", true)
		in.After = ""
		without := request(t, "shop.test", in, 200)
		if _, found := without.Nodes[0].Fields["detail"]; found || len(without.Graph.Nodes) != 1 {
			t.Fatalf("removed edge remained in the graph: %+v", without)
		}
		execSQL(`UPDATE commerce.metaobject_entries SET values_json=values_json||'{"detail":{"kind":"metaobject","id":"11"}}' WHERE id=2`)
		execSQL(`INSERT INTO commerce.custom_reference_edges(definition_id,entry_id,field_id,position,target_definition_id,target_id)
			VALUES(1,2,11,0,11,11)`)
		out = request(t, "shop.test", in, 200)
		if out.PageInfo.EndCursor == nil {
			t.Fatal("query did not issue a cursor after restoring the edge")
		}
		in.After = *out.PageInfo.EndCursor
		execSQL(`UPDATE commerce.custom_field_definitions SET public=false WHERE id=11`)
		request(t, "shop.test", in, 409)
		execSQL(`UPDATE commerce.custom_field_definitions SET public=true WHERE id=11`)
		request(t, "shop.test", in, 409)
		in.After = ""
		out = request(t, "shop.test", in, 200)
		if out.PageInfo.EndCursor == nil {
			t.Fatal("query did not issue a cursor after restoring field visibility")
		}
		in.After = *out.PageInfo.EndCursor
		execSQL(`UPDATE commerce.metaobject_entries SET status='draft' WHERE id=11`)
		request(t, "shop.test", in, 409)
		in.After = ""
		out = request(t, "shop.test", in, 200)
		if len(out.Nodes) != 1 || out.Total == nil || *out.Total != 3 || len(out.Graph.Nodes) != 1 {
			t.Fatalf("the hidden target changed roots or remained in the graph: %+v", out)
		}
		if _, found := out.Nodes[0].Fields["detail"]; found {
			t.Fatal("the hidden target's identity remained on the root")
		}
		execSQL(`INSERT INTO commerce.custom_field_definitions(id,definition_id,key,name,value_type,public) VALUES
			(16,1,'mixed','Mixed','mixed_reference',true),(17,1,'private_mixed','Private mixed','mixed_reference',false)`)
		in.Select = [][]themerefs.DataStep{{{Key: "mixed"}, {Key: "label"}}}
		request(t, "shop.test", in, 422) // The declaration matters even without visible edges.
		in.Select[0][1].OnType = "detail"
		request(t, "shop.test", in, 200)
		in.Select = [][]themerefs.DataStep{{{Key: "private_mixed"}, {Key: "label"}}, {{Key: "unknown"}, {Key: "label"}}}
		request(t, "shop.test", in, 200)
	})
	for _, order := range []struct {
		sort    string
		reverse bool
		ids     []string
	}{
		{"handle", false, []string{"2", "3", "1"}},
		{"handle", true, []string{"1", "3", "2"}},
		{"", false, []string{"1", "2", "3"}}, // Omitted sort defaults to ID.
		{"id", true, []string{"3", "2", "1"}},
		{"name", false, []string{"2", "3", "1"}}, // The supported v2 base display name is the handle.
	} {
		t.Run(fmt.Sprintf("%s/reverse=%v", order.sort, order.reverse), func(t *testing.T) {
			in := base
			in.Sort, in.Reverse = order.sort, order.reverse
			for i, id := range order.ids {
				in.After = page(t, in, id, i+1 < len(order.ids))
			}
			out := request(t, "shop.test", in, 200)
			if len(out.Nodes) != 0 || out.PageInfo.HasNextPage || out.PageInfo.EndCursor != nil || out.Total == nil || *out.Total != 3 {
				t.Fatalf("end page: %+v", out)
			}
		})
	}
	t.Run("binding and expiration", func(t *testing.T) {
		in := base
		in.After = page(t, in, "2", true)
		for _, change := range []func(*data.MetaobjectQuery){
			func(q *data.MetaobjectQuery) { q.Query = "guide-m" },
			func(q *data.MetaobjectQuery) { q.Sort = "id" },
			func(q *data.MetaobjectQuery) { q.Reverse = true },
			func(q *data.MetaobjectQuery) { q.Select = [][]themerefs.DataStep{{{Key: "title"}}} },
			func(q *data.MetaobjectQuery) { q.IncludeTotal = false },
			func(q *data.MetaobjectQuery) { q.After = "x" + q.After },
		} {
			changed := in
			change(&changed)
			request(t, "shop.test", changed, 409)
		}
		request(t, "peer.test", in, 409)
		same := in
		same.Query = " GUIDE- "
		page(t, same, "3", true)
		now = now.Add(time.Hour)
		request(t, "shop.test", in, 409)
	})
	t.Run("stale content and schema", func(t *testing.T) {
		in := base
		in.After = page(t, base, "2", true)
		page(t, in, "3", true)
		execSQL(`UPDATE commerce.metaobject_entries SET values_json='{"title":"Private draft"}' WHERE id=4`)
		page(t, in, "3", true)
		execSQL(`UPDATE commerce.metaobject_entries SET values_json=jsonb_set(values_json,'{note}','"private-note changed"'),revision=revision+1 WHERE id=3`)
		page(t, in, "3", true)
		execSQL(`UPDATE commerce.metaobject_definitions SET revision=revision+1 WHERE id=1`)
		page(t, in, "3", true)
		execSQL(`INSERT INTO commerce.custom_field_definitions(id,definition_id,key,name,value_type) VALUES(4,1,'hidden','Hidden','single_line_text_field')`)
		page(t, in, "3", true)
		execSQL(`UPDATE commerce.metaobject_entries SET status='active' WHERE id=4`)
		request(t, "shop.test", in, 409)
		execSQL(`UPDATE commerce.metaobject_entries SET status='draft' WHERE id=4`)
		in.After = page(t, base, "2", true)
		// Even if changes to an entry beyond the cursor cancel each other out, the old revision is stale.
		if _, err := write.Exec(t.Context(), `UPDATE commerce.metaobject_entries SET values_json=jsonb_set(values_json,'{title}','"Mika"'),revision=revision+1 WHERE id=3`); err != nil {
			t.Fatal(err)
		}
		request(t, "shop.test", in, 409)
		execSQL(`UPDATE commerce.metaobject_entries SET values_json=jsonb_set(values_json,'{title}','"Mike"'),revision=revision+1 WHERE id=3`)
		request(t, "shop.test", in, 409)
		in.After = page(t, base, "2", true)
		if _, err := write.Exec(t.Context(), `INSERT INTO commerce.custom_field_definitions(id,definition_id,key,name,value_type,public) VALUES(3,1,'extra','Extra','single_line_text_field',true)`); err != nil {
			t.Fatal(err)
		}
		request(t, "shop.test", in, 409)
		in.After = page(t, base, "2", true)
		execSQL(`UPDATE commerce.custom_field_definitions SET public=false WHERE id=3`)
		request(t, "shop.test", in, 409)
		in.After = page(t, base, "2", true)
		execSQL(`UPDATE commerce.custom_field_definitions SET public=true WHERE id=3`)
		request(t, "shop.test", in, 409)
		in.After = page(t, base, "2", true)
		execSQL(`DELETE FROM commerce.custom_field_definitions WHERE id=3`)
		request(t, "shop.test", in, 409)
		in.After = page(t, base, "2", true)
		var adminRevision int64
		if err := write.QueryRow(t.Context(), `SELECT revision FROM commerce.metaobject_definitions WHERE id=1`).Scan(&adminRevision); err != nil || adminRevision != 2 {
			t.Fatalf("field/entry projection changes must not advance the Admin CAS revision: got %d, %v", adminRevision, err)
		}
		execSQL(`UPDATE commerce.metaobject_definitions SET storefront_access='none',revision=revision+1 WHERE id=1`)
		request(t, "shop.test", in, 409)
		request(t, "shop.test", base, 404)
	})
}

func TestPublicMetaobjectRevisionTracksPublicInsert(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := t.Context()
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `INSERT INTO commerce.metaobject_definitions(id,type,name,storefront_access) VALUES(1,'guide','Guide','public_read')`); err != nil {
		t.Fatal(err)
	}
	stamp := func() string {
		t.Helper()
		var s string
		if err := tx.QueryRow(ctx, `SELECT cursor_revision::text FROM commerce.metaobject_definitions WHERE id=1`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	before := stamp()
	if _, err := tx.Exec(ctx, `INSERT INTO commerce.metaobject_entries(definition_id,handle,status) VALUES(1,'one','active'),(1,'two','active')`); err != nil {
		t.Fatal(err)
	}
	if after := stamp(); before == after {
		t.Fatalf("public entry insert did not change projection stamp %s", after)
	}
}
