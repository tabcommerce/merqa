package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	_ "image/gif"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/platform/membudget"
	"tabcommerce.io/platform/publichttp"
)

var ErrPDFValidatorUnavailable = errors.New("PDF validation is unavailable")

var ErrImportSource = errors.New("source file could not be retrieved")

const maxRasterPixels = 24_000_000
const codecTimeout = 20 * time.Second

var errImageMemoryLimit = &adminerr.Error{Status: 422, Code: "image_memory_limit", Message: "Image exceeds this store’s memory limit."}
var errInvalidFile = &adminerr.Error{Status: 422, Message: "Choose a valid supported file within the size limit."}

func (l *Library) Upload(ctx context.Context, store uuid.UUID, name, mime, key string, body []byte) (int64, error) {
	return l.UploadReader(ctx, store, name, mime, key, bytes.NewReader(body), int64(len(body)))
}

// net/http expects the next marker immediately after SOI. Match Go's
// JPEG signature instead so padding reaches DecodeConfig and the full
// decoder. No JPEG is stored without successful transcoding.
func uploadContentType(head []byte) string {
	if bytes.HasPrefix(head, []byte{0xff, 0xd8}) {
		return "image/jpeg"
	}
	return http.DetectContentType(head)
}

// UploadReader keeps the multipart spool on disk until admission. The same
// immutable handle is used for sniffing, validation and decoding.
func (l *Library) UploadReader(ctx context.Context, store uuid.UUID, name, mime, key string, src io.ReadSeeker, size int64) (int64, error) {
	if size <= 0 || size > MaxLibraryBytes {
		return 0, errInvalidFile
	}
	head := make([]byte, min(512, size))
	if _, err := io.ReadFull(src, head); err != nil || uploadContentType(head) != mime {
		return 0, errInvalidFile
	}
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	var blob FileBlob
	switch mime {
	case "application/pdf", "video/mp4", "video/webm":
	case "image/webp":
		blob.Width, blob.Height = encodedWebPSize(head)
	case "image/jpeg", "image/png", "image/gif":
		cfg, _, err := image.DecodeConfig(src)
		if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxRasterPixels/cfg.Height {
			return 0, errInvalidFile
		}
		blob.Width, blob.Height = int32(cfg.Width), int32(cfg.Height)
		if _, err := src.Seek(0, io.SeekStart); err != nil {
			return 0, err
		}
	default:
		return 0, errInvalidFile
	}
	raster := strings.HasPrefix(mime, "image/")
	orientation := 1
	cost := size + 16<<20
	if raster {
		if blob.Width <= 0 || blob.Height <= 0 || int64(blob.Width)*int64(blob.Height) > maxRasterPixels {
			return 0, errInvalidFile
		}
		orientation = photoOrientation(src, mime)
		if _, err := src.Seek(0, io.SeekStart); err != nil {
			return 0, err
		}
		cost = decodeBytes(mime, head, blob.Width, blob.Height)
		if orientation != 1 && mime == "image/jpeg" && int64(blob.Width)*int64(blob.Height) > 1_000_000 {
			// jpegtran may need a second array of DCT coefficients.
			cost += 6 * int64(blob.Width) * int64(blob.Height)
		}
		if orientation >= 5 {
			blob.Width, blob.Height = blob.Height, blob.Width
		}
		// The animated WebP encoder needs both a composited RGBA canvas
		// and a second canvas for frame comparison outside the pixel cache.
		if mime == "image/webp" && animatedWebP(head) && cost > codecAddressSpace {
			return 0, errImageMemoryLimit
		}
	}
	budget := membudget.Store()
	// One queued upload must be able to wait for a complete codec run.
	// The request deadline and explicit cancellation can still end it earlier.
	release, err := budget.Acquire(ctx, budget.RasterCost(cost), membudget.Background, codecTimeout)
	if errors.Is(err, membudget.ErrSize) {
		return 0, errImageMemoryLimit
	}
	if err != nil {
		return 0, &adminerr.Error{Status: 429, Code: "image_busy", Message: "Image processing is busy. Retry shortly.", Data: map[string]any{"retry_after": float64(1)}}
	}
	defer release()
	if budget != nil && raster && int64(blob.Width)*int64(blob.Height) >= 4_000_000 {
		if budget.DropIdle != nil {
			budget.DropIdle()
		}
		if cost > 112<<20 {
			debug.FreeOSMemory()
		}
		defer debug.FreeOSMemory()
	}
	if raster {
		blob.Body, err = normalize(ctx, src, mime, head, blob.Width, blob.Height, orientation)
		if err != nil {
			return 0, err
		}
	} else {
		blob.Body = make([]byte, size)
		if _, err = io.ReadFull(src, blob.Body); err != nil {
			return 0, err
		}
		if mime == "application/pdf" {
			err = validatePDF(ctx, blob.Body)
		} else {
			err = validateVideo(bytes.NewReader(blob.Body), size, mime)
		}
		if err != nil {
			return 0, err
		}
	}
	return l.storeBlob(ctx, store, name, mime, key, blob)
}

