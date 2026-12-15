package storeexit

import (
	"archive/zip"
	"bufio"
	"encoding/binary"
	"io"
	"os"
)

const (
	maxThemeZIPEntries    = 100_000
	maxThemeZIPDirectory  = 16 << 20
	themeZIPCentralHeader = 46
	themeZIP64Extra       = 28 // Go's canonical writer includes sizes and offset in the central record.
	themeZIPEnd           = 22
	themeZIP64End         = 56
	themeZIP64Locator     = 20
)

// Bound what the canonical writer can emit before it allocates directory
// entries or fetches bodies. Charge the ZIP64 allowance up front even when
// small members will not use it.
func exitThemeZIPFits(bodies int) bool {
	count := 1 + len(themeSections) + bodies
	if count > maxThemeZIPEntries {
		return false
	}
	central := count*(themeZIPCentralHeader+themeZIP64Extra) + len("store.json") + bodies*len("bodies/") + bodies*64
	for _, section := range themeSections {
		central += len(section) + len(".ndjson")
	}
	return central <= maxThemeZIPDirectory
}

type exitThemeZIP struct {
	*zip.Reader
	io.Closer
}

func openExitThemeZIP(name string) (_ *exitThemeZIP, err error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			f.Close()
		}
	}()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, ErrInvalidBundle
	}
	if err := checkExitThemeZIPDirectory(f, info.Size()); err != nil {
		return nil, err
	}
	z, err := zip.NewReader(f, info.Size())
	if err != nil {
		return nil, err
	}
	return &exitThemeZIP{z, f}, nil
}

// archive/zip reads past an underreported count, then compares the count
// modulo 65536. Walk the actual, bounded directory before it allocates. Only
// the single-disk, comment-free envelope emitted by our writer is needed.
func checkExitThemeZIPDirectory(r io.ReaderAt, size int64) error {
	le := binary.LittleEndian
	end := size - themeZIPEnd
	var tail [themeZIPEnd]byte
	if end < 0 {
		return ErrInvalidBundle
	}
	if _, err := r.ReadAt(tail[:], end); err != nil || le.Uint32(tail[:4]) != 0x06054b50 ||
		le.Uint32(tail[4:8]) != 0 || le.Uint16(tail[8:10]) != le.Uint16(tail[10:12]) || le.Uint16(tail[20:22]) != 0 {
		return ErrInvalidBundle
	}
	count, length, offset := uint64(le.Uint16(tail[10:12])), uint64(le.Uint32(tail[12:16])), uint64(le.Uint32(tail[16:20]))
	if count == 0xffff || length == 0xffffffff || offset == 0xffffffff {
		end -= themeZIP64End + themeZIP64Locator
		var ext [themeZIP64End + themeZIP64Locator]byte
		if end < 0 {
			return ErrInvalidBundle
		}
		if _, err := r.ReadAt(ext[:], end); err != nil || le.Uint32(ext[:4]) != 0x06064b50 || le.Uint64(ext[4:12]) != themeZIP64End-12 ||
			le.Uint64(ext[16:24]) != 0 || le.Uint64(ext[24:32]) != le.Uint64(ext[32:40]) ||
			le.Uint32(ext[56:60]) != 0x07064b50 || le.Uint32(ext[60:64]) != 0 || le.Uint64(ext[64:72]) != uint64(end) || le.Uint32(ext[72:76]) != 1 {
			return ErrInvalidBundle
		}
		// Go 1.27 saturates only overflowing fields in the legacy end
		// record. Every concrete value must agree with the ZIP64 record.
		count64, length64, offset64 := le.Uint64(ext[32:40]), le.Uint64(ext[40:48]), le.Uint64(ext[48:56])
		if (count != 0xffff && count != count64) || (length != 0xffffffff && length != length64) ||
			(offset != 0xffffffff && offset != offset64) {
			return ErrInvalidBundle
		}
		count, length, offset = count64, length64, offset64
	} else if length == 0xffff {
		// Go 1.26 archive/zip also probes for a ZIP64 locator at this legacy size.
		// Do not let bytes inside the final central record redirect that reader.
		var sig [4]byte
		if _, err := r.ReadAt(sig[:], end-themeZIP64Locator); err != nil || le.Uint32(sig[:]) == 0x07064b50 {
			return ErrInvalidBundle
		}
	}
	if length > maxThemeZIPDirectory || count > maxThemeZIPEntries || count*themeZIPCentralHeader > length ||
		offset > uint64(end) || length != uint64(end)-offset {
		return ErrInvalidBundle
	}
	central := bufio.NewReader(io.NewSectionReader(r, int64(offset), int64(length)))
	var header [themeZIPCentralHeader]byte
	for remaining := int64(length); remaining != 0; count-- {
		if count == 0 || remaining < themeZIPCentralHeader {
			return ErrInvalidBundle
		}
		if _, err := io.ReadFull(central, header[:]); err != nil || le.Uint32(header[:4]) != 0x02014b50 || le.Uint16(header[34:36]) != 0 {
			return ErrInvalidBundle
		}
		variable := int(le.Uint16(header[28:30])) + int(le.Uint16(header[30:32])) + int(le.Uint16(header[32:34]))
		remaining -= themeZIPCentralHeader + int64(variable)
		if remaining < 0 {
			return ErrInvalidBundle
		}
		if _, err := central.Discard(variable); err != nil {
			return ErrInvalidBundle
		}
	}
	if count != 0 {
		return ErrInvalidBundle
	}
	return nil
}
