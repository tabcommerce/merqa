package reviews

import (
	"bytes"
	"context"
	"encoding/binary"

	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
)

func u32(b []byte) uint64 { return uint64(binary.BigEndian.Uint32(b)) }
func u16(b []byte) int    { return int(binary.BigEndian.Uint16(b)) }

// Walk a single level. Callers descend only through the fixed movie hierarchy.
func mp4Boxes(b []byte, visit func(string, []byte) bool) bool {
	for count := 0; len(b) > 0; count++ {
		if count >= 4096 || len(b) < 8 {
			return false
		}
		size, header := u32(b), uint64(8)
		switch size {
		case 0:
			size = uint64(len(b))
		case 1:
			if len(b) < 16 {
				return false
			}
			size, header = binary.BigEndian.Uint64(b[8:]), 16
		}
		if size < header || size > uint64(len(b)) || !visit(string(b[4:8]), b[header:size]) {
			return false
		}
		b = b[size:]
	}
	return true
}

type mp4Fields map[string][]byte

func fields(b []byte) mp4Fields {
	m := mp4Fields{}
	if !mp4Boxes(b, func(k string, v []byte) bool {
		if k == "free" || k == "skip" {
			return true
		}
		if m[k] != nil {
			return false
		}
		m[k] = v
		return true
	}) {
		return nil
	}
	return m
}

type movie struct {
	ctx             context.Context
	file            []byte
	start, end      uint64
	scale, duration uint64
	videos          int
	trackIDs        map[uint64]bool
}

// Only self-contained, unfragmented movies have a complete sample table.
// Keep a single media extent and require every chunk to lie inside it.
func reviewMP4(ctx context.Context, b []byte) bool {
	b = b[:len(b):len(b)]
	if len(b) < 16 || string(b[4:8]) != "ftyp" {
		return false
	}
	m := movie{ctx: ctx, file: b, trackIDs: map[uint64]bool{}}
	var moov []byte
	branded := false
	if !mp4Boxes(b, func(k string, v []byte) bool {
		switch k {
		case "ftyp":
			if branded || len(v) < 8 || len(v)%4 != 0 || len(v) > 4096 {
				return false
			}
			for i := 0; i < len(v); i += 4 {
				if i != 4 && string(v[i:i+3]) == "mp4" {
					branded = true
				}
			}
			return branded
		case "moov":
			if moov != nil {
				return false
			}
			moov = v
		case "mdat":
			if m.start != 0 || len(v) == 0 {
				return false
			}
			m.start = uint64(len(b) - cap(v))
			m.end = m.start + uint64(len(v))
		case "free", "skip", "wide":
		default:
			return false
		}
		return true
	}) || m.start == 0 {
		return false
	}
	var tracks [][]byte
	if !mp4Boxes(moov, func(k string, v []byte) bool {
		switch k {
		case "mvhd":
			if m.scale != 0 {
				return false
			}
			if len(v) < 100 {
				return false
			}
			m.scale, m.duration = mp4Duration(v)
			return m.scale != 0
		case "trak":
			tracks = append(tracks, v)
			return len(tracks) <= 2
		case "udta", "meta":
			return !bytes.Contains(v, []byte("covr"))
		default:
			return false
		}
	}) || m.scale == 0 {
		return false
	}
	for _, t := range tracks {
		if !m.track(t) {
			return false
		}
	}
	return m.videos == 1
}

// Both mvhd and mdhd use this versioned timescale/duration prefix.
func mp4Duration(b []byte) (uint64, uint64) {
	var scale, d uint64
	switch {
	case len(b) >= 24 && b[0] == 0:
		scale, d = u32(b[12:]), u32(b[16:])
	case len(b) >= 36 && b[0] == 1:
		scale, d = u32(b[20:]), binary.BigEndian.Uint64(b[24:])
	}
	if d == 0 || d > 60*scale {
		return 0, 0
	}
	return scale, d
}