func (l *Library) Import(ctx context.Context, store uuid.UUID, raw, key string) (int64, error) {
	if err := publichttp.ValidateURL(raw); err != nil {
		return 0, errInvalidFile
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return 0, errInvalidFile
	}
	resp, err := publichttp.New(true).Do(req)
	if err != nil {
		if errors.Is(err, publichttp.ErrUnsafe) {
			return 0, errInvalidFile
		}
		return 0, errors.Join(ErrImportSource, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, ErrImportSource
	}
	if resp.ContentLength > MaxLibraryBytes {
		return 0, errInvalidFile
	}
	file, err := os.CreateTemp("", "merqa-import-*")
	if err != nil {
		return 0, err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	size, err := io.Copy(file, io.LimitReader(resp.Body, MaxLibraryBytes+1))
	if err != nil {
		return 0, errors.Join(ErrImportSource, err)
	}
	name := path.Base(resp.Request.URL.Path)
	if strings.TrimSpace(name) == "" || name == "/" {
		return 0, errInvalidFile
	}
	head := make([]byte, min(512, size))
	if _, err := file.ReadAt(head, 0); err != nil {
		return 0, err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	return l.UploadReader(ctx, store, name, uploadContentType(head), key, file, size)
}

// encodedWebPSize reads the canvas of the normalized encoder output.
func encodedWebPSize(b []byte) (int32, int32) {
	if len(b) < 30 {
		return 0, 0
	}
	switch string(b[12:16]) {
	case "VP8X":
		return 1 + int32(b[24]) + int32(b[25])<<8 + int32(b[26])<<16, 1 + int32(b[27]) + int32(b[28])<<8 + int32(b[29])<<16
	case "VP8 ":
		return int32(binary.LittleEndian.Uint16(b[26:28]) & 0x3fff), int32(binary.LittleEndian.Uint16(b[28:30]) & 0x3fff)
	case "VP8L":
		bits := binary.LittleEndian.Uint32(b[21:25])
		return 1 + int32(bits&0x3fff), 1 + int32(bits>>14&0x3fff)
	}
	return 0, 0
}

// Validate the exact immutable bytes before the local write or the public PUT.
func validatePDF(ctx context.Context, body []byte) error {
	if !bytes.HasSuffix(bytes.TrimRight(body, " \t\n\r"), []byte("%%EOF")) {
		return errInvalidFile
	}
	tool, err := exec.LookPath("qpdf")
	if err != nil {
		return ErrPDFValidatorUnavailable
	}
	f, err := os.CreateTemp("", "merqa-file-*.pdf")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(body)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	limited, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	args := []string{"--suppress-recovery", "--check", f.Name()}
	// qpdf 12.3 added configurable parser limits. Earlier releases refuse
	// the options and have a fixed nesting limit of 500.
	probe := exec.CommandContext(limited, tool, "--help=--max-stream-filters")
	probe.Env = []string{"LC_ALL=C"}
	configurable := probe.Run() == nil
	if configurable {
		args = append([]string{"--global", "--parser-max-nesting=100", "--parser-max-container-size=200000", "--max-stream-filters=8", "--"}, args...)
	}
	if runtime.GOOS == "linux" {
		// No qpdf option bounds the memory of decompressed streams.
		args = append([]string{"--as=" + strconv.Itoa(codecAddressSpace), "--", tool}, args...)
		if tool, err = exec.LookPath("prlimit"); err != nil {
			return ErrPDFValidatorUnavailable
		}
	} else if !configurable {
		return ErrPDFValidatorUnavailable
	}
	cmd := exec.CommandContext(limited, tool, args...)
	cmd.Env = []string{"LC_ALL=C"}
	if err = cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errInvalidFile
	}
	return nil
}
