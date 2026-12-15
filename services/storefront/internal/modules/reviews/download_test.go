package reviews

import (
	"context"
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	model "tabcommerce.io/domain/reviews"
	"tabcommerce.io/platform/assetstore"
)

func TestUGCRangeRechecksApproval(t *testing.T) {
	const data = "decoded JPEG bytes"
	store := uuid.New()
	obj := model.ValidatedMedia{MediaScope: model.MediaScope{StoreID: store, SourceID: uuid.New(), ReviewID: 11, UploadID: uuid.New()}, MIME: "image/jpeg", Size: int64(len(data)), SHA256: sha256.Sum256([]byte(data))}
	obj.Key, _ = obj.ValidatedKey(obj.SHA256)
	reads := 0
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads++
		if r.URL.Path != "/ugc/"+obj.Key {
			t.Errorf("incorrect object key %s", r.URL.Path)
		}
		w.Write([]byte(data))
	}))
	defer upstream.Close()
	approved := false
	g := UGCDownload{Host: "reviews-ugc.example", Private: assetstore.R2{Endpoint: upstream.URL, Bucket: "ugc", AccessKeyID: "stage", SecretAccessKey: "not-in-response", HTTP: upstream.Client()}, Lookup: func(_ context.Context, s uuid.UUID, id int64) (model.ValidatedMedia, error) {
		if !approved || s != store || id != 17 {
			return model.ValidatedMedia{}, ErrMediaNotVisible
		}
		return obj, nil
	}}
	get := func(host string, s uuid.UUID, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "https://"+host+"/reviews/"+s.String()+"/17", nil)
		r.Header.Set("Range", "bytes=2-4")
		g.ServeHTTP(w, r)
		if w.Code != want || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatalf("%d headers=%v", w.Code, w.Header())
		}
		if want == 206 && (w.Body.String() != data[2:5] || w.Header().Get("Content-Disposition") != "inline" || w.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'none'")) {
			t.Fatal("unsafe or incorrect range")
		}
	}
	get(g.Host, store, 404)
	approved = true
	get("admin.example", store, 404)
	get(g.Host, uuid.New(), 404)
	get(g.Host, store, 206)
	bad := httptest.NewRequest("GET", "https://"+g.Host+"/reviews/"+store.String()+"/17", nil)
	bad.Header.Set("Range", "bytes=99-100")
	w := httptest.NewRecorder()
	g.ServeHTTP(w, bad)
	if w.Code != 416 || !strings.Contains(w.Result().Header.Get("Cache-Control"), "no-store") {
		t.Fatalf("range error must not cache a private object's size: %d %v", w.Code, w.Result().Header)
	}
	approved = false
	get(g.Host, store, 404)
	if reads != 2 {
		t.Fatalf("unauthorized requests read private objects: %d", reads)
	}
}
