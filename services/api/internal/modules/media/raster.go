package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
)

const codecAddressSpace = 176 << 20

func animatedWebP(data []byte) bool {
	return len(data) >= 30 && string(data[12:16]) == "VP8X" && data[20]&2 != 0
}

// Go's usual baseline JPEG decoder uses YCbCr planes (up to three samples per
// pixel). Keep large/progressive JPEGs out of the Go heap: libjpeg stores
// two-byte coefficients instead of Go's four-byte coefficients. The pixel
// cache for interlaced and deep PNGs is also file-backed.
func decodeBytes(mime string, head []byte, w, h int32) int64 {
	pixels := int64(w) * int64(h)
	switch mime {
	case "image/jpeg":
		if pixels <= 1_000_000 {
			return 16<<20 + pixels*16
		}
		return 32<<20 + 6*pixels
	case "image/png":
		if head[24] == 16 || head[28] != 0 {
			return 32<<20 + 4*pixels
		}
		return 12<<20 + 4*pixels
	default:
		return 32<<20 + 8*pixels
	}
}

type boundedImage struct {
	dst  *os.File
	size int64
}

func (b *boundedImage) Write(p []byte) (int, error) {
	if int64(len(p)) > MaxLibraryBytes-b.size {
		return 0, errInvalidFile
	}
	n, err := b.dst.Write(p)
	b.size += int64(n)
	return n, err
}

// Faster lossless compression reduces queue time for large PNGs. If it
// costs too many bytes, try the original compression before rejecting.
func encodePNG(dst *boundedImage, img image.Image) error {
	bounds := img.Bounds()
	if bounds.Dx()*bounds.Dy() > 1_000_000 {
		encoder := png.Encoder{CompressionLevel: png.BestSpeed}
		if err := encoder.Encode(dst, img); !errors.Is(err, errInvalidFile) {
			return err
		}
		if err := dst.dst.Truncate(0); err != nil {
			return err
		}
		if _, err := dst.dst.Seek(0, io.SeekStart); err != nil {
			return err
		}
		dst.size = 0
	}
	return png.Encode(dst, img)
}

func normalize(ctx context.Context, src io.ReadSeeker, mime string, head []byte, w, h int32, orientation int) ([]byte, error) {
	dir, err := os.MkdirTemp("", "merqa-raster-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	f, err := os.CreateTemp(dir, "image-*")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	dst := &boundedImage{dst: f}
	switch {
	case mime == "image/jpeg" && int64(w)*int64(h) <= 1_000_000:
		img, err := jpeg.Decode(src)
		if err != nil || jpeg.Encode(dst, upright(img, orientation), &jpeg.Options{Quality: 92}) != nil {
			return nil, errInvalidFile
		}
	case mime == "image/png" && head[24] != 16 && head[28] == 0:
		img, err := png.Decode(src)
		if err != nil || encodePNG(dst, upright(img, orientation)) != nil {
			return nil, errInvalidFile
		}
	default:
		if err := transcode(ctx, src, dst, mime, dir, orientation); err != nil {
			return nil, err
		}
	}
	data := make([]byte, dst.size)
	if _, err := f.ReadAt(data, 0); err != nil {
		return nil, err
	}
	if mime == "image/webp" {
		// ImageMagick 6 may append a second RIFF after the animation.
		if len(data) < 30 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
			return nil, errInvalidFile
		}
		end := int64(binary.LittleEndian.Uint32(data[4:])) + 8
		if end > int64(len(data)) || end < 30 {
			return nil, errInvalidFile
		}
		data = data[:end]
		if width, height := encodedWebPSize(data); width != w || height != h {
			return nil, errInvalidFile
		}
		if animatedWebP(head) && !animatedWebP(data) {
			return nil, errInvalidFile
		}
	} else {
		cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || cfg.Width != int(w) || cfg.Height != int(h) {
			return nil, errInvalidFile
		}
	}
	return data, nil
}

func transcode(ctx context.Context, src io.ReadSeeker, dst *boundedImage, mime, dir string, orientation int) error {
	limited, cancel := context.WithTimeout(ctx, codecTimeout)
	defer cancel()
	if mime == "image/jpeg" {
		return transformJPEG(limited, src, dst, dir, orientation)
	}
	return convertRaster(limited, src, dst, mime, dir, orientation)
}

var pixelTransforms = [9][]string{
	2: {"-flop"}, 3: {"-rotate", "180"}, 4: {"-flip"}, 5: {"-transpose"}, 6: {"-rotate", "90"}, 7: {"-transverse"}, 8: {"-rotate", "270"},
}

func convertRaster(limited context.Context, src io.Reader, dst io.Writer, mime, dir string, orientation int) error {
	var cmd *exec.Cmd
	// Force the validated raster coder. No supplied file names, URLs,
	// profiles, credentials or application environment reach the decoder.
	coder := map[string]string{"image/jpeg": "jpeg:-", "image/png": "png:-", "image/webp": "webp:-", "image/gif": "gif:-"}[mime]
	args := []string{"-regard-warnings", "-limit", "thread", "1", "-limit", "memory", "8MiB", "-limit", "map", "0", "-limit", "disk", "1GiB", coder, "-strip"}
	args = append(args, pixelTransforms[orientation]...)
	if mime == "image/jpeg" {
		args = append(args, "-quality", "92")
	}
	args = append(args, coder)
	if runtime.GOOS == "linux" {
		// Codec libraries also allocate outside the pixel cache. Bound the
		// full address space (including mmap) before parsing untrusted input.
		args = append([]string{"--as=" + strconv.Itoa(codecAddressSpace), "--", "convert"}, args...)
		cmd = exec.CommandContext(limited, "prlimit", args...)
	} else {
		cmd = exec.CommandContext(limited, "convert", args...)
	}
	cmd.Env = []string{"TMPDIR=" + dir, "MAGICK_TMPDIR=" + dir, "MAGICK_THREAD_LIMIT=1"}
	cmd.Stdin, cmd.Stdout = src, dst
	if err := cmd.Run(); err != nil {
		return errInvalidFile
	}
	return nil
}
