package mediapublish

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/domain/merchantmedia"
	"tabcommerce.io/platform/assetstore"
)

func box(kind string, payload []byte) []byte {
	out := make([]byte, 8, 8+len(payload))
	binary.BigEndian.PutUint32(out, uint32(8+len(payload)))
	copy(out[4:], kind)
	return append(out, payload...)
}

func largeBox(kind string, payload []byte) []byte {
	out := make([]byte, 16, 16+len(payload))
	binary.BigEndian.PutUint32(out, 1)
	copy(out[4:], kind)
	binary.BigEndian.PutUint64(out[8:], uint64(16+len(payload)))
	return append(out, payload...)
}

func ftyp(major string, compatible ...string) []byte {
	payload := []byte(major + "\x00\x00\x02\x00")
	for _, brand := range compatible {
		payload = append(payload, brand...)
	}
	return box("ftyp", payload)
}

func join(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

func validMP4() []byte {
	return join(ftyp("isom", "isom", "iso2", "avc1", "mp41"), box("free", nil),
		box("moov", box("mvhd", make([]byte, 100))), box("mdat", bytes.Repeat([]byte{0x42}, 2048)))
}

// ebml encodes an element with a raw ID and a minimal-length size.
func ebml(id uint32, payload []byte) []byte {
	var idBytes []byte
	for shift := 24; shift >= 0; shift -= 8 {
		if b := byte(id >> shift); b != 0 || len(idBytes) > 0 {
			idBytes = append(idBytes, b)
		}
	}
	return append(append(idBytes, ebmlSize(uint64(len(payload)))...), payload...)
}

func ebmlSize(n uint64) []byte {
	for length := 1; length <= 8; length++ {
		if n < (uint64(1)<<(7*length))-1 {
			out := make([]byte, length)
			for i := length - 1; i >= 0; i-- {
				out[i] = byte(n)
				n >>= 8
			}
			out[0] |= 0x80 >> (length - 1)
			return out
		}
	}
	panic("size")
}

func unknownSized(id uint32, payload []byte) []byte {
	return append(append(ebml(id, nil)[:len(ebml(id, nil))-1], 0x01, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff), payload...)
}

func webmHeader(docType string) []byte {
	return ebml(0x1A45DFA3, join(ebml(0x4286, []byte{1}), ebml(0x4282, []byte(docType)), ebml(0x4287, []byte{4})))
}

func webmBody() []byte {
	return join(ebml(0x1549A966, ebml(0x2AD7B1, []byte{0x0f, 0x42, 0x40})), ebml(0x1654AE6B, ebml(0xAE, ebml(0xD7, []byte{1}))),
		ebml(0x1F43B675, join(ebml(0xE7, []byte{0}), ebml(0xA3, bytes.Repeat([]byte{7}, 512)))))
}

func validWebM() []byte { return join(webmHeader("webm"), ebml(0x18538067, webmBody())) }

func TestVideoContainerValidation(t *testing.T) {
	cases := []struct {
		name string
		mime string
		body []byte
		ok   bool
	}{
		{"mp4", "video/mp4", validMP4(), true},
		{"mp4 sized mdat followed by garbage", "video/mp4", join(ftyp("mp42", "mp42", "isom"), largeBox("moov", make([]byte, 40)), box("mdat", nil)[:4], []byte("mdat"), make([]byte, 64)), false},
		{"mp4 trailing to-end mdat", "video/mp4", join(ftyp("mp42", "isom"), largeBox("moov", make([]byte, 40)), []byte{0, 0, 0, 0}, []byte("mdat"), make([]byte, 64)), true},
		{"fragmented mp4", "video/mp4", join(ftyp("iso6", "iso6", "dash"), box("moov", make([]byte, 20)), box("moof", make([]byte, 20)), box("mdat", make([]byte, 20))), true},
		{"html polyglot", "video/mp4", []byte("<html><script>alert(1)</script></html>"), false},
		{"trailing bytes", "video/mp4", append(validMP4(), "<script>"...), false},
		{"missing moov", "video/mp4", join(ftyp("isom", "isom"), box("mdat", make([]byte, 20))), false},
		{"two moov", "video/mp4", join(ftyp("isom", "isom"), box("moov", nil), box("moov", nil), box("mdat", nil)), false},
		{"quicktime brand", "video/mp4", join(ftyp("qt  ", "qt  "), box("moov", nil), box("mdat", nil)), false},
		{"moov before ftyp", "video/mp4", join(box("moov", nil), ftyp("isom", "isom"), box("mdat", nil)), false},
		{"unknown top-level box", "video/mp4", join(ftyp("isom", "isom"), box("moov", nil), box("html", []byte("<b>")), box("mdat", nil)), false},
		{"truncated box", "video/mp4", validMP4()[:len(validMP4())-10], false},
		{"short header", "video/mp4", join(ftyp("isom", "isom"), box("moov", nil), box("mdat", nil), []byte{0, 0, 0}), false},
		{"webm", "video/webm", validWebM(), true},
		{"webm unknown-size segment and cluster", "video/webm", join(webmHeader("webm"), unknownSized(0x18538067, join(webmBody()[:len(webmBody())-len(ebml(0x1F43B675, join(ebml(0xE7, []byte{0}), ebml(0xA3, bytes.Repeat([]byte{7}, 512)))))], unknownSized(0x1F43B675, ebml(0xE7, []byte{0}))))), true},
		{"matroska doctype", "video/webm", join(webmHeader("matroska"), ebml(0x18538067, webmBody())), false},
		{"webm without tracks", "video/webm", join(webmHeader("webm"), ebml(0x18538067, join(ebml(0x1549A966, nil), ebml(0x1F43B675, nil)))), false},
		{"webm trailing bytes", "video/webm", append(validWebM(), "<html>"...), false},
		{"webm unknown segment child", "video/webm", join(webmHeader("webm"), ebml(0x18538067, join(webmBody(), ebml(0x1A45DFA3, nil)))), false},
		{"mp4 bytes declared as webm", "video/webm", validMP4(), false},
		{"webm bytes declared as mp4", "video/mp4", validWebM(), false},
	}
	for _, c := range cases {
		err := validateVideo(bytes.NewReader(c.body), int64(len(c.body)), c.mime)
		if (err == nil) != c.ok {
			t.Errorf("%s: err = %v, want ok = %v", c.name, err, c.ok)
		}
		if err != nil && !errors.Is(err, errInvalidMedia) {
			t.Errorf("%s: invalid structure must be a rejection, got %v", c.name, err)
		}
	}
}

func TestVideoPublicationStreamsTheVerifiedFile(t *testing.T) {
	storeID, uploadID, publishedID := uuid.New(), uuid.New(), uuid.New()
	video := validMP4()
	task := merchantmedia.Upload{StoreID: storeID, ID: uploadID, Size: int64(len(video)), ContentType: "video/mp4", SHA256: sha256.Sum256(video)}
	stagePath := "/private-media/stores/" + storeID.String() + "/stage/" + uploadID.String()
	publicKey := "stores/" + storeID.String() + "/uploads/" + publishedID.String() + "/" + hex.EncodeToString(task.SHA256[:]) + ".mp4"
	var mu sync.Mutex
	puts := 0
	var current, published []byte
	var metadata http.Header
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == "GET" && r.URL.Path == stagePath:
			_, _ = w.Write(current)
		case r.Method == "PUT" && r.URL.Path == "/public-media/"+publicKey:
			puts++
			published, _ = io.ReadAll(r.Body)
			metadata = r.Header.Clone()
		default:
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	defer server.Close()
	bucket := assetstore.R2{Endpoint: server.URL, AccessKeyID: "test-key", SecretAccessKey: "test-secret", HTTP: server.Client()}
	stage, public := bucket, bucket
	stage.Bucket, public.Bucket = "private-media", "public-media"
	publisher := mediaPublisher{stage: stage, public: public}
	attempt := func(body []byte) (publication, error) {
		mu.Lock()
		current = body
		mu.Unlock()
		return publisher.prepare(t.Context(), task, publishedID)
	}
	// Same length, different bytes: the reserved digest refuses it before any write.
	swapped := append([]byte(nil), video...)
	swapped[len(swapped)-1] ^= 1
	if _, err := attempt(swapped); !errors.Is(err, errInvalidMedia) {
		t.Fatalf("replaced video: %v", err)
	}
	if _, err := attempt(video[:len(video)-1]); !errors.Is(err, errInvalidMedia) {
		t.Fatalf("short video: %v", err)
	}
	spoof := append([]byte("<html>"), make([]byte, len(video)-6)...)
	spoofTask := task
	spoofTask.SHA256 = sha256.Sum256(spoof)
	mu.Lock()
	current = spoof
	mu.Unlock()
	if _, err := publisher.prepare(t.Context(), spoofTask, publishedID); !errors.Is(err, errInvalidMedia) {
		t.Fatalf("spoofed container: %v", err)
	}
	file, err := attempt(video)
	if err != nil {
		t.Fatal(err)
	}
	temp := file.file.Name()
	if file.key != publicKey || file.size != int64(len(video)) || file.contentType != "video/mp4" || file.contentDisposition != "" {
		t.Fatalf("prepared publication: %+v", file)
	}
	// The verified snapshot is what gets published, even if staging changes afterwards.
	mu.Lock()
	current = swapped
	mu.Unlock()
	if err := file.put(t.Context(), public); err != nil {
		t.Fatal(err)
	}
	file.close()
	if _, err := os.Stat(temp); !os.IsNotExist(err) {
		t.Fatalf("temporary snapshot was not removed: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if puts != 1 || !bytes.Equal(published, video) || metadata.Get("Content-Type") != "video/mp4" ||
		metadata.Get("Content-Disposition") != "" || metadata.Get("If-None-Match") != "*" {
		t.Fatalf("published %d writes, %d bytes, metadata %v", puts, len(published), metadata)
	}
}
