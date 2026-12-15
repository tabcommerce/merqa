package media

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/platform/membudget"
	"tabcommerce.io/platform/pgtest"
)

func TestUploadReencodesImageAndRejectsMimeMismatch(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	l := Library{DB: db, Root: t.TempDir()}
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	b.WriteString("discard trailer")
	id, err := l.Upload(t.Context(), store, "test.png", "image/png", "", b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	var size int
	var w, h int
	if err = db.QueryRow(t.Context(), `SELECT size_bytes,width,height FROM commerce.media_files WHERE id=$1`, id).Scan(&size, &w, &h); err != nil || w != 3 || h != 2 || size >= b.Len() {
		t.Fatalf("metadata %d %d %d: %v", size, w, h, err)
	}
	if _, err = l.Upload(t.Context(), store, "test.pdf", "application/pdf", "", b.Bytes()); err == nil {
		t.Fatal("mismatched type accepted")
	}
}

func TestUploadJPEGWithPaddingBeforeFirstMarker(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	l := Library{DB: db, Root: t.TempDir()}
	src := taggedPhoto("image/jpeg", testPhoto(t, 80, 48, "image/jpeg"), 6)
	padded := append([]byte{0xff, 0xd8, 'a', 'b', 'c'}, src[2:]...)
	if _, err := l.Upload(t.Context(), store, "portrait.jpg", "image/jpeg", "", padded); err != nil {
		t.Fatal(err)
	}
	for _, body := range [][]byte{padded[:5], padded[:len(padded)/2]} {
		if _, err := l.Upload(t.Context(), store, "bad.jpg", "image/jpeg", "", body); err == nil {
			t.Fatal("accepted incomplete JPEG")
		}
	}
}

func TestUploadStoresOrientedDimensions(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	l := Library{DB: db, Root: t.TempDir()}
	for _, mime := range []string{"image/jpeg", "image/png"} {
		src := taggedPhoto(mime, testPhoto(t, 80, 48, mime), 6)
		id, err := l.Upload(t.Context(), store, "portrait."+mime[6:], mime, "", src)
		if err != nil {
			t.Fatal(err)
		}
		var w, h int
		if err = db.QueryRow(t.Context(), `SELECT width,height FROM commerce.media_files WHERE id=$1`, id).Scan(&w, &h); err != nil || w != 48 || h != 80 {
			t.Fatalf("%s stored %dx%d: %v", mime, w, h, err)
		}
	}
}

func TestMediaContainerMustCoverWholeUpload(t *testing.T) {
	l := Library{}
	for _, test := range []struct {
		name, mime string
		body       []byte
	}{
		{"guide.pdf", "application/pdf", []byte("%PDF-1.4\n%%EOF\ntrailing")},
		{"clip.mp4", "video/mp4", []byte("\x00\x00\x00\x18ftypisom\x00\x00\x00\x00isommp42\x00\x00\x00\x08moov")},
		{"clip.webm", "video/webm", []byte("\x1a\x45\xdf\xa3\x80")},
	} {
		if _, err := l.Upload(t.Context(), uuid.New(), test.name, test.mime, "", test.body); !errors.Is(err, errInvalidFile) {
			t.Errorf("%s: %v", test.name, err)
		}
	}
}

func TestOversizedDecodeRejectedBeforePixelRead(t *testing.T) {
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	body := b.Bytes()[:33]
	binary.BigEndian.PutUint32(body[16:], 6000)
	binary.BigEndian.PutUint32(body[20:], 4000)
	binary.BigEndian.PutUint32(body[29:], crc32.ChecksumIEEE(body[12:29]))
	membudget.Install(membudget.New(128<<20, 2))
	defer membudget.Install(nil)
	_, err := new(Library).Upload(t.Context(), uuid.New(), "test.png", "image/png", "", body)
	var e *adminerr.Error
	if !errors.As(err, &e) || e.Code != "image_memory_limit" {
		t.Fatal(err)
	}
}

func TestRasterBudgetRejectsTruncationAndReleases(t *testing.T) {
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, 32, 32))); err != nil {
		t.Fatal(err)
	}
	budget := membudget.New(256<<20, 2)
	membudget.Install(budget)
	defer membudget.Install(nil)
	_, err := new(Library).Upload(t.Context(), uuid.New(), "small.png", "image/png", "", b.Bytes()[:33])
	if !errors.Is(err, errInvalidFile) {
		t.Fatalf("truncated pixels: %v", err)
	}
	done, err := budget.Acquire(t.Context(), 112<<20, membudget.Customer, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	done()
}

