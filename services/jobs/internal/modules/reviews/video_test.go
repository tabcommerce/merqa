package reviews

import (
	"bytes"
	"context"
	"os"
	"testing"

	model "tabcommerce.io/domain/reviews"
)

func TestReviewVideoRejectsMalformedStreams(t *testing.T) {
	for _, tc := range []struct {
		file, marker string
		offset       int
		replacement  string
	}{
		{"H264.mp4", "elst", 12, "\x7f"},
		{"H264.mp4", "elst", 20, "\x00\x00"},
		{"avc-audio.mp4", "esds", 21, "\x21"},
		{"H264.mp4", "avcC", 4, "\x00"},
		{"H264.mp4", "avc1\x00", 28, "\xff\xff"},
		{"H264.mp4", "stsz", 12, "\xff\xff\xff\xff"},
		{"H264.mp4", "stts", 16, "\x7f"},
		{"H264.mp4", "stco", 12, "\x00\x00\x00\x01"},
		{"H264.mp4", "mdat", 4, "\xff"},
		{"avc-audio.mp4", "soun", 0, "vide"},
		{"avc-audio.mp4", "mp4a", 0, "junk"},
		{"VP8.webm", "\x9d\x01\x2a", 3, "\xff\x3f"},
		{"VP9.webm", "V_VP9", 4, "8"},
		{"VP9.webm", "\x44\x89\x88", 3, "\x7f\xf8"},
		{"VP9.webm", "\x81\x00\x00\x80\x82", 3, "\x82"},
		{"VP9.webm", "\xe7\x81\x00\xa3", 2, "\x7f"},
		{"vp9-audio.webm", "A_OPUS", 0, "S_TEXT"},
	} {
		t.Run(tc.file+"/"+tc.marker, func(t *testing.T) {
			b, err := os.ReadFile("testdata/" + tc.file)
			if err != nil {
				t.Fatal(err)
			}
			i := bytes.Index(b, []byte(tc.marker))
			if i < 0 {
				t.Fatal("missing fixture marker")
			}
			copy(b[i+tc.offset:], tc.replacement)
			if _, err := prepareReviewMedia(t.Context(), b, videoMIME(b)); err != model.ErrInvalidMedia {
				t.Fatalf("expected invalid media, got %v", err)
			}
		})
	}
}

func videoMIME(b []byte) string {
	if len(b) > 0 && b[0] == 0x1a {
		return "video/webm"
	}
	return "video/mp4"
}

func FuzzReviewVideo(f *testing.F) {
	for _, name := range []string{"H264.mp4", "VP8.webm", "VP9.webm", "avc-audio.mp4", "vp9-audio.webm"} {
		b, err := os.ReadFile("testdata/" + name)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		err := checkVideo(t.Context(), b, videoMIME(b))
		if err != nil && err != model.ErrInvalidMedia {
			t.Fatal(err)
		}
	})
}

func TestReviewVideoCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	b, err := os.ReadFile("testdata/H264.mp4")
	if err != nil {
		t.Fatal(err)
	}
	if err := checkVideo(ctx, b, "video/mp4"); err != context.Canceled {
		t.Fatal(err)
	}
}

func TestReviewVideoRejectsTruncationAndOversize(t *testing.T) {
	for _, name := range []string{"H264.mp4", "avc-audio.mp4", "VP8.webm", "VP9.webm", "vp9-audio.webm"} {
		b, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		mime := videoMIME(b)
		for i := range b {
			if err := checkVideo(t.Context(), b[:i], mime); err != model.ErrInvalidMedia {
				t.Fatalf("%s prefix %d: %v", name, i, err)
			}
		}
	}
	b, err := os.ReadFile("testdata/H264.mp4")
	if err != nil {
		t.Fatal(err)
	}
	large := make([]byte, model.MaxVideoBytes+1)
	copy(large, b)
	copy(large[len(b)+4:], "free")
	if err := checkVideo(t.Context(), large, "video/mp4"); err != model.ErrInvalidMedia {
		t.Fatalf("oversized movie: %v", err)
	}
}
