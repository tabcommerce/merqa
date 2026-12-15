package media

import (
	"bytes"
	"encoding/binary"
	"io"
)

// Video is published without re-encoding. The checks below establish that the
// verified bytes are a well-formed MP4 or WebM container and nothing else: the
// top-level structure must account for every byte, so no other document can be
// appended to or prefixed before it. The media CDN serves it with the reserved
// video type, nosniff and a restrictive CSP.

const (
	maxMP4Boxes   = 4096
	maxWebMHeader = 4096
	maxWebMItems  = 1 << 20
)

var mp4Brands = map[string]bool{
	"isom": true, "iso2": true, "iso3": true, "iso4": true, "iso5": true, "iso6": true,
	"mp41": true, "mp42": true, "avc1": true, "M4V ": true, "dash": true, "MSNV": true,
}

var mp4TopLevel = map[string]bool{
	"ftyp": true, "moov": true, "mdat": true, "free": true, "skip": true, "wide": true, "uuid": true,
	"udta": true, "meta": true, "pdin": true, "moof": true, "mfra": true, "sidx": true, "ssix": true,
	"styp": true, "emsg": true, "prft": true,
}

const (
	ebmlHeaderID  = 0x1A45DFA3
	ebmlDocTypeID = 0x4282
	segmentID     = 0x18538067
	infoID        = 0x1549A966
	tracksID      = 0x1654AE6B
	clusterID     = 0x1F43B675
)

var webmSegmentChildren = map[uint32]bool{
	0x114D9B74: true, infoID: true, tracksID: true, clusterID: true, 0x1C53BB6B: true,
	0x1254C367: true, 0x1043A770: true, 0x1941A469: true, 0xEC: true, 0xBF: true,
}

func validateVideo(r io.ReaderAt, size int64, mime string) error {
	switch mime {
	case "video/mp4":
		return validateMP4(r, size)
	case "video/webm":
		return validateWebM(r, size)
	}
	return errInvalidFile
}

func validateMP4(r io.ReaderAt, size int64) error {
	var off int64
	moov, mdat := 0, 0
	for count := 1; off < size; count++ {
		if count > maxMP4Boxes || size-off < 8 {
			return errInvalidFile
		}
		var header [16]byte
		if _, err := r.ReadAt(header[:8], off); err != nil {
			return errInvalidFile
		}
		kind := string(header[4:8])
		boxSize, headerSize := int64(binary.BigEndian.Uint32(header[:4])), int64(8)
		switch boxSize {
		case 1:
			if size-off < 16 {
				return errInvalidFile
			}
			if _, err := r.ReadAt(header[8:16], off+8); err != nil {
				return errInvalidFile
			}
			large := binary.BigEndian.Uint64(header[8:16])
			if large > uint64(size-off) {
				return errInvalidFile
			}
			boxSize, headerSize = int64(large), 16
		case 0:
			boxSize = size - off
		}
		if boxSize < headerSize || boxSize > size-off || !mp4TopLevel[kind] {
			return errInvalidFile
		}
		if count == 1 {
			if kind != "ftyp" || boxSize < headerSize+8 || boxSize > 1024 {
				return errInvalidFile
			}
			brands := make([]byte, boxSize-headerSize)
			if _, err := r.ReadAt(brands, off+headerSize); err != nil || !mp4BrandAllowed(brands) {
				return errInvalidFile
			}
		} else if kind == "ftyp" {
			return errInvalidFile
		}
		switch kind {
		case "moov":
			moov++
		case "mdat":
			mdat++
		}
		off += boxSize
	}
	if moov != 1 || mdat < 1 {
		return errInvalidFile
	}
	return nil
}

// mp4BrandAllowed reads major brand, minor version and compatible brands.
func mp4BrandAllowed(payload []byte) bool {
	if len(payload) < 8 || (len(payload)-8)%4 != 0 {
		return false
	}
	if mp4Brands[string(payload[:4])] {
		return true
	}
	for i := 8; i < len(payload); i += 4 {
		if mp4Brands[string(payload[i:i+4])] {
			return true
		}
	}
	return false
}

