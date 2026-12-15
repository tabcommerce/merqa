package reviews

import (
	"context"
	"encoding/binary"
	"math"

	"github.com/bluenviron/mediacommon/v2/pkg/bits"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/vp9"
)

// Read EBML variable integers; the first bit denotes their encoded width.
func ebmlInt(b []byte, id bool) (value uint64, width int, unknown bool) {
	if len(b) == 0 || b[0] == 0 {
		return
	}
	mask := byte(0x80)
	width = 1
	for b[0]&mask == 0 {
		mask >>= 1
		width++
	}
	if len(b) < width || id && width > 4 {
		return 0, 0, false
	}
	value = uint64(b[0] &^ mask)
	if id {
		value = uint64(b[0])
	}
	for _, part := range b[1:width] {
		value = value<<8 | uint64(part)
	}
	return value, width, !id && value == 1<<(7*width)-1
}

func ebmlPart(b []byte) (id uint64, data, rest []byte, unknown bool) {
	id, i, _ := ebmlInt(b, true)
	if i == 0 {
		return 0, nil, nil, false
	}
	n, j, unknown := ebmlInt(b[i:], false)
	if j == 0 {
		return 0, nil, nil, false
	}
	b = b[i+j:]
	if unknown {
		return id, b, nil, true
	}
	if n > uint64(len(b)) {
		return 0, nil, nil, false
	}
	return id, b[:n], b[n:], false
}

// No recursive descent or allocation based on declared element lengths.
func elements(b []byte, visit func(uint64, []byte) bool) bool {
	for i := 0; len(b) > 0; i++ {
		if i >= maxSamples {
			return false
		}
		id, v, rest, unknown := ebmlPart(b)
		if id == 0 || unknown || !visit(id, v) {
			return false
		}
		b = rest
	}
	return true
}

type ebmlFields map[uint64][]byte

func unique(b []byte) ebmlFields {
	m := ebmlFields{}
	if !elements(b, func(id uint64, v []byte) bool {
		if id == 0xec {
			return true
		}
		if m[id] != nil || len(m) >= 128 {
			return false
		}
		m[id] = v
		return true
	}) {
		return nil
	}
	return m
}

func number(b []byte) uint64 {
	if len(b) == 0 || len(b) > 8 {
		return math.MaxUint64
	}
	var n uint64
	for _, c := range b {
		n = n<<8 | uint64(c)
	}
	return n
}

const minuteNS = 60_000_000_000

type webMovie struct {
	ctx            context.Context
	scale          uint64
	duration       float64
	video, audio   uint64
	codec          string
	width, height  int
	frameNS        uint64
	frames, blocks int
}

func reviewWebM(ctx context.Context, b []byte) bool {
	id, header, tail, unknown := ebmlPart(b)
	if id != 0x1a45dfa3 || unknown || len(header) > 4096 || string(unique(header)[0x4282]) != "webm" {
		return false
	}
	id, segment, rest, _ := ebmlPart(tail)
	if id != 0x18538067 || len(rest) != 0 {
		return false
	}
	m := webMovie{ctx: ctx, scale: 1000000}
	return elements(segment, func(id uint64, v []byte) bool {
		switch id {
		case 0x1549a966:
			if m.duration != 0 {
				return false
			}
			info := unique(v)
			if s := info[0x2ad7b1]; s != nil {
				m.scale = number(s)
			}
			if m.scale == 0 || m.scale > minuteNS {
				return false
			}
			d := info[0x4489]
			switch len(d) {
			case 4:
				m.duration = float64(math.Float32frombits(binary.BigEndian.Uint32(d)))
			case 8:
				m.duration = math.Float64frombits(binary.BigEndian.Uint64(d))
			}
			m.duration *= float64(m.scale)
			return m.duration > 0 && m.duration <= minuteNS
		case 0x1654ae6b:
			if m.video != 0 {
				return false
			}
			return elements(v, m.track) && m.video != 0
		case 0x1f43b675:
			return m.video != 0 && m.duration > 0 && m.cluster(v)
		case 0x114d9b74, 0x1c53bb6b, 0x1254c367, 0xec, 0xbf:
			return true
		default:
			return false
		}
	}) && m.frames > 0
}

