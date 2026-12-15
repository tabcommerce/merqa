package media

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os/exec"
	"testing"
)

func testTIFF(n byte) []byte {
	return []byte{'I', 'I', 42, 0, 8, 0, 0, 0, 1, 0, 0x12, 1, 3, 0, 1, 0, 0, 0, n, 0, 0, 0, 0, 0, 0, 0}
}

func TestTIFFOrientation(t *testing.T) {
	for _, tc := range []struct {
		data []byte
		want int
	}{
		{testTIFF(8), 8}, {testTIFF(9), 0}, {testTIFF(3)[:20], 0},
		{[]byte{'M', 'M', 0, 42, 0, 0, 0, 8, 0, 1, 1, 0x12, 0, 3, 0, 0, 0, 1, 0, 5, 0, 0}, 5},
		{[]byte{'I', 'I', 42, 0, 255, 255, 255, 255}, 0},
	} {
		if got := tiffOrientation(bytes.NewReader(tc.data)); got != tc.want {
			t.Errorf("%x got %d want %d", tc.data, got, tc.want)
		}
	}
}

func testPhoto(t *testing.T, w, h int, mime string) []byte {
	t.Helper()
	gray := image.NewGray(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			gray.SetGray(x, y, color.Gray{Y: byte(32 + 64*(x*2/w+2*(y*2/h)))})
		}
	}
	var buf bytes.Buffer
	if mime == "image/jpeg" {
		if err := jpeg.Encode(&buf, gray, nil); err != nil {
			t.Fatal(err)
		}
	} else if err := png.Encode(&buf, gray); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func taggedPhoto(mime string, data []byte, n byte) []byte {
	meta := append(testTIFF(n), []byte("SECRET")...)
	if mime == "image/jpeg" {
		app := append([]byte("Exif\x00\x00"), meta...)
		header := binary.BigEndian.AppendUint16([]byte{0xff, 0xd8, 0xff, 0xe1}, uint16(len(app)+2))
		return append(append(header, app...), data[2:]...)
	}
	chunk := append([]byte("eXIf"), meta...)
	header := binary.BigEndian.AppendUint32(bytes.Clone(data[:33]), uint32(len(meta)))
	header = binary.BigEndian.AppendUint32(append(header, chunk...), crc32.ChecksumIEEE(chunk))
	return append(header, data[33:]...)
}

func checkCorners(t *testing.T, im image.Image, w, h, n int) {
	t.Helper()
	want := []string{"", "ABCD", "BADC", "DCBA", "CDAB", "ACBD", "CADB", "DBCA", "BDAC"}[n]
	if n >= 5 {
		w, h = h, w
	}
	if im.Bounds() != image.Rect(0, 0, w, h) {
		t.Fatalf("size %v want %dx%d", im.Bounds(), w, h)
	}
	var got []byte
	for _, p := range []image.Point{{w / 4, h / 4}, {3 * w / 4, h / 4}, {w / 4, 3 * h / 4}, {3 * w / 4, 3 * h / 4}} {
		y := color.GrayModel.Convert(im.At(p.X, p.Y)).(color.Gray).Y
		got = append(got, 'A'+y/64)
	}
	if string(got) != want {
		t.Fatalf("corners %s want %s", got, want)
	}
}

func TestPhotoOrientation(t *testing.T) {
	for _, tc := range []struct {
		mime string
		w, h int
	}{{"image/png", 80, 48}, {"image/jpeg", 80, 48}, {"image/jpeg", 1408, 864}, {"image/jpeg", 1409, 865}} {
		t.Run(fmt.Sprintf("%s-%d", tc.mime, tc.w), func(t *testing.T) {
			if tc.w > 1000 {
				for _, tool := range []string{"jpegtran", "convert"} {
					if _, err := exec.LookPath(tool); err != nil {
						t.Skip("requires release codecs")
					}
				}
			}
			base := testPhoto(t, tc.w, tc.h, tc.mime)
			for n := 1; n <= 8; n++ {
				data := taggedPhoto(tc.mime, base, byte(n))
				if got := photoOrientation(bytes.NewReader(data), tc.mime); got != n {
					t.Fatalf("got %d want %d", got, n)
				}
				w, h := tc.w, tc.h
				if n >= 5 {
					w, h = h, w
				}
				out, err := normalize(t.Context(), bytes.NewReader(data), tc.mime, data, int32(w), int32(h), n)
				if err != nil || bytes.Contains(out, []byte("SECRET")) {
					t.Fatalf("normalize orientation %d: %v", n, err)
				}
				img, _, err := image.Decode(bytes.NewReader(out))
				if err != nil {
					t.Fatal(err)
				}
				checkCorners(t, img, tc.w, tc.h, n)
			}
		})
	}
}

func TestWebPOrientation(t *testing.T) {
	if _, err := exec.LookPath("convert"); err != nil {
		t.Skip("requires release codecs")
	}
	pipe := func(data []byte, in, out string) []byte {
		cmd := exec.CommandContext(t.Context(), "convert", in, "-strip", out)
		cmd.Stdin = bytes.NewReader(data)
		b, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	webp := pipe(testPhoto(t, 80, 48, "image/png"), "png:-", "webp:-")
	for n := 1; n <= 8; n++ {
		// Write VP8X and a trailing EXIF chunk. Both raw TIFF and Exif prefixes occur in WebP.
		data := append(bytes.Clone(webp[:12]), []byte("VP8X\x0a\x00\x00\x00\x08\x00\x00\x00\x4f\x00\x00\x2f\x00\x00")...)
		data = append(data, webp[12:]...)
		meta := testTIFF(byte(n))
		if n%2 == 0 {
			meta = append([]byte("Exif\x00\x00"), meta...)
		}
		data = binary.LittleEndian.AppendUint32(append(data, "EXIF"...), uint32(len(meta)))
		data = append(data, meta...)
		binary.LittleEndian.PutUint32(data[4:], uint32(len(data)-8))
		if got := photoOrientation(bytes.NewReader(data), "image/webp"); got != n {
			t.Fatalf("got %d want %d", got, n)
		}
		w, h := int32(80), int32(48)
		if n >= 5 {
			w, h = h, w
		}
		out, err := normalize(t.Context(), bytes.NewReader(data), "image/webp", data, w, h, n)
		if err != nil || bytes.Contains(out, []byte("EXIF")) {
			t.Fatalf("normalize orientation %d: %v", n, err)
		}
		img, err := png.Decode(bytes.NewReader(pipe(out, "webp:-", "png:-")))
		if err != nil {
			t.Fatal(err)
		}
		checkCorners(t, img, 80, 48, n)
	}
}
