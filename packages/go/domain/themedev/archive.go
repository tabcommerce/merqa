package themedev

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"

	"tabcommerce.io/themeproto"
)

const MaxZIPBytes = 64 << 20

// maxZIPEntries bounds a theme ZIP's entries (files and directories), and
// maxCentralHeader one central directory record: 46 fixed bytes, a name of
// at most 200 and room for extra fields and a comment.
const (
	maxZIPEntries    = themeproto.MaxFiles * 2
	maxCentralHeader = 1024
)

var (
	errTooManyEntries = errors.New("theme ZIP has too many entries")
	errInvalidZIP     = errors.New("invalid ZIP archive")
)

// checkCentralDirectory refuses an archive whose central directory has more
// than limit records, before zip.NewReader allocates one *zip.File per
// record. It locates the directory as zip.NewReader does (the end record,
// or the zip64 end record it points to), refuses a declared count or size
// above the limit, and then counts the records themselves: zip.NewReader
// reads records until one does not parse, compares only the low 16 bits of
// the declared count and ignores the declared size. Only the tail and fixed-size headers are needed.
func checkCentralDirectory(src io.ReaderAt, size int64, limit int) error {
	const endLen, locLen, end64Len = 22, 20, 56
	tail := make([]byte, min(size, 65*1024+locLen))
	if _, err := src.ReadAt(tail, size-int64(len(tail))); err != nil {
		return errInvalidZIP
	}
	// The end record: the last signature in the final 65 KiB whose comment
	// fits in the file.
	end := int64(-1)
	for i := int64(len(tail)) - endLen; i >= 0 && i >= int64(len(tail))-65*1024; i-- {
		if binary.LittleEndian.Uint32(tail[i:]) == 0x06054b50 {
			if i+endLen+int64(binary.LittleEndian.Uint16(tail[i+20:])) > int64(len(tail)) {
				return errInvalidZIP
			}
			end = i
			break
		}
	}
	if end < 0 {
		return errInvalidZIP
	}
	records := uint64(binary.LittleEndian.Uint16(tail[end+10:]))
	dirSize := uint64(binary.LittleEndian.Uint32(tail[end+12:]))
	dirOffset := uint64(binary.LittleEndian.Uint32(tail[end+16:]))
	absoluteEnd := size - int64(len(tail)) + end
	if records == 0xffff || dirSize == 0xffff || dirOffset == 0xffffffff {
		// zip64: a locator just before the end record names the zip64 end
		// record, whose fields replace these.
		if loc := end - locLen; loc >= 0 && binary.LittleEndian.Uint32(tail[loc:]) == 0x07064b50 &&
			binary.LittleEndian.Uint32(tail[loc+4:]) == 0 && binary.LittleEndian.Uint32(tail[loc+16:]) == 1 {
			at := binary.LittleEndian.Uint64(tail[loc+8:])
			var header [end64Len]byte
			if size < end64Len || at > uint64(size-end64Len) {
				return errInvalidZIP
			}
			if _, err := src.ReadAt(header[:], int64(at)); err != nil || binary.LittleEndian.Uint32(header[:]) != 0x06064b50 {
				return errInvalidZIP
			}
			absoluteEnd = int64(at)
			records = binary.LittleEndian.Uint64(header[32:])
			dirSize = binary.LittleEndian.Uint64(header[40:])
			dirOffset = binary.LittleEndian.Uint64(header[48:])
		}
	}
	if records > uint64(limit) || dirSize > uint64(limit)*maxCentralHeader {
		return errTooManyEntries
	}
	if dirOffset > uint64(size) {
		return errInvalidZIP
	}
	// Where zip.NewReader starts reading records (it allows data prepended
	// to the archive, unless a record already starts at the stated offset).
	base := absoluteEnd - int64(dirSize) - int64(dirOffset)
	start := base + int64(dirOffset)
	if start < 0 || start >= size {
		return errInvalidZIP
	}
	if err := countCentralRecords(src, start, size, limit); err != nil {
		return err
	}
	// zip.NewReader may also start at the stated offset.
	if base > 0 {
		return countCentralRecords(src, int64(dirOffset), size, limit)
	}
	return nil
}

func countCentralRecords(src io.ReaderAt, offset, size int64, limit int) error {
	var header [46]byte
	for count := 0; offset <= size-int64(len(header)); count++ {
		if _, err := src.ReadAt(header[:], offset); err != nil {
			return errInvalidZIP
		}
		if binary.LittleEndian.Uint32(header[:]) != 0x02014b50 {
			break
		}
		offset += int64(len(header)) + int64(binary.LittleEndian.Uint16(header[28:])) + int64(binary.LittleEndian.Uint16(header[30:])) + int64(binary.LittleEndian.Uint16(header[32:]))
		if offset <= size && count >= limit {
			return errTooManyEntries
		}
	}
	return nil
}

// MaxListingCoverBytes bounds a catalog package's cover (theme-catalog.md).
const MaxListingCoverBytes = 4 << 20

// ListingCover is a catalog package's cover image: listing/cover.(png|jpg|jpeg).
// It is release listing metadata, never a theme file.
type ListingCover struct {
	Path string
	Body []byte
}

var listingCovers = map[string]bool{"listing/cover.png": true, "listing/cover.jpg": true, "listing/cover.jpeg": true}

