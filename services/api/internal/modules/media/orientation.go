package media

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"io"
)

// Only inspect the primary TIFF directory. Never follow thumbnail or
// maker-specific offsets, and never allocate from an untrusted chunk size.
func tiffOrientation(src io.Reader) int {
	var header [8]byte
	if _, err := io.ReadFull(src, header[:6]); err != nil {
		return 0
	}
	if string(header[:6]) == "Exif\x00\x00" {
		if _, err := io.ReadFull(src, header[:]); err != nil {
			return 0
		}
	} else if _, err := io.ReadFull(src, header[6:]); err != nil {
		return 0
	}
	var order binary.ByteOrder
	switch string(header[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 0
	}
	offset := order.Uint32(header[4:])
	if order.Uint16(header[2:]) != 42 || offset < 8 {
		return 0
	}
	if _, err := io.CopyN(io.Discard, src, int64(offset)-8); err != nil {
		return 0
	}
	var entry [12]byte
	if _, err := io.ReadFull(src, entry[:2]); err != nil {
		return 0
	}
	for range order.Uint16(entry[:2]) {
		if _, err := io.ReadFull(src, entry[:]); err != nil {
			return 0
		}
		if order.Uint16(entry[:]) == 0x112 && order.Uint16(entry[2:]) == 3 && order.Uint32(entry[4:]) == 1 {
			if n := order.Uint16(entry[8:]); n >= 1 && n <= 8 {
				return int(n)
			}
		}
	}
	return 0
}

// Walk only container framing, including chunks after image data. Broken
// optional metadata is ignored. The codec still validates the full image.
func photoOrientation(src io.Reader, mime string) int {
	r := bufio.NewReader(io.LimitReader(src, MaxLibraryBytes))
	switch mime {
	case "image/jpeg":
		r.Discard(2)
	case "image/png":
		r.Discard(8)
	case "image/webp":
		r.Discard(12)
	default:
		return 1
	}
	var buf [8]byte
	for {
		var length, padding int64
		var exif bool
		if mime == "image/jpeg" {
			// APP1 precedes the first scan. Allow padding between markers.
			marker, err := r.ReadByte()
			if err != nil {
				return 1
			}
			if marker != 0xff {
				continue
			}
			for marker == 0xff {
				marker, err = r.ReadByte()
				if err != nil {
					return 1
				}
			}
			if marker == 0xda || marker == 0xd9 {
				return 1
			}
			if marker == 0 || marker == 1 || marker >= 0xd0 && marker <= 0xd7 {
				continue
			}
			if _, err := io.ReadFull(r, buf[:2]); err != nil {
				return 1
			}
			length = int64(binary.BigEndian.Uint16(buf[:])) - 2
			if length < 0 {
				return 1
			}
			if marker == 0xe1 && length >= 6 {
				prefix, _ := r.Peek(6)
				exif = bytes.Equal(prefix, []byte("Exif\x00\x00"))
			}
		} else {
			if _, err := io.ReadFull(r, buf[:]); err != nil {
				return 1
			}
			if mime == "image/png" {
				if string(buf[4:]) == "IEND" {
					return 1
				}
				length = int64(binary.BigEndian.Uint32(buf[:]))
				padding = 4 // CRC
				exif = string(buf[4:]) == "eXIf"
			} else {
				length = int64(binary.LittleEndian.Uint32(buf[4:]))
				padding = length % 2
				exif = string(buf[:4]) == "EXIF"
			}
		}
		if exif {
			part := &io.LimitedReader{R: r, N: length}
			if n := tiffOrientation(part); n != 0 {
				return n
			}
			length = part.N
		}
		if _, err := io.CopyN(io.Discard, r, length+padding); err != nil {
			return 1
		}
	}
}

// Map an output coordinate back to the source. The encoder reads this view
// directly, avoiding a second decoded surface for large PNGs.
type orientedImage struct {
	image.Image
	orientation int
}

func (im orientedImage) Bounds() image.Rectangle {
	b := im.Image.Bounds()
	if im.orientation >= 5 {
		return image.Rect(0, 0, b.Dy(), b.Dx())
	}
	return b
}
func (im orientedImage) At(x, y int) color.Color {
	b := im.Image.Bounds()
	if im.orientation >= 5 {
		x, y = y, x
	}
	switch im.orientation {
	case 2, 3, 7, 8:
		x = b.Dx() - 1 - x
	}
	switch im.orientation {
	case 3, 4, 6, 7:
		y = b.Dy() - 1 - y
	}
	return im.Image.At(x, y)
}

func upright(img image.Image, orientation int) image.Image {
	if orientation == 1 {
		return img
	}
	return orientedImage{img, orientation}
}
