package supportfiles

import (
	"bytes"
	"image"
	"image/jpeg"
	"image/png"
	"path"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Prepare checks a filename against the actual content and removes image
// metadata. PDFs remain untrusted and must always be served as downloads.
func Prepare(name string, data []byte) (clean []byte, mime string, err error) {
	if len(data) == 0 || len(data) > MaxBytes || len(name) > 255 || !utf8.ValidString(name) || strings.ContainsAny(name, "/\\") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return nil, "", errInvalid
	}
	ext := strings.ToLower(path.Ext(name))
	if len(ext) == len(name) {
		return nil, "", errInvalid
	}
	if ext == ".pdf" {
		if !pdfHeader.Match(data) || !pdfTrailer.Match(data) || !bytes.Contains(data, []byte("/Catalog")) || activePDF.Match(data) || !validPDF(data) {
			return nil, "", errInvalid
		}
		return data, "application/pdf", nil
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 8192 || cfg.Height > 8192 || cfg.Width*cfg.Height > 12<<20 ||
		!(format == "png" && ext == ".png" || format == "jpeg" && (ext == ".jpg" || ext == ".jpeg")) {
		return nil, "", errInvalid
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", errInvalid
	}
	var out imageBuffer
	if format == "png" {
		err = png.Encode(&out, img)
	} else {
		err = jpeg.Encode(&out, img, &jpeg.Options{Quality: 85})
	}
	if err != nil {
		return nil, "", errInvalid
	}
	return out.Bytes(), "image/" + format, nil
}

type imageBuffer struct{ bytes.Buffer }

func (b *imageBuffer) Write(p []byte) (int, error) {
	if len(p) > MaxBytes-b.Len() {
		return 0, errInvalid
	}
	return b.Buffer.Write(p)
}

var (
	pdfHeader  = regexp.MustCompile(`^%PDF-(1\.[0-7]|2\.0)[\r\n]`)
	pdfTrailer = regexp.MustCompile(`startxref\s+[0-9]+\s+%%EOF\s*$`)
	// Reject common actions, escaped names and containers that hide actions.
	// This is a format filter, not a malware scanner.
	activePDF = regexp.MustCompile(`/(JS|JavaScript|OpenAction|AA|Launch|EmbeddedFile|EmbeddedFiles|Filespec|RichMedia|Encrypt|ObjStm|XFA)\b|/[a-zA-Z]*#[0-9a-fA-F]{2}`)
)