// ReadZIP reads a theme rooted at the archive root. It never extracts entries
// on disk. Limits apply to both reported and actual decompressed lengths.
// Merchant imports and development uploads use it: listing/ is refused.
func ReadZIP(ctx context.Context, data []byte) (map[string][]byte, error) {
	files, _, err := readArchive(ctx, bytes.NewReader(data), int64(len(data)), false)
	return files, err
}

// ReadCatalogZIP reads a catalog release package: the theme files as ReadZIP
// does, and apart from them at most one listing/cover.(png|jpg|jpeg) within
// MaxListingCoverBytes. Any other listing/ entry refuses the package.
func ReadCatalogZIP(ctx context.Context, data []byte) (map[string][]byte, *ListingCover, error) {
	return ReadCatalogArchive(ctx, bytes.NewReader(data), int64(len(data)))
}

// ReadCatalogArchive applies the same checks to a seekable download without
// retaining a second in-memory copy of the theme in compressed form.
func ReadCatalogArchive(ctx context.Context, src io.ReaderAt, size int64) (map[string][]byte, *ListingCover, error) {
	return readArchive(ctx, src, size, true)
}

func readArchive(ctx context.Context, src io.ReaderAt, size int64, catalog bool) (files map[string][]byte, cover *ListingCover, err error) {
	if size <= 0 || size > MaxZIPBytes {
		return nil, nil, errors.New("theme ZIP exceeds size limit or is empty")
	}
	if err := checkCentralDirectory(src, size, maxZIPEntries); err != nil {
		return nil, nil, err
	}
	z, err := zip.NewReader(src, size)
	if err != nil {
		return nil, nil, errInvalidZIP
	}
	if len(z.File) > maxZIPEntries {
		return nil, nil, errTooManyEntries
	}
	files = map[string][]byte{}
	entries := map[string]string{}
	dirs := map[string]string{}
	var total int64
	for _, f := range z.File {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		if err := recordArchivePath(f, entries, dirs); err != nil {
			return nil, nil, err
		}
		if f.FileInfo().IsDir() {
			continue
		}
		if !f.Mode().IsRegular() {
			return nil, nil, errors.New("theme ZIP contains a link or special file")
		}
		if catalog && strings.HasPrefix(f.Name, "listing/") {
			if !listingCovers[f.Name] || cover != nil {
				return nil, nil, fmt.Errorf("catalog ZIP may carry one listing/cover.png, .jpg or .jpeg and nothing else under listing/ (found %q)", f.Name)
			}
			limit := min(int64(MaxListingCoverBytes), MaxBytes-total)
			if f.UncompressedSize64 > uint64(limit) {
				return nil, nil, errors.New("catalog ZIP cover exceeds 4 MiB")
			}
			body, err := readZIPEntry(f, limit)
			if err != nil {
				return nil, nil, err
			}
			total += int64(len(body))
			cover = &ListingCover{Path: f.Name, Body: body}
			continue
		}
		kind, err := Classify(f.Name)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid theme ZIP file %q: %w", f.Name, err)
		}
		limit := min(Limit(kind), MaxBytes-total)
		if f.UncompressedSize64 > uint64(limit) || len(files) >= themeproto.MaxFiles {
			return nil, nil, errors.New("theme ZIP exceeds file count or decompression limits")
		}
		body, err := readZIPEntry(f, limit)
		if err != nil {
			return nil, nil, err
		}
		total += int64(len(body))
		files[f.Name] = body
	}
	if len(files) == 0 {
		return nil, nil, errors.New("theme ZIP must contain a theme")
	}
	return files, cover, nil
}

func recordArchivePath(f *zip.File, entries, dirs map[string]string) error {
	name := strings.TrimSuffix(f.Name, "/")
	if name == "" || len(name) > 200 || path.Clean(name) != name {
		return errors.New("theme ZIP contains an invalid relative path")
	}
	for _, part := range strings.Split(name, "/") {
		if !portableSegment.MatchString(part) || strings.HasSuffix(part, ".") || reservedSegment.MatchString(part) {
			return errors.New("theme ZIP contains a nonportable path")
		}
	}
	key := strings.ToLower(name)
	if entries[key] != "" || (!f.FileInfo().IsDir() && dirs[key] != "") {
		return fmt.Errorf("theme ZIP contains a path collision at %q", name)
	}
	entries[key] = name
	if f.FileInfo().IsDir() {
		if old := dirs[key]; old != "" && old != name {
			return fmt.Errorf("theme ZIP contains a directory case collision at %q", name)
		}
		dirs[key] = name
	}
	for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
		folded := strings.ToLower(dir)
		existing := dirs[folded]
		if (existing != "" && existing != dir) || (entries[folded] != "" && existing == "") {
			return fmt.Errorf("theme ZIP contains a path collision at %q", dir)
		}
		dirs[folded] = dir
	}
	return nil
}

func readZIPEntry(f *zip.File, limit int64) ([]byte, error) {
	r, err := f.Open()
	if err != nil {
		return nil, fmt.Errorf("unreadable archive entry %q", f.Name)
	}
	defer r.Close()
	// The caller checked the declared size against the remaining budget.
	// Leave room for ReadFrom to check EOF and CRC without growing the buffer.
	body := bytes.NewBuffer(make([]byte, 0, f.UncompressedSize64+bytes.MinRead))
	n, err := body.ReadFrom(io.LimitReader(r, limit+1))
	if err != nil || n > limit || uint64(n) != f.UncompressedSize64 {
		return nil, fmt.Errorf("damaged or oversized archive entry %q", f.Name)
	}
	return body.Bytes(), nil
}
