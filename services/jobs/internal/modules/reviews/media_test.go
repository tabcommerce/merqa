package reviews

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	model "tabcommerce.io/domain/reviews"
	"tabcommerce.io/platform/assetstore"
)

func TestPublicationReusesObjectWithoutFullReadback(t *testing.T) {
	var input bytes.Buffer
	if err := png.Encode(&input, image.NewNRGBA(image.Rect(0, 0, 7, 3))); err != nil {
		t.Fatal(err)
	}
	input.WriteString("private trailing metadata")
	r := model.MediaReservation{MediaScope: model.MediaScope{StoreID: uuid.New(), SourceID: uuid.New(), ReviewID: 7, UploadID: uuid.New()}, MIME: "image/png", Size: int64(input.Len()), SHA256: sha256.Sum256(input.Bytes())}
	stage := "/private/stores/" + r.StoreID.String() + "/reviews/7/stage/" + r.UploadID.String()
	gets, puts := 0, 0
	var output []byte
	var outputKey string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.Method == "GET" && req.URL.Path == stage:
			gets++
			_, _ = w.Write(input.Bytes())
		case req.Method == "PUT":
			puts++
			b, err := io.ReadAll(req.Body)
			if err != nil {
				t.Error(err)
				return
			}
			d := sha256.Sum256(b)
			h := hex.EncodeToString(d[:])
			prefix, _, _ := strings.Cut(stage, "/stage/")
			want := prefix + "/validated/" + r.UploadID.String() + "/" + h
			if req.URL.Path != want || req.Header.Get("X-Amz-Content-Sha256") != h || req.Header.Get("Content-Type") != "image/png" || strings.Contains(req.Header.Get("Cache-Control"), "public") {
				t.Error("PUT not bound to private digest target")
			}
			if puts > 1 && (outputKey != want || !bytes.Equal(b, output)) {
				t.Error("unstable output on retry")
			}
			output, outputKey = b, want
		default:
			t.Errorf("unexpected object I/O: %s %s", req.Method, req.URL.Path)
			w.WriteHeader(400)
		}
	}))
	defer server.Close()
	p := MediaPublisher{Private: assetstore.R2{Endpoint: server.URL, Bucket: "private", AccessKeyID: "key", SecretAccessKey: "secret", HTTP: server.Client()}}
	for range 2 {
		got, err := p.Publish(t.Context(), r)
		if err != nil || "/private/"+got.Key != outputKey || got.Size != int64(len(output)) || got.SHA256 != sha256.Sum256(output) || got.MediaScope != r.MediaScope {
			t.Fatalf("receipt %+v, error %v", got, err)
		}
	}
	if bytes.Contains(output, []byte("private trailing")) {
		t.Fatal("original bytes published")
	}
	if _, err := png.Decode(bytes.NewReader(output)); err != nil {
		t.Fatal(err)
	}
	r.SHA256[0] ^= 0xff
	if got, err := p.Publish(t.Context(), r); err == nil || got.Key != "" {
		t.Fatal("digest mismatch produced a reference")
	}
	if gets != 3 || puts != 2 {
		t.Fatalf("%d GET, %d PUT", gets, puts)
	}
}