func (m *webMovie) track(id uint64, b []byte) bool {
	if id == 0xec || id == 0xbf {
		return true
	}
	if id != 0xae {
		return false
	}
	t := unique(b)
	n := number(t[0xd7])
	if n == 0 || n > 0xffff || n == m.video || n == m.audio || t[0x6d80] != nil || t[0x23314f] != nil {
		return false
	}
	codec := string(t[0x86])
	switch number(t[0x83]) {
	case 1:
		if m.video != 0 || codec != "V_VP8" && codec != "V_VP9" || t[0xe1] != nil {
			return false
		}
		m.video, m.codec = n, codec
		video := unique(t[0xe0])
		w, h := number(video[0xb0]), number(video[0xba])
		if w > 8192 || h > 8192 || !reviewDimensions(int(w), int(h)) {
			return false
		}
		m.width, m.height = int(w), int(h)
		if d := t[0x23e383]; d != nil {
			m.frameNS = number(d)
			if m.frameNS == 0 || m.frameNS > minuteNS {
				return false
			}
		}
	case 2:
		if m.audio != 0 || codec != "A_OPUS" && codec != "A_VORBIS" || t[0xe0] != nil || unique(t[0xe1]) == nil {
			return false
		}
		m.audio = n
	default:
		return false
	}
	return true
}

func (m *webMovie) cluster(b []byte) bool {
	var base uint64
	timed := false
	return elements(b, func(id uint64, data []byte) bool {
		switch id {
		case 0xe7:
			if timed {
				return false
			}
			timed = true
			base = number(data)
			return base <= minuteNS/m.scale
		case 0xa3:
			return timed && m.block(base, data, 0)
		case 0xa0:
			group := unique(data)
			if group == nil || group[0x75a1] != nil {
				return false
			}
			var length uint64
			if d := group[0x9b]; d != nil {
				ticks := number(d)
				if ticks == 0 || ticks > minuteNS/m.scale {
					return false
				}
				length = ticks * m.scale
			}
			return timed && m.block(base, group[0xa1], length)
		case 0xa7, 0xab, 0xec, 0xbf:
			return true
		default:
			return false
		}
	}) && timed
}

func (m *webMovie) block(base uint64, b []byte, length uint64) bool {
	m.blocks++
	if m.ctx.Err() != nil || m.blocks > maxSamples {
		return false
	}
	track, n, _ := ebmlInt(b, false)
	if n == 0 || track == 0 || len(b) < n+4 || b[n+2]&6 != 0 {
		return false
	} // no lacing
	at := int64(base) + int64(int16(u16(b[n:])))
	if at < 0 || uint64(at) > minuteNS/m.scale {
		return false
	}
	start := uint64(at) * m.scale
	if start >= minuteNS || float64(start) >= m.duration {
		return false
	}
	if track == m.video {
		if length == 0 {
			length = m.frameNS
		}
		if !m.frame(b[n+3:]) {
			return false
		}
		m.frames++
	} else if track != m.audio {
		return false
	}
	return length <= minuteNS-start && float64(start+length) <= m.duration+float64(m.scale)
}

func (m *webMovie) frame(b []byte) bool {
	if m.codec == "V_VP8" {
		if len(b) < 3 || b[0]&14 > 6 {
			return false
		}
		header := 3
		if b[0]&1 == 0 {
			header = 10
			if len(b) < 10 || string(b[3:6]) != "\x9d\x01\x2a" || int(binary.LittleEndian.Uint16(b[6:])) != m.width || int(binary.LittleEndian.Uint16(b[8:])) != m.height {
				return false
			}
		} else if m.frames == 0 {
			return false
		}
		partition := le24(b) >> 5
		return partition > 0 && partition < len(b)-header
	}
	// A superframe can hide additional frame headers after the first.
	marker := b[len(b)-1]
	if marker&0xe0 == 0xc0 {
		index := 2 + (1+int(marker&7))*(1+int((marker>>3)&3))
		if len(b) >= index && b[len(b)-index] == marker {
			return false
		}
	}
	var h vp9.Header
	if h.Unmarshal(b) != nil || h.ShowExistingFrame {
		return false
	}
	if !h.NonKeyFrame {
		return len(b) > 10 && h.Width() == m.width && h.Height() == m.height
	}
	if m.frames == 0 || len(b) < 6 {
		return false
	}
	// Inter frames either reuse a reference size or supply explicit dimensions.
	pos := 8
	if h.Profile == 3 {
		pos++
	}
	if !h.ShowFrame {
		intra, err := bits.ReadFlag(b, &pos)
		if err != nil || intra {
			return false
		}
	}
	if !h.ErrorResilientMode {
		pos += 2
	}
	pos += 8 + 3*4 // refresh flags and three reference indices/sign biases
	for range 3 {
		reuse, err := bits.ReadFlag(b, &pos)
		if err != nil {
			return false
		}
		if reuse {
			return true
		}
	}
	w, err := bits.ReadBits(b, &pos, 16)
	if err != nil {
		return false
	}
	height, err := bits.ReadBits(b, &pos, 16)
	return err == nil && int(w)+1 == m.width && int(height)+1 == m.height
}
