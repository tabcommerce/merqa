package storeexit

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"io"
)

// The bundle owner passes an already verified, private local file. Use its
// remaining extent directly; do not read the entire member or spool it again.
func translationZIPFile(r io.Reader) (*zip.File, error) {
	s, ok := r.(interface {
		io.ReaderAt
		io.Seeker
	})
	if !ok {
		return nil, ErrInvalidBundle
	}
	start, err := s.Seek(0, io.SeekCurrent)
	if err != nil {
		return nil, err
	}
	end, err := s.Seek(0, io.SeekEnd)
	if _, seekErr := s.Seek(start, io.SeekStart); seekErr != nil {
		return nil, seekErr
	}
	if err != nil {
		return nil, err
	}
	if start < 0 || end < start {
		return nil, ErrInvalidBundle
	}
	size := end - start
	src := io.NewSectionReader(s, start, size)
	dir, err := translationDirectoryBound(src, size)
	if err != nil {
		return nil, err
	}
	z, err := zip.NewReader(src, size)
	if err != nil {
		return nil, err
	}
	if len(z.File) != 1 {
		return nil, ErrInvalidBundle
	}
	f := z.File[0]
	offset, err := f.DataOffset()
	if err != nil {
		return nil, err
	}
	if f.Name != "fields.ndjson" || f.Method != zip.Store || f.Flags&1 != 0 || !f.Mode().IsRegular() || f.CompressedSize64 != f.UncompressedSize64 || offset < 0 || uint64(offset) > dir || f.UncompressedSize64 > dir-uint64(offset) {
		return nil, ErrInvalidBundle
	}
	return f, nil
}

// archive/zip allocates its file list before returning it, so checking len
// afterward alone cannot bound a hostile directory. Only preflight the ZIP
// end record's allocation count and directory extent (APPNOTE 4.3.14–16).
// archive/zip itself parses every entry, header, descriptor and checksum.
func translationDirectoryBound(r io.ReaderAt, size int64) (uint64, error) {
	const endLen = 22
	if size < endLen {
		return 0, ErrInvalidBundle
	}
	b := make([]byte, min(size, 65535+endLen)) // maximum archive comment
	base := size - int64(len(b))
	if _, err := r.ReadAt(b, base); err != nil {
		return 0, err
	}
	i := bytes.LastIndex(b[:len(b)-endLen+4], []byte("PK\x05\x06"))
	le := binary.LittleEndian
	if i < 0 || i+endLen+int(le.Uint16(b[i+20:])) != len(b) {
		return 0, ErrInvalidBundle
	}
	h := b[i:]
	footer := uint64(base + int64(i))
	count := uint64(le.Uint16(h[10:]))
	n := uint64(le.Uint32(h[12:]))
	dir := uint64(le.Uint32(h[16:]))
	if count == 0xffff || dir == 0xffffffff || n == 0xffff {
		var loc [20]byte
		if _, err := r.ReadAt(loc[:], int64(footer)-20); err != nil {
			return 0, err
		}
		if string(loc[:4]) == "PK\x06\x07" {
			var end64 [56]byte
			at := le.Uint64(loc[8:])
			if le.Uint32(loc[4:]) != 0 || le.Uint32(loc[16:]) != 1 || at > footer || footer-at != uint64(len(loc)+len(end64)) {
				return 0, ErrInvalidBundle
			}
			if _, err := r.ReadAt(end64[:], int64(at)); err != nil {
				return 0, err
			}
			if string(end64[:4]) != "PK\x06\x06" {
				return 0, ErrInvalidBundle
			}
			footer, count, n, dir = at, le.Uint64(end64[32:]), le.Uint64(end64[40:]), le.Uint64(end64[48:])
		}
	}
	// A single central header, name, extra and comment fit within 256 KiB.
	// Require its actual position, not a forged offset into the payload.
	if count != 1 || n > 256<<10 || n > footer || dir != footer-n {
		return 0, ErrInvalidBundle
	}
	return dir, nil
}