func TestLargeJPEGNormalizesWithoutAncillaryData(t *testing.T) {
	if _, err := exec.LookPath("jpegtran"); err != nil {
		t.Skip("requires release image jpegtran")
	}
	var b bytes.Buffer
	const w, h = 1600, 1200
	if err := jpeg.Encode(&b, image.NewRGBA(image.Rect(0, 0, w, h)), nil); err != nil {
		t.Fatal(err)
	}
	data := append([]byte{0xff, 0xd8, 0xff, 0xfe, 0, 8, 'S', 'E', 'C', 'R', 'E', 'T'}, b.Bytes()[2:]...)
	data = append(data, []byte("trailer")...)
	result, err := normalize(t.Context(), bytes.NewReader(data), "image/jpeg", data[:512], w, h, 1)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(result, []byte("SECRET")) || bytes.Contains(result, []byte("trailer")) {
		t.Fatal("metadata retained")
	}
	if _, err := jpeg.Decode(bytes.NewReader(result)); err != nil {
		t.Fatal(err)
	}
	if _, err := normalize(t.Context(), bytes.NewReader(data[:len(data)/2]), "image/jpeg", data[:512], w, h, 1); err == nil {
		t.Fatal("truncated JPEG accepted")
	}
}

func TestDeepPNGPreservesSamplesAndStripsText(t *testing.T) {
	if _, err := exec.LookPath("convert"); err != nil {
		t.Skip("requires release image ImageMagick Q16")
	}
	img := image.NewNRGBA64(image.Rect(0, 0, 10, 10))
	img.SetNRGBA64(2, 2, color.NRGBA64{R: 0x1234, G: 0x5678, B: 0xabcd, A: 65535})
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	data := append([]byte{}, b.Bytes()[:33]...)
	chunk := []byte("tEXtCaption\x00SECRET")
	data = binary.BigEndian.AppendUint32(data, uint32(len(chunk)-4))
	data = append(data, chunk...)
	data = binary.BigEndian.AppendUint32(data, crc32.ChecksumIEEE(chunk))
	data = append(data, b.Bytes()[33:]...)
	result, err := normalize(t.Context(), bytes.NewReader(data), "image/png", data, 10, 10, 1)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(result, []byte("SECRET")) {
		t.Fatal("metadata retained")
	}
	out, err := png.Decode(bytes.NewReader(result))
	if err != nil {
		t.Fatal(err)
	}
	if color.NRGBA64Model.Convert(out.At(2, 2)) != img.At(2, 2) {
		t.Fatal("lost 16-bit pixel precision")
	}
}

func TestAnimatedWebPExceedingCodecMemoryRejectedBeforeLaunch(t *testing.T) {
	// 6000 x 4000, VP8X animation flag. No ANMF data is required for admission.
	header := append([]byte("RIFF\x16\x00\x00\x00WEBPVP8X\x0a\x00\x00\x00"), 2, 0, 0, 0, 0x6f, 0x17, 0, 0x9f, 0x0f, 0)
	membudget.Install(membudget.New(256<<20, 2))
	defer membudget.Install(nil)
	_, err := new(Library).Upload(t.Context(), uuid.New(), "huge.webp", "image/webp", "", header)
	var e *adminerr.Error
	if !errors.As(err, &e) || e.Code != "image_memory_limit" {
		t.Fatal(err)
	}
}

func TestPNGOverLimitRetriesOriginalCompression(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "png")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	// Simulate a first attempt that exhausts output space. The second
	// attempt must start from a clean file, never append to a partial PNG.
	if _, err = f.WriteString("discard"); err != nil {
		t.Fatal(err)
	}
	dst := &boundedImage{dst: f, size: MaxLibraryBytes}
	img := image.NewGray(image.Rect(0, 0, 1200, 1000))
	if err = encodePNG(dst, img); err != nil {
		t.Fatal(err)
	}
	var want bytes.Buffer
	if err = png.Encode(&want, img); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(f.Name())
	if err != nil || !bytes.Equal(got, want.Bytes()) || dst.size != int64(want.Len()) {
		t.Fatal("did not preserve the original encoding fallback", err)
	}
}

func TestJPEGWarningsDoNotMaskTruncation(t *testing.T) {
	if _, err := exec.LookPath("jpegtran"); err != nil {
		t.Skip("requires release image jpegtran")
	}
	const w, h = 1408, 864
	var b bytes.Buffer
	if err := jpeg.Encode(&b, image.NewGray(image.Rect(0, 0, w, h)), nil); err != nil {
		t.Fatal(err)
	}
	// Insert an APP0 segment with a future JFIF revision and junk before
	// a marker. Go's JPEG decoder consumes both variants completely.
	raw := b.Bytes()
	extra := append([]byte{0xff, 0xd8, 'a', 'b', 'c'}, raw[2:]...)
	version := append([]byte("\xff\xd8\xff\xe0\x00\x10JFIF\x00\x08\x01\x00\x00\x01\x00\x01\x00\x00"), raw[2:]...)
	for _, tc := range []struct {
		name string
		data []byte
		ok   bool
	}{
		{"padding", extra, true}, {"revision", version, true}, {"missing EOI", extra[:len(extra)-2], false},
		{"short scan", append(bytes.Clone(extra[:len(extra)/2]), 0xff, 0xd9), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.ok {
				if _, err := jpeg.Decode(bytes.NewReader(tc.data)); err != nil {
					t.Fatal(err)
				}
			}
			out, err := normalize(t.Context(), bytes.NewReader(tc.data), "image/jpeg", tc.data[:512], w, h, 1)
			if (err == nil) != tc.ok {
				t.Fatalf("expected accepted=%t, got %v", tc.ok, err)
			}
			if tc.ok {
				if _, err := jpeg.Decode(bytes.NewReader(out)); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