func (m *movie) track(b []byte) bool {
	t := fields(b)
	tk := t["tkhd"]
	if len(tk) < 84 || tk[0] > 1 {
		return false
	}
	off := 12 + 8*int(tk[0])
	if len(tk) != 84+12*int(tk[0]) {
		return false
	}
	id := u32(tk[off:])
	duration := u32(tk[off+8:])
	if tk[0] == 1 {
		duration = binary.BigEndian.Uint64(tk[off+8:])
	}
	if id == 0 || m.trackIDs[id] || duration == 0 || duration > m.duration {
		return false
	}
	m.trackIDs[id] = true
	media := fields(t["mdia"])
	scale, ticks := mp4Duration(media["mdhd"])
	handler := media["hdlr"]
	if scale == 0 || len(handler) < 24 {
		return false
	}
	// Accept a single, normal-rate edit for encoder delay / frame reordering.
	var delay uint64
	if edts := t["edts"]; edts != nil {
		e := fields(edts)["elst"]
		if len(e) < 20 || e[0] > 1 || len(e) != 20+8*int(e[0]) || u32(e[4:]) != 1 || u32(e[len(e)-4:]) != 65536 {
			return false
		}
		length := u32(e[8:])
		delay = u32(e[12:])
		if e[0] == 1 {
			length = binary.BigEndian.Uint64(e[8:])
			delay = binary.BigEndian.Uint64(e[16:])
		}
		if length != duration || delay > 2*scale {
			return false
		}
	}
	minf := fields(media["minf"])
	refs := fields(minf["dinf"])["dref"]
	if len(refs) != 20 || u32(refs[4:]) != 1 || u32(refs[8:]) != 12 || string(refs[12:16]) != "url " || u32(refs[16:]) != 1 {
		return false
	}
	table := fields(minf["stbl"])
	desc := table["stsd"]
	if len(desc) < 24 || u32(desc[4:]) != 1 || u32(desc[8:]) != uint64(len(desc)-8) || u16(desc[22:]) != 1 {
		return false
	}
	codec := string(desc[12:16])
	var nal int
	switch string(handler[8:12]) {
	case "vide":
		m.videos++
		if m.videos > 1 || codec != "avc1" || len(desc) < 94 {
			return false
		}
		w, h := u16(desc[40:]), u16(desc[42:])
		if !reviewDimensions(w, h) || !reviewDimensions(u16(tk[len(tk)-8:]), u16(tk[len(tk)-4:])) {
			return false
		}
		nal = avcConfig(fields(desc[94:])["avcC"], w, h)
		if nal == 0 {
			return false
		}
	case "soun":
		if len(desc) < 44 {
			return false
		}
		switch codec {
		case "mp4a":
			if !audioES(fields(desc[44:])["esds"]) {
				return false
			}
		case "Opus", "ac-3", "ec-3", "alac", ".mp3", "fLaC":
		default:
			return false
		}
	default:
		return false
	}
	return timing(table, scale, ticks, delay, nal != 0) && m.samples(table, nal)
}

// ISO 14496-1 descriptor lengths use at most four 7-bit groups.
func descriptor(b []byte, tag byte) []byte {
	if len(b) < 2 || b[0] != tag {
		return nil
	}
	size := 0
	for i := 1; i <= 4 && i < len(b); i++ {
		size = size<<7 | int(b[i]&127)
		if b[i]&128 == 0 {
			if size > len(b)-i-1 {
				return nil
			}
			return b[i+1 : i+1+size]
		}
	}
	return nil
}

func audioES(b []byte) bool {
	if len(b) < 4 {
		return false
	}
	es := descriptor(b[4:], 3)
	if len(es) < 3 || es[2]&0xe0 != 0 {
		return false
	}
	cfg := descriptor(es[3:], 4)
	if len(cfg) < 13 || cfg[1]>>2 != 5 {
		return false
	}
	switch cfg[0] {
	case 0x40, 0x66, 0x67, 0x68, 0x69, 0x6b:
		return true
	}
	return false
}

func avcConfig(b []byte, w, h int) int {
	if len(b) < 8 || b[0] != 1 || b[5]&31 != 1 {
		return 0
	}
	size := int(b[4]&3) + 1
	n := u16(b[6:])
	b = b[8:]
	if size == 3 || n < 4 || len(b) < n+4 || b[0]&31 != 7 {
		return 0
	}
	var s h264.SPS
	if s.Unmarshal(b[:n]) != nil || s.PicWidthInMbsMinus1 >= 512 || s.PicHeightInMapUnitsMinus1 >= 512 || s.ChromaFormatIdc > 3 {
		return 0
	}
	if c := s.FrameCropping; c != nil && (c.LeftOffset > 8192 || c.RightOffset > 8192 || c.TopOffset > 8192 || c.BottomOffset > 8192) {
		return 0
	}
	if s.Width() != w || s.Height() != h {
		return 0
	}
	b = b[n:]
	if b[0] != 1 || u16(b[1:]) < 2 || u16(b[1:]) > len(b)-3 || b[3]&31 != 8 {
		return 0
	}
	b = b[3+u16(b[1:]):]
	if len(b) != 0 && (len(b) != 4 || b[3] != 0) {
		return 0
	}
	return size
}