// ebmlElement reads an element header at off: its raw ID, data offset and
// size. unknown reports the reserved "unknown size" encoding.
func ebmlElement(r io.ReaderAt, off, limit int64) (id uint32, data int64, length int64, unknown bool, err error) {
	var buf [8]byte
	if off >= limit {
		return 0, 0, 0, false, errInvalidFile
	}
	if _, err := r.ReadAt(buf[:1], off); err != nil {
		return 0, 0, 0, false, errInvalidFile
	}
	idLength := leadingZeros(buf[0]) + 1
	if idLength > 4 || off+int64(idLength) > limit {
		return 0, 0, 0, false, errInvalidFile
	}
	if _, err := r.ReadAt(buf[:idLength], off); err != nil {
		return 0, 0, 0, false, errInvalidFile
	}
	for _, b := range buf[:idLength] {
		id = id<<8 | uint32(b)
	}
	off += int64(idLength)
	if off >= limit {
		return 0, 0, 0, false, errInvalidFile
	}
	if _, err := r.ReadAt(buf[:1], off); err != nil {
		return 0, 0, 0, false, errInvalidFile
	}
	sizeLength := leadingZeros(buf[0]) + 1
	if sizeLength > 8 || off+int64(sizeLength) > limit {
		return 0, 0, 0, false, errInvalidFile
	}
	if _, err := r.ReadAt(buf[:sizeLength], off); err != nil {
		return 0, 0, 0, false, errInvalidFile
	}
	value := uint64(buf[0] & (0xff >> sizeLength))
	allOnes := value == uint64(0xff>>sizeLength)
	for _, b := range buf[1:sizeLength] {
		value = value<<8 | uint64(b)
		allOnes = allOnes && b == 0xff
	}
	data = off + int64(sizeLength)
	if allOnes {
		return id, data, 0, true, nil
	}
	if value > uint64(limit-data) {
		return 0, 0, 0, false, errInvalidFile
	}
	return id, data, int64(value), false, nil
}

func leadingZeros(b byte) int {
	n := 0
	for mask := byte(0x80); mask != 0 && b&mask == 0; mask >>= 1 {
		n++
	}
	return n
}

func validateWebM(r io.ReaderAt, size int64) error {
	id, data, length, unknown, err := ebmlElement(r, 0, size)
	if err != nil || id != ebmlHeaderID || unknown || length > maxWebMHeader {
		return errInvalidFile
	}
	header := make([]byte, length)
	if _, err := r.ReadAt(header, data); err != nil {
		return errInvalidFile
	}
	headerReader := bytes.NewReader(header)
	docType := ""
	for off := int64(0); off < length; {
		childID, childData, childLength, childUnknown, err := ebmlElement(headerReader, off, length)
		if err != nil || childUnknown {
			return errInvalidFile
		}
		if childID == ebmlDocTypeID {
			docType = string(bytes.TrimRight(header[childData:childData+childLength], "\x00"))
		}
		off = childData + childLength
	}
	if docType != "webm" {
		return errInvalidFile
	}
	segment, segmentData, segmentLength, segmentUnknown, err := ebmlElement(r, data+length, size)
	if err != nil || segment != segmentID {
		return errInvalidFile
	}
	end := size
	if !segmentUnknown {
		end = segmentData + segmentLength
		if end != size {
			return errInvalidFile
		}
	}
	info, tracks := false, false
	for off, count := segmentData, 0; off < end; count++ {
		if count > maxWebMItems {
			return errInvalidFile
		}
		childID, childData, childLength, childUnknown, err := ebmlElement(r, off, end)
		if err != nil || !webmSegmentChildren[childID] {
			return errInvalidFile
		}
		switch childID {
		case infoID:
			info = true
		case tracksID:
			tracks = true
		}
		if childUnknown {
			// Live-style clusters run to the end of the segment.
			if childID != clusterID {
				return errInvalidFile
			}
			break
		}
		off = childData + childLength
	}
	if !info || !tracks {
		return errInvalidFile
	}
	return nil
}
