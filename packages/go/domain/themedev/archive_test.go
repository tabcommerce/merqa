package themedev

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"runtime"
	"strings"
	"testing"
)

// centralDirectory is n minimal central directory headers (46 bytes, no
// name): the smallest records zip.NewReader turns into one *zip.File each.
func centralDirectory(n int) []byte {
	header := make([]byte, 46)
	binary.LittleEndian.PutUint32(header, 0x02014b50)
	binary.LittleEndian.PutUint16(header[4:], 20)
	binary.LittleEndian.PutUint16(header[6:], 20)
	return bytes.Repeat(header, n)
}

// endRecord is an end of central directory record.
func endRecord(records uint16, size, offset uint32) []byte {
	b := make([]byte, 22)
	binary.LittleEndian.PutUint32(b, 0x06054b50)
	binary.LittleEndian.PutUint16(b[8:], records)
	binary.LittleEndian.PutUint16(b[10:], records)
	binary.LittleEndian.PutUint32(b[12:], size)
	binary.LittleEndian.PutUint32(b[16:], offset)
	return b
}

// zip64End is a zip64 end record at offset at, its locator, and an end
// record that defers to them.
func zip64End(at int, records, size, offset uint64) []byte {
	rec := make([]byte, 56)
	binary.LittleEndian.PutUint32(rec, 0x06064b50)
	binary.LittleEndian.PutUint64(rec[4:], 44)
	binary.LittleEndian.PutUint64(rec[24:], records)
	binary.LittleEndian.PutUint64(rec[32:], records)
	binary.LittleEndian.PutUint64(rec[40:], size)
	binary.LittleEndian.PutUint64(rec[48:], offset)
	loc := make([]byte, 20)
	binary.LittleEndian.PutUint32(loc, 0x07064b50)
	binary.LittleEndian.PutUint64(loc[8:], uint64(at))
	binary.LittleEndian.PutUint32(loc[16:], 1)
	return append(append(rec, loc...), endRecord(0xffff, 0xffffffff, 0xffffffff)...)
}

// allocated is how many bytes f allocates.
func allocated(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// A 64 MiB archive whose central directory holds ~1.4M minimal records
// would make zip.NewReader allocate hundreds of MB before the entry count
// is checked. ReadZIP walks the end records and the directory itself first
// and refuses it within a small, fixed allocation, whatever the end record
// declares (zip.NewReader compares only the low 16 bits of the count and
// reads records past the declared size).
func TestReadZIPRefusesHugeCentralDirectoryBeforeParsing(t *testing.T) {
	const records = 1_400_000
	dir := centralDirectory(records)
	for name, data := range map[string][]byte{
		// zip64: the declared count and size are the real ones.
		"zip64 declares 1.4M entries": append(dir[:len(dir):len(dir)], zip64End(len(dir), records, uint64(len(dir)), 0)...),
		// The 16-bit count matches the real one modulo 65536 and the size
		// claims one record: zip.NewReader still reads all of them.
		"count modulo 65536": append(dir[:len(dir):len(dir)], endRecord(uint16(records%65536), 46, 0)...),
	} {
		t.Run(name, func(t *testing.T) {
			if len(data) > MaxZIPBytes {
				t.Fatalf("fixture is %d bytes", len(data))
			}
			var err error
			n := allocated(func() { _, err = ReadZIP(context.Background(), data) })
			if err == nil || !strings.Contains(err.Error(), "too many entries") {
				t.Fatalf("err = %v", err)
			}
			if n > 1<<20 {
				t.Fatalf("ReadZIP allocated %d bytes before refusing", n)
			}
		})
	}

	// A declared directory far larger than the entry limit allows is refused
	// without reading it.
	small := centralDirectory(1)
	huge := append(small[:46:46], zip64End(46, 1, 1<<40, 0)...)
	if _, err := ReadZIP(context.Background(), huge); err == nil || !strings.Contains(err.Error(), "too many entries") {
		t.Fatalf("huge declared directory: %v", err)
	}

	// An ordinary theme archive, with an archive comment, still reads.
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, body := range map[string]string{"layout/theme.liquid": "{{ content_for_layout }}", "assets/base.css": "body{}"} {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write([]byte(body))
	}
	_ = w.SetComment("theme")
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	files, err := ReadZIP(context.Background(), buf.Bytes())
	if err != nil || string(files["assets/base.css"]) != "body{}" || len(files) != 2 {
		t.Fatalf("ordinary ZIP: %v, %v", files, err)
	}
}

// themeZIP builds an archive of name → body entries in order.
func themeZIP(t *testing.T, entries ...[2]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, e := range entries {
		f, err := w.Create(e[0])
		if err != nil {
			t.Fatal(err)
		}
		f.Write([]byte(e[1]))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

var minimalTheme = [][2]string{{"layout/theme.liquid", "{{ content_for_layout }}"}, {"templates/index.json", `{"sections":{},"order":[]}`}}

func TestReadCatalogZIPSeparatesTheListingCover(t *testing.T) {
	png := "\x89PNG\r\n\x1a\nfake"
	files, cover, err := ReadCatalogZIP(context.Background(), themeZIP(t, append(minimalTheme, [2]string{"listing/cover.png", png})...))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := files["listing/cover.png"]; ok || len(files) != len(minimalTheme) {
		t.Fatalf("the cover must not be a theme file: %v", files)
	}
	if cover == nil || string(cover.Body) != png || cover.Path != "listing/cover.png" {
		t.Fatalf("cover not returned: %+v", cover)
	}
	files, cover, err = ReadCatalogZIP(context.Background(), themeZIP(t, minimalTheme...))
	if err != nil || cover != nil || len(files) != len(minimalTheme) {
		t.Fatalf("a package without a cover reads as before: %v %+v %v", files, cover, err)
	}
}

func TestReadCatalogZIPRefusesOtherListingEntries(t *testing.T) {
	big := strings.Repeat("x", MaxListingCoverBytes+1)
	for name, extra := range map[string][][2]string{
		"other listing file": {{"listing/notes.txt", "hi"}},
		"nested listing":     {{"listing/desktop/cover.png", "x"}},
		"two covers":         {{"listing/cover.png", "a"}, {"listing/cover.jpg", "b"}},
		"oversized cover":    {{"listing/cover.png", big}},
		"other image type":   {{"listing/cover.gif", "GIF89a"}},
	} {
		if _, _, err := ReadCatalogZIP(context.Background(), themeZIP(t, append(append([][2]string{}, minimalTheme...), extra...)...)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, _, err := ReadCatalogZIP(context.Background(), themeZIP(t, [2]string{"listing/cover.png", "x"})); err == nil {
		t.Error("a cover without a theme accepted")
	}
}

func TestReadZIPRefusesListingEntries(t *testing.T) {
	if _, err := ReadZIP(context.Background(), themeZIP(t, append(minimalTheme, [2]string{"listing/cover.png", "x"})...)); err == nil {
		t.Fatal("merchant import and development upload must refuse listing/")
	}
}

func TestCatalogLargeAssetAllocation(t *testing.T) {
	const size = 8 << 20
	raw := themeZIP(t, append(minimalTheme, [2]string{"assets/app.js", strings.Repeat("x", size)})...)
	var err error
	n := allocated(func() { _, _, err = ReadCatalogZIP(t.Context(), raw) })
	if err != nil {
		t.Fatal(err)
	}
	if n > size+2<<20 {
		t.Fatalf("reading an %d-byte asset allocated %d bytes", size, n)
	}
}
