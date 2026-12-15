package mediapublish

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"tabcommerce.io/domain/merchantmedia"
	"tabcommerce.io/platform/assetstore"
)

var errInvalidMedia = errors.New("invalid staged media")

// toolProbeTimeout bounds the startup checks of the external tools. They run
// once when Jobs starts, so a generous bound costs nothing, while a tight one
// failed startup (and the test that covers it) on a loaded host.
const toolProbeTimeout = 30 * time.Second

func ValidatePDFTool(path string) error {
	ctx, cancel := context.WithTimeout(context.Background(), toolProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--version")
	cmd.Env = []string{"LC_ALL=C"}
	output, err := cmd.Output()
	if err != nil || !supportedQPDFVersion(string(output)) {
		return errors.New("media publication requires qpdf 12+ with bounded parsing options")
	}
	help := exec.CommandContext(ctx, path, "--help=all") // qpdf 12 lists the parser limits under the "global" topic
	help.Env = []string{"LC_ALL=C"}
	flags, err := help.Output()
	if err != nil || !bytes.Contains(flags, []byte("--parser-max-nesting")) || !bytes.Contains(flags, []byte("--max-stream-filters")) {
		return errors.New("qpdf does not support required bounded parsing options")
	}
	return nil
}

func supportedQPDFVersion(output string) bool {
	firstLine, _, _ := strings.Cut(output, "\n")
	rest, ok := strings.CutPrefix(strings.TrimSpace(firstLine), "qpdf version ")
	if !ok {
		return false
	}
	ver, _, _ := strings.Cut(rest, " ")
	parts := strings.Split(ver, ".")
	if len(parts) < 1 {
		return false
	}
	major, err := strconv.Atoi(parts[0])
	return err == nil && major >= 12
}

// publication holds validated bytes in memory (raster, PDF) or, for video, in
// a private temporary file. put writes exactly those bytes; close releases them.
type publication struct {
	key                string
	body               []byte
	file               *os.File
	size               int64
	digest             [sha256.Size]byte
	contentType        string
	contentDisposition string
}

func (p publication) bytes() int64 {
	if p.file != nil {
		return p.size
	}
	return int64(len(p.body))
}

func (p publication) put(ctx context.Context, public assetstore.R2) error {
	if p.file == nil {
		return public.PutImmutable(ctx, p.key, p.body, p.contentType, p.contentDisposition)
	}
	if _, err := p.file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	return public.PutImmutableFile(ctx, p.key, p.file, p.size, p.digest, p.contentType, p.contentDisposition)
}

func (p publication) close() {
	if p.file != nil {
		p.file.Close()
		os.Remove(p.file.Name())
	}
}

// preparePDF returns the actual bytes that were checked, even when the staged object is overwritten later.
func preparePDF(ctx context.Context, qpdf string, staged io.Reader, size int64, digest [sha256.Size]byte) (publication, error) {
	body, err := readStaged(staged, size, digest)
	if err != nil {
		return publication{}, err
	}
	if !bytes.HasPrefix(body, []byte("%PDF-")) ||
		!bytes.HasSuffix(bytes.TrimRight(body, "\x00\x09\x0a\x0c\x0d "), []byte("%%EOF")) {
		return publication{}, errInvalidMedia
	}
	if err := validatePDF(ctx, qpdf, body); err != nil {
		return publication{}, err
	}
	return publication{body: body, contentType: "application/pdf", contentDisposition: "attachment"}, nil
}

func readStaged(staged io.Reader, size int64, digest [sha256.Size]byte) ([]byte, error) {
	if size < 1 || size > merchantmedia.MaxUploadBytes {
		return nil, errInvalidMedia
	}
	body, err := io.ReadAll(io.LimitReader(staged, size+1))
	if err != nil {
		return nil, fmt.Errorf("read staged media: %w", err)
	}
	if int64(len(body)) != size || sha256.Sum256(body) != digest {
		return nil, errInvalidMedia
	}
	return body, nil
}

func validatePDF(parent context.Context, qpdf string, body []byte) error {
	if err := parent.Err(); err != nil {
		return err
	}
	runCtx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()

	dir, err := os.MkdirTemp("", "merqa-staged-pdf-")
	if err != nil {
		return fmt.Errorf("create PDF validation directory: %w", err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "upload.pdf")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		return fmt.Errorf("create PDF validation snapshot: %w", err)
	}
	cmd := exec.CommandContext(runCtx, qpdf, "--global", "--parser-max-nesting=100",
		"--parser-max-container-size=200000", "--max-stream-filters=8", "--", "--suppress-recovery", "--check", path)
	cmd.Dir = dir
	cmd.Env = []string{"LC_ALL=C"}
	err = cmd.Run()
	if parent.Err() != nil {
		return parent.Err()
	}
	if runCtx.Err() != nil {
		return errInvalidMedia
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && (exit.ExitCode() == 2 || exit.ExitCode() == 3 || exit.ExitCode() < 0) {
		return errInvalidMedia
	}
	if err != nil {
		return fmt.Errorf("run PDF validator: %w", err)
	}
	return nil
}
