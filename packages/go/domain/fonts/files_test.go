package fonts

import (
	"encoding/binary"
	"errors"
	"testing"
)

// fakeFont builds a structurally valid font file of the given signature and
// size: 10 tables, a WOFF2 directory of zero-length cmap entries or WOFF
// directory entries pointing at 4 bytes each after the directory.
func fakeFont(signature string, size int) []byte {
	body := make([]byte, size)
	copy(body, signature)
	copy(body[4:], "\x00\x01\x00\x00")
	binary.BigEndian.PutUint32(body[8:], uint32(size))
	binary.BigEndian.PutUint16(body[12:], 10)
	if signature == "wOFF" {
		data := 44 + 20*10
		for i := range 10 {
			entry := body[44+20*i:]
			copy(entry, "tab"+string(rune('a'+i)))
			binary.BigEndian.PutUint32(entry[4:], uint32(data+4*i))
			binary.BigEndian.PutUint32(entry[8:], 4)
			binary.BigEndian.PutUint32(entry[12:], 4)
		}
	}
	return body
}

func TestCheckFontFile(t *testing.T) {
	for name, tc := range map[string]struct {
		body   []byte
		format string
		err    error
	}{
		"woff2":           {fakeFont("wOF2", 600), "woff2", nil},
		"woff":            {fakeFont("wOFF", 600), "woff", nil},
		"ttf":             {append([]byte("\x00\x01\x00\x00"), make([]byte, 100)...), "", ErrNotFont},
		"html":            {[]byte("<!doctype html><html>…</html>" + string(make([]byte, 60))), "", ErrNotFont},
		"truncated":       {fakeFont("wOF2", 600)[:300], "", ErrNotFont},
		"short header":    {fakeFont("wOF2", 600)[:20], "", ErrNotFont},
		"too large":       {fakeFont("wOF2", MaxFileBytes+1), "", ErrTooLarge},
		"no tables":       {func() []byte { b := fakeFont("wOF2", 600); binary.BigEndian.PutUint16(b[12:], 0); return b }(), "", ErrNotFont},
		"unknown flavor":  {func() []byte { b := fakeFont("wOF2", 600); copy(b[4:], "EXE!"); return b }(), "", ErrNotFont},
		"empty":           {nil, "", ErrNotFont},
		"at the size cap": {fakeFont("wOFF", MaxFileBytes), "woff", nil},
	} {
		t.Run(name, func(t *testing.T) {
			format, err := CheckFile(tc.body)
			if format != tc.format || !errors.Is(err, tc.err) {
				t.Fatalf("CheckFile = %q, %v; want %q, %v", format, err, tc.format, tc.err)
			}
		})
	}
}

func TestCheckFileTableDirectory(t *testing.T) {
	woff := func(edit func([]byte)) []byte { b := fakeFont("wOFF", 600); edit(b); return b }
	woff2 := func(edit func([]byte)) []byte { b := fakeFont("wOF2", 600); edit(b); return b }
	for name, tc := range map[string]struct {
		body []byte
		ok   bool
	}{
		"woff":                           {fakeFont("wOFF", 600), true},
		"woff2":                          {fakeFont("wOF2", 600), true},
		"woff directory past the end":    {woff(func(b []byte) { binary.BigEndian.PutUint16(b[12:], 40) }), false},
		"woff table past the end":        {woff(func(b []byte) { binary.BigEndian.PutUint32(b[44+4:], 598) }), false},
		"woff table inside the header":   {woff(func(b []byte) { binary.BigEndian.PutUint32(b[44+4:], 8) }), false},
		"woff table larger than it says": {woff(func(b []byte) { binary.BigEndian.PutUint32(b[44+8:], 8) }), false},
		"woff2 directory past the end":   {woff2(func(b []byte) { binary.BigEndian.PutUint16(b[12:], 400) }), false},
		"woff2 data past the end":        {woff2(func(b []byte) { binary.BigEndian.PutUint32(b[20:], 600) }), false},
		"woff2 padded length":            {woff2(func(b []byte) { b[48+1] = 0x80 }), false},
		"woff2 glyf without its length": {woff2(func(b []byte) {
			b[48] = 10
			b[49] = 0x10
			b[50] = 0xff
			b[51] = 0xff
			b[52] = 0xff
			b[53] = 0xff
			b[54] = 0xff
		}), false},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := CheckFile(tc.body)
			if (err == nil) != tc.ok {
				t.Fatalf("CheckFile = %v, want ok=%v", err, tc.ok)
			}
		})
	}
}

func TestHandles(t *testing.T) {
	for name, want := range map[string]string{
		"Brand Sans":        "custom_brand_sans",
		"  Café Display 2 ": "custom_cafe_display_2",
		"ACME—Mono":         "custom_acme_mono",
	} {
		if got, ok := StoreHandle(name); !ok || got != want {
			t.Errorf("StoreHandle(%q) = %q, %v; want %q", name, got, ok, want)
		}
	}
	if _, ok := StoreHandle("字体"); ok {
		t.Error("a name with no ASCII letters must not make a handle")
	}
	if PlatformHandle("playfair-display") != "playfair_display" || !ValidPlatformHandle("playfair_display") || ValidPlatformHandle("custom_x") {
		t.Error("platform handles")
	}
}