// In-band parameter sets would allow a later resolution change.
func avcSample(b []byte, size int, first bool) bool {
	slice := false
	for count := 0; len(b) > 0; count++ {
		if count >= 1024 || len(b) < size {
			return false
		}
		var n uint64
		for _, c := range b[:size] {
			n = n<<8 | uint64(c)
		}
		b = b[size:]
		if n < 1 || n > uint64(len(b)) || b[0]&128 != 0 {
			return false
		}
		switch b[0] & 31 {
		case 1, 5:
			if n < 3 || first && b[0]&31 != 5 {
				return false
			}
			slice = true
		case 6, 9, 10, 11, 12:
		default:
			return false
		}
		b = b[n:]
	}
	return slice
}

// Bound table work independently of the 20 MiB file limit, including stsz
// tables with a constant size and a forged sample count.
const maxSamples = 65536

func entries(b []byte, stride int) []byte {
	if len(b) < 8 || u32(b[4:]) > maxSamples || uint64(len(b)-8) != u32(b[4:])*uint64(stride) {
		return nil
	}
	return b[8:]
}

func timing(table mp4Fields, scale, ticks, delay uint64, video bool) bool {
	if len(table["stsz"]) < 12 {
		return false
	}
	count := u32(table["stsz"][8:])
	if count == 0 || count > maxSamples {
		return false
	}
	times := entries(table["stts"], 8)
	var offsets []byte
	if c := table["ctts"]; c != nil {
		offsets = entries(c, 8)
		if len(offsets) == 0 || c[0] > 1 {
			return false
		}
	}
	var dts, remaining, delta, repeat uint64
	var offset, earliest, latest int64
	for i := uint64(0); i < count; i++ {
		if remaining == 0 {
			if len(times) == 0 {
				return false
			}
			remaining, delta = u32(times), u32(times[4:])
			if remaining == 0 || delta == 0 {
				return false
			}
			times = times[8:]
		}
		remaining--
		if offsets != nil {
			if repeat == 0 {
				if len(offsets) == 0 {
					return false
				}
				repeat, offset = u32(offsets), int64(u32(offsets[4:]))
				if repeat == 0 {
					return false
				}
				if table["ctts"][0] == 1 {
					offset = int64(int32(offset))
				}
				offsets = offsets[8:]
			}
			repeat--
		}
		pts := int64(dts) + offset
		if i == 0 || pts < earliest {
			earliest = pts
		}
		latest = max(latest, pts+int64(delta))
		dts += delta
	}
	// B frames can shift the entire presentation by a small reorder delay.
	return remaining == 0 && repeat == 0 && len(times) == 0 && len(offsets) == 0 && dts == ticks && earliest >= 0 && (!video || earliest == int64(delay)) && latest <= int64(60*scale+delay)
}

func (m *movie) samples(t mp4Fields, nal int) bool {
	sizes := t["stsz"]
	if len(sizes) < 12 {
		return false
	}
	fixed, count := u32(sizes[4:]), u32(sizes[8:])
	sizes = sizes[12:]
	if count == 0 || count > maxSamples || fixed == 0 && uint64(len(sizes)) != 4*count || fixed != 0 && len(sizes) != 0 {
		return false
	}
	runs := entries(t["stsc"], 12)
	offsets := entries(t["stco"], 4)
	stride := 4
	if t["co64"] != nil {
		if t["stco"] != nil {
			return false
		}
		offsets, stride = entries(t["co64"], 8), 8
	}
	if len(runs) == 0 || u32(runs) != 1 || len(offsets) == 0 {
		return false
	}
	var sample, perChunk uint64
	previousEnd := m.start
	for chunk := uint64(1); len(offsets) > 0; chunk++ {
		if len(runs) > 0 && u32(runs) == chunk {
			perChunk = u32(runs[4:])
			if perChunk == 0 || u32(runs[8:]) != 1 {
				return false
			}
			runs = runs[12:]
		}
		pos := u32(offsets)
		if stride == 8 {
			pos = binary.BigEndian.Uint64(offsets)
		}
		offsets = offsets[stride:]
		if pos < previousEnd || pos >= m.end || perChunk > count-sample {
			return false
		}
		for range perChunk {
			if m.ctx.Err() != nil {
				return false
			}
			n := fixed
			if n == 0 {
				n = u32(sizes)
				sizes = sizes[4:]
			}
			if n == 0 || n > m.end-pos {
				return false
			}
			if nal != 0 && !avcSample(m.file[pos:pos+n], nal, sample == 0) {
				return false
			}
			pos += n
			sample++
		}
		previousEnd = pos
	}
	return sample == count && len(runs) == 0
}
