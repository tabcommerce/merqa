package mediapublish

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/domain/merchantmedia"
	"tabcommerce.io/platform/assetstore"
)

func TestPublishStagedPDF(t *testing.T) {
	qpdf, err := exec.LookPath("qpdf")
	if err != nil {
		t.Skip("install qpdf to run the PDF publication acceptance")
	}
	storeID, uploadID, publishedID := uuid.New(), uuid.New(), uuid.New()
	document := validPDF()
	task := merchantmedia.Upload{StoreID: storeID, ID: uploadID, Size: int64(len(document)), ContentType: "application/pdf", SHA256: sha256.Sum256(document)}
	stagePath := "/private-media/stores/" + storeID.String() + "/stage/" + uploadID.String()
	publicKey := "stores/" + storeID.String() + "/uploads/" + publishedID.String() + "/" + hex.EncodeToString(task.SHA256[:]) + ".pdf"
	var mu sync.Mutex
	gets, puts := 0, 0
	var current, published []byte
	var metadata http.Header
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == "GET" && r.URL.Path == stagePath:
			gets++
			_, _ = w.Write(current)
		case r.Method == "PUT" && r.URL.Path == "/public-media/"+publicKey:
			puts++
			if published != nil && r.Header.Get("If-None-Match") == "*" {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			published, _ = io.ReadAll(r.Body)
			metadata = r.Header.Clone()
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	defer server.Close()
	bucket := assetstore.R2{Endpoint: server.URL, AccessKeyID: "test-key", SecretAccessKey: "test-secret", HTTP: server.Client()}
	stage, public := bucket, bucket
	stage.Bucket, public.Bucket = "private-media", "public-media"
	publisher := mediaPublisher{stage: stage, public: public, pdf: qpdf}
	publish := func() (string, error) {
		file, err := publisher.prepare(t.Context(), task, publishedID)
		if err != nil {
			return "", err
		}
		return file.key, file.put(t.Context(), public)
	}

	mu.Lock()
	current = bytes.Replace(document, []byte("200 200"), []byte("300 300"), 1)
	mu.Unlock()
	_, err = publish()
	mu.Lock()
	writes := puts
	mu.Unlock()
	if !errors.Is(err, errInvalidMedia) || writes != 0 {
		t.Fatalf("replaced object was published: %v, writes = %d", err, writes)
	}
	if _, err := (mediaPublisher{stage: stage, public: stage, pdf: qpdf}).prepare(t.Context(), task, publishedID); err == nil {
		t.Fatal("publisher accepted the same bucket for staging and publication")
	}
	mu.Lock()
	current = document
	mu.Unlock()
	key, err := publish()
	mu.Lock()
	publishedBody, publishedMetadata := published, metadata
	mu.Unlock()
	if err != nil || key != publicKey || !bytes.Equal(publishedBody, document) {
		t.Fatalf("valid PDF not published: %q, %v", key, err)
	}
	if publishedMetadata.Get("Content-Type") != "application/pdf" || publishedMetadata.Get("Content-Disposition") != "attachment" ||
		!strings.Contains(publishedMetadata.Get("Cache-Control"), "immutable") || publishedMetadata.Get("If-None-Match") != "*" {
		t.Fatalf("unexpected public metadata: %v", publishedMetadata)
	}
	if key, err := publish(); err != nil || key != publicKey {
		t.Fatalf("safe retry failed: %q, %v", key, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if gets != 3 || puts != 2 {
		t.Fatalf("expected a single snapshot and zero read-back per attempt, got %d reads and %d writes", gets, puts)
	}
}
