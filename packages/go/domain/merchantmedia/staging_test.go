package merchantmedia

import (
	"crypto/sha256"
	"testing"

	"github.com/google/uuid"
)

func TestUploadKeysAreDerivedFromStoreAndIntent(t *testing.T) {
	upload := Upload{StoreID: uuid.New(), ID: uuid.New(), Size: 100, ContentType: "application/pdf", SHA256: sha256.Sum256([]byte("reserved contents"))}
	key, err := upload.StagingKey()
	want := "stores/" + upload.StoreID.String() + "/stage/" + upload.ID.String()
	if err != nil || key != want {
		t.Fatalf("staging key: %q %v", key, err)
	}
	sameIntent := upload
	sameIntent.StoreID = uuid.New()
	other, err := sameIntent.StagingKey()
	if err != nil || other == key {
		t.Fatalf("upload mapped to another store's key: %q %v", other, err)
	}
	for _, mime := range []string{"image/jpeg", "image/png", "image/webp", "image/gif", "image/avif", "application/pdf", "video/mp4", "video/webm"} {
		got := upload
		got.ContentType = mime
		if _, err := got.StagingKey(); err != nil {
			t.Fatalf("allowed type %s: %v", mime, err)
		}
	}
	for _, mime := range []string{"image/svg+xml", "text/html", "video/quicktime", "application/vnd.apple.mpegurl", "video/mp2t", "application/pdf;test=1", "application/octet-stream"} {
		got := upload
		got.ContentType = mime
		if _, err := got.StagingKey(); err == nil {
			t.Fatalf("invalid type %s was accepted", mime)
		}
	}
	for _, mutation := range []func(*Upload){
		func(u *Upload) { u.ID = uuid.Nil },
		func(u *Upload) { u.StoreID = uuid.Nil },
		func(u *Upload) { u.Size = 0 },
		func(u *Upload) { u.Size = MaxUploadBytes + 1 },
		func(u *Upload) { u.SHA256 = [sha256.Size]byte{} },
	} {
		got := upload
		mutation(&got)
		if _, err := got.StagingKey(); err == nil {
			t.Fatalf("invalid reservation produced an object key: %+v", got)
		}
	}
}

func TestVideoLimitsAreSeparateFromImages(t *testing.T) {
	digest := sha256.Sum256([]byte("payload"))
	cases := []struct {
		mime string
		size int64
		ok   bool
	}{
		{"video/mp4", MaxVideoBytes, true},
		{"video/webm", MaxVideoBytes, true},
		{"video/mp4", MaxVideoBytes + 1, false},
		{"image/png", MaxUploadBytes, true},
		{"image/png", MaxUploadBytes + 1, false},
		{"application/pdf", MaxVideoBytes, false},
	}
	for _, c := range cases {
		if err := ValidatePayload(c.size, c.mime, digest); (err == nil) != c.ok {
			t.Fatalf("%s %d: %v", c.mime, c.size, err)
		}
	}
	if MaxBytes("video/mp4") != MaxVideoBytes || MaxBytes("image/gif") != MaxUploadBytes || MaxBytes("text/html") != 0 {
		t.Fatal("per-type limits disagree with ValidatePayload")
	}
	upload := Upload{StoreID: uuid.New(), ID: uuid.New(), Size: MaxVideoBytes, ContentType: "video/webm", SHA256: digest}
	key, err := upload.PublicKey(uuid.New(), "video/webm", digest)
	if err != nil || key[len(key)-5:] != ".webm" {
		t.Fatalf("video public key: %q %v", key, err)
	}
	if !IsVideo("video/mp4") || IsVideo("image/png") {
		t.Fatal("IsVideo")
	}
}
