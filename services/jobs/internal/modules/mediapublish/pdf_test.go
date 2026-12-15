package mediapublish

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"tabcommerce.io/domain/merchantmedia"
)

func TestPDFPublication(t *testing.T) {
	qpdf, err := exec.LookPath("qpdf")
	if err != nil {
		t.Skip("install qpdf to run the PDF parser acceptance")
	}
	document := validPDF()
	body := append([]byte(nil), document...)
	sum := sha256.Sum256(body)
	file, err := preparePDF(t.Context(), qpdf, bytes.NewReader(body), int64(len(body)), sum)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(file.body, document) || file.contentType != "application/pdf" || file.contentDisposition != "attachment" {
		t.Fatal("PDF publication did not preserve the validated document and download metadata")
	}

	for name, input := range map[string][]byte{
		"spoofed MIME":    []byte("<html>pretending to be a PDF</html>"),
		"spoofed framing": []byte("%PDF-1.7\n<html>pretending to be a PDF</html>\n%%EOF"),
		"extra bytes":     append(append([]byte(nil), document...), []byte("<html></html>")...),
		"broken xref":     bytes.Replace(document, []byte("startxref"), []byte("bad-xref!"), 1),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := preparePDF(t.Context(), qpdf, bytes.NewReader(input), int64(len(input)), sha256.Sum256(input))
			if !errors.Is(err, errInvalidMedia) {
				t.Fatalf("malformed file accepted or wrong error: %v", err)
			}
		})
	}
}

func TestPDFStagingSnapshot(t *testing.T) {
	document := validPDF()
	sum := sha256.Sum256(document)
	for _, test := range []struct {
		name string
		size int64
		body []byte
	}{
		{"truncated body", int64(len(document)), document[:len(document)-1]},
		{"appended body", int64(len(document)), append(append([]byte(nil), document...), ' ')},
		{"over reserved limit", merchantmedia.MaxUploadBytes + 1, document},
		{"replacement body", int64(len(document)), bytes.Replace(document, []byte("200 200"), []byte("201 201"), 1)},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := preparePDF(t.Context(), "missing-qpdf", bytes.NewReader(test.body), test.size, sum)
			if !errors.Is(err, errInvalidMedia) {
				t.Fatalf("wrong error for mismatched snapshot: %v", err)
			}
		})
	}

	_, err := preparePDF(t.Context(), "missing-qpdf", bytes.NewReader(document), int64(len(document)), sum)
	if err == nil || errors.Is(err, errInvalidMedia) {
		t.Fatalf("missing parser must fail for retry: %v", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = preparePDF(ctx, "missing-qpdf", bytes.NewReader(document), int64(len(document)), sum)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled validation: %v", err)
	}
}

func TestPDFKilledBySignalIsRejectedImmediately(t *testing.T) {
	document := validPDF()
	sum := sha256.Sum256(document)
	script := filepath.Join(t.TempDir(), "killed-qpdf")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nkill -9 $$\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := preparePDF(t.Context(), script, bytes.NewReader(document), int64(len(document)), sum)
	if !errors.Is(err, errInvalidMedia) {
		t.Fatalf("signal-killed validator must reject media permanently, got: %v", err)
	}
}

func TestToolVersionCompatibility(t *testing.T) {
	for _, ok := range []string{"Version: ImageMagick 7.1.2-12 Q16-HDRI", "Version: ImageMagick 7.1.2-37 Q16", "Version: ImageMagick 7.2.0-0 Q16", "Version: ImageMagick 8.0.0"} {
		if !supportedImageMagickVersion(ok) {
			t.Fatalf("expected ImageMagick version to be accepted: %q", ok)
		}
	}
	for _, bad := range []string{"Version: ImageMagick 6.9.11-60", "Version: ImageMagick 7.0.11-14", "invalid"} {
		if supportedImageMagickVersion(bad) {
			t.Fatalf("expected ImageMagick version to be rejected: %q", bad)
		}
	}
	for _, ok := range []string{"qpdf version 12.0.0", "qpdf version 12.4.2", "qpdf version 12.5.1\n", "qpdf version 13.0.0"} {
		if !supportedQPDFVersion(ok) {
			t.Fatalf("expected qpdf version to be accepted: %q", ok)
		}
	}
	for _, bad := range []string{"qpdf version 11.9.1", "qpdf version 10.6.3", "invalid"} {
		if supportedQPDFVersion(bad) {
			t.Fatalf("expected qpdf version to be rejected: %q", bad)
		}
	}
}

// The startup check must accept the real qpdf 12 binary: its parser limits are listed under
// the "global" help topic, and an unknown topic such as "advanced" exits 2 with no output.
func TestValidatePDFToolAcceptsInstalledQPDF(t *testing.T) {
	qpdf, err := exec.LookPath("qpdf")
	if err != nil {
		t.Skip("install qpdf to run the PDF tool startup check")
	}
	if err := ValidatePDFTool(qpdf); err != nil {
		t.Fatalf("installed qpdf rejected: %v", err)
	}
}

func validPDF() []byte {
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Resources << >> >>",
	}
	offsets := make([]int, 0, len(objects))
	for i, object := range objects {
		offsets = append(offsets, buf.Len())
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", i+1, object)
	}
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	return buf.Bytes()
}
