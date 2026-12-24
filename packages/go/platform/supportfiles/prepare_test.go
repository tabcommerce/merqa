package supportfiles

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"testing"
)

func TestPrepare(t *testing.T) {
	var jpg, pngData, wide bytes.Buffer
	if err := jpeg.Encode(&jpg, image.NewRGBA(image.Rect(0, 0, 2, 2)), nil); err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(&wide, image.NewRGBA(image.Rect(0, 0, 9000, 1))); err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string][]byte{"receipt.JPG": jpg.Bytes(), "photo.png": pngData.Bytes()} {
		clean, mime, err := Prepare(name, append(raw, []byte("trailer")...))
		if err != nil || bytes.Contains(clean, []byte("trailer")) {
			t.Errorf("sanitize %s: %v", name, err)
		}
		if _, format, err := image.Decode(bytes.NewReader(clean)); err != nil || mime != "image/"+format {
			t.Errorf("decode %s: %s %v", name, mime, err)
		}
	}
	var document bytes.Buffer
	document.WriteString("%PDF-1.4\n")
	first := document.Len()
	document.WriteString("1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n")
	second := document.Len()
	document.WriteString("2 0 obj\n<< /Type /Pages /Count 1 /Kids [3 0 R] >>\nendobj\n")
	third := document.Len()
	document.WriteString("3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Resources << >> >>\nendobj\n")
	fmt.Fprintf(&document, "xref\n0 4\n0000000000 65535 f \n%010d 00000 n \n%010d 00000 n \n%010d 00000 n \ntrailer\n<< /Size 4 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", first, second, third, document.Len())
	pdf := document.Bytes()
	if got, mime, err := Prepare("label.pdf", pdf); err != nil || mime != "application/pdf" || !bytes.Equal(got, pdf) {
		t.Errorf("PDF %s %v", mime, err)
	}
	for name, body := range map[string][]byte{
		"../photo.jpg": jpg.Bytes(),
		"x\r.png":      pngData.Bytes(),
		"bad.png":      jpg.Bytes(),
		"big.png":      wide.Bytes(),
		"broken.png":   pngData.Bytes()[:32],
		"polyglot.pdf": append(pdf, 'x'),
		"x.html":       []byte("<script>"),
		"bad.pdf":      []byte("%PDF-1.7\n%%EOF"),
		"forged.pdf":   []byte("%PDF-1.7\n<html>/Catalog</html>\nstartxref\n44\n%%EOF\n"),
		"action.pdf":   bytes.Replace(pdf, []byte("/Catalog"), []byte("/Catalog /OpenAction"), 1),
		"bad.jpg":      make([]byte, MaxBytes+1),
	} {
		if _, _, err := Prepare(name, body); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}