func TestModeratedMediaPublication(t *testing.T) {
	t.Run("read gate rechecks live status and exact private scope", func(t *testing.T) {
		scope := model.MediaScope{StoreID: uuid.New(), SourceID: uuid.New(), ReviewID: 1, UploadID: uuid.New()}
		sum := sha256.Sum256([]byte("validated"))
		key, err := scope.ValidatedKey(sum)
		if err != nil {
			t.Fatal(err)
		}
		media := model.ValidatedMedia{MediaScope: scope, MIME: "image/jpeg", Size: 128, Key: key, SHA256: sum}
		state := model.MediaReadState{Media: media}
		check := func(host string, grant *model.MediaScope, allow bool) {
			t.Helper()
			h, err := state.ReadHeaders(scope, grant, host, "ugc.example.test")
			if !allow {
				if err == nil || h != nil {
					t.Fatal("unauthorized read")
				}
				return
			}
			if err != nil || h.Get("Content-Type") != "image/jpeg" || h.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(h.Get("Cache-Control"), "no-store") || !strings.Contains(h.Get("Content-Security-Policy"), "default-src 'none'") {
				t.Fatalf("unsafe headers: %v, %v", h, err)
			}
		}
		check("ugc.example.test", nil, false)
		check("ugc.example.test", &scope, true)
		other := scope
		other.SourceID = uuid.New()
		check("ugc.example.test", &other, false)
		state.ReviewApproved = true
		check("ugc.example.test", nil, false)
		state.MediaApproved = true
		check("ugc.example.test", nil, true)
		check("admin.example.test", nil, false)
		state.ReviewApproved = false
		check("ugc.example.test", nil, false)
		state.Media.Key = "stores/other/stage/raw"
		check("ugc.example.test", &scope, false)
	})
	t.Run("strip JPEG metadata and tails", func(t *testing.T) {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 3, 2)), nil); err != nil {
			t.Fatal(err)
		}
		payload := []byte("Exif\x00\x00private-location")
		seg := []byte{0xff, 0xe1, 0, 0}
		binary.BigEndian.PutUint16(seg[2:], uint16(2+len(payload)))
		b := append([]byte{0xff, 0xd8}, seg...)
		b = append(b, payload...)
		b = append(b, buf.Bytes()[2:]...)
		b = append(b, []byte("private-trailer")...)
		out, err := prepareReviewMedia(t.Context(), b, "image/jpeg")
		if err != nil || bytes.Contains(out, []byte("private-")) {
			t.Fatalf("metadata preserved: %v", err)
		}
		if _, err := jpeg.Decode(bytes.NewReader(out)); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("reject spoofed and oversized images", func(t *testing.T) {
		for _, bad := range []string{"<html>upload</html>", "<svg></svg>", "alert(1)", "\x89PNG\r\n\x1a\ntruncated"} {
			if _, err := prepareReviewMedia(t.Context(), []byte(bad), "image/png"); err == nil {
				t.Fatal("invalid image accepted")
			}
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 8193, 1))); err != nil {
			t.Fatal(err)
		}
		if _, err := prepareReviewMedia(t.Context(), buf.Bytes(), "image/png"); err == nil {
			t.Fatal("extreme dimensions accepted")
		}
	})
	// Tiny synthetic black frames, with silent audio on the two multiplexed clips.
	for _, tc := range []struct {
		name, file, mime string
		valid            bool
	}{
		{"WebP", "WebP.webp", "image/webp", true},
		{"H264", "H264.mp4", "video/mp4", true},
		{"VP8", "VP8.webm", "video/webm", true},
		{"VP9", "VP9.webm", "video/webm", true},
		{"H264 AAC", "avc-audio.mp4", "video/mp4", true},
		{"VP9 Opus", "vp9-audio.webm", "video/webm", true},
		{"MPEG4", "MPEG4.mp4", "video/mp4", false},
		{"long video", "long.mp4", "video/mp4", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, err := os.ReadFile("testdata/" + tc.file)
			if err != nil {
				t.Fatal(err)
			}
			if tc.mime == "image/webp" {
				b = append(b, []byte("private trailing payload")...)
			}
			out, err := prepareReviewMedia(t.Context(), b, tc.mime)
			if tc.valid != (err == nil) {
				t.Fatalf("validation %v", err)
			}
			if !tc.valid {
				return
			}
			if tc.mime == "image/webp" {
				if bytes.Contains(out, []byte("private trailing")) || http.DetectContentType(out) != tc.mime {
					t.Fatal("unstripped WebP")
				}
				return
			}
			if !bytes.Equal(b, out) {
				t.Fatal("video transcoded")
			}
			if _, err := prepareReviewMedia(t.Context(), append(b, []byte("<html>trailing</html>")...), tc.mime); err == nil {
				t.Fatal("video with trailing content accepted")
			}
		})
	}
}

func TestReviewWebPProcessLimits(t *testing.T) {
	linux, err := webPCommand(t.Context(), "linux")
	if err != nil {
		t.Fatal(err)
	}
	darwin, err := webPCommand(t.Context(), "darwin")
	if err != nil {
		t.Fatal(err)
	}
	if len(linux.Args) < 4 || !slices.Equal(linux.Args[:3], []string{"prlimit", "--as=1073741824", "--"}) {
		t.Fatalf("missing Linux address space limit: %v", linux.Args)
	}
	if !slices.Equal(linux.Args[3:], darwin.Args) {
		t.Fatalf("different WebP encoder or resource controls: Linux %v, Darwin %v", linux.Args, darwin.Args)
	}
}

func TestReviewWebPStripsMetadata(t *testing.T) {
	b, err := os.ReadFile("testdata/WebP.webp")
	if err != nil {
		t.Fatal(err)
	}
	canvas := []byte("VP8X\x0a\x00\x00\x00\x04\x00\x00\x00\x0f\x00\x00\x0f\x00\x00")
	data := append(bytes.Clone(b[:12]), canvas...)
	data = append(data, b[12:]...)
	data = append(data, []byte("XMP \x08\x00\x00\x00private!")...)
	binary.LittleEndian.PutUint32(data[4:], uint32(len(data)-8))
	out, err := prepareReviewMedia(t.Context(), data, "image/webp")
	if err != nil || bytes.Contains(out, []byte("private!")) {
		t.Fatalf("WebP metadata: %v", err)
	}
	data[20] |= 2
	if _, err := prepareReviewMedia(t.Context(), data, "image/webp"); err != model.ErrInvalidMedia {
		t.Fatalf("animated WebP: %v", err)
	}
}
