// Package exportzip checks whole-store exports without database access.
// Verification accepts earlier wire versions for offline custody. Only the
// matching engine and schema can restore their business records.
package exportzip

import (
	"archive/zip"
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"time"

	"github.com/google/uuid"
)

const Version = 2
const MaxSchema = 86

var ErrCorrupt = errors.New("invalid archive or sealing key")

type Metadata struct {
	Format   string `json:"format"`
	Version  int    `json:"format_version"`
	Store    string `json:"store_id"`
	Shop     string `json:"shop"`
	Job      string `json:"job"`
	Engine   string `json:"engine_version"`
	Image    string `json:"engine_image"`
	Schema   int    `json:"schema_version"`
	Snapshot string `json:"snapshot_at"`
}

type header struct {
	Metadata
	Sealing struct {
		Fingerprints map[string]string `json:"fingerprints"`
		Fields       json.RawMessage   `json:"fields"`
	} `json:"sealing"`
	Media   json.RawMessage   `json:"media"`
	Digests map[string]string `json:"sha256"`
}

type member struct {
	Name  string
	Parts []struct {
		Name, SHA256 string
		Bytes        int64
	}
}

type profile struct {
	Metadata
	Sealing           map[string]string
	Fields            json.RawMessage `json:"sealed_fields"`
	Media             json.RawMessage
	Members, Instance []member
}

func MemberPath(part string) string {
	if strings.HasPrefix(part, "reviews.zip.part-") || strings.HasPrefix(part, "saved-themes.zip.part-") {
		return "media/" + part
	}
	return part
}

func signature(key, raw []byte, version int) []byte {
	mac := hmac.New(sha256.New, key)
	fmt.Fprintf(mac, "merqa/store-export/v%d\x00", version)
	mac.Write(raw)
	return mac.Sum(nil)
}

func digest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

// Header constructs both control entries for a new export.
func Header(raw, key []byte) (head, mac []byte, err error) {
	mac = signature(key, raw, Version)
	p, head, err := describe(raw, mac, nil)
	if err != nil || p.Version != Version || p.Schema != MaxSchema || len(key) == 0 {
		return nil, nil, ErrCorrupt
	}
	return head, mac, nil
}

// Sink receives verified parts for a private staging directory. For media,
// index is the zero-based library position. For other members it is -1.
// Discard all staged content if Verify returns an error.
type Sink func(name string, index int, body []byte) error

type visitor func(name, sum string, size int64, index int) error

func describe(raw, mac []byte, visit visitor) (profile, []byte, error) {
	var p profile
	invalid := func() (profile, []byte, error) { return profile{}, nil, ErrCorrupt }
	if json.Unmarshal(raw, &p) != nil || p.Format != "merqa/store-export" || p.Engine == "" || len(p.Members) == 0 || len(p.Instance) == 0 {
		return invalid()
	}
	switch p.Version {
	case 1:
		if p.Schema < 1 || p.Schema > 73 {
			return invalid()
		}
	case Version:
		if p.Schema < 83 || p.Schema > MaxSchema {
			return invalid()
		}
	default:
		return invalid()
	}
	if _, err := time.Parse(time.RFC3339Nano, p.Snapshot); err != nil {
		return invalid()
	}
	id, err := uuid.Parse(p.Store)
	if err != nil || id == uuid.Nil || id.String() != p.Store {
		return invalid()
	}
	var media []MediaFile
	if json.Unmarshal(p.Media, &media) != nil {
		return invalid()
	}
	h := header{Metadata: p.Metadata, Media: p.Media, Digests: map[string]string{"bundle.json": digest(raw), "manifest.mac": digest(mac)}}
	h.Sealing.Fingerprints = p.Sealing
	h.Sealing.Fields = p.Fields
	add := func(name, sum string, size int64, index int) error {
		if _, dup := h.Digests[name]; dup || !fs.ValidPath(name) || strings.ContainsAny(name, "\\\x00") {
			return ErrCorrupt
		}
		h.Digests[name] = sum
		if visit != nil {
			return visit(name, sum, size, index)
		}
		return nil
	}
	for _, m := range append(p.Members, p.Instance...) {
		for i, part := range m.Parts {
			if part.Name != fmt.Sprintf("%s.part-%06d", m.Name, i+1) || strings.ContainsAny(part.Name, "/:") || part.Bytes < 0 || part.Bytes > 8<<20 {
				return invalid()
			}
			if err := add(MemberPath(part.Name), part.SHA256, part.Bytes, -1); err != nil {
				return profile{}, nil, err
			}
		}
	}
	for i, m := range media {
		if !m.Valid(id) {
			return invalid()
		}
		if err := add(m.ArchivePath(), m.SHA256, m.Size, i); err != nil {
			return profile{}, nil, err
		}
	}
	b, err := json.Marshal(h)
	return p, b, err
}

// Verify authenticates the source version and checks the exact ZIP inventory,
// sizes and contents. Callers must also match the returned source metadata
// against the job they requested. A nil sink streams files to a digest only.
func Verify(z *zip.Reader, key []byte, sink Sink) (Metadata, []byte, error) {
	invalid := func() (Metadata, []byte, error) { return Metadata{}, nil, ErrCorrupt }
	if len(key) == 0 {
		return invalid()
	}
	files := make(map[string]*zip.File, len(z.File))
	for _, f := range z.File {
		if files[f.Name] != nil || f.Method != zip.Store || !f.Mode().IsRegular() || f.CompressedSize64 != f.UncompressedSize64 {
			return invalid()
		}
		files[f.Name] = f
	}
	read := func(name string, limit int64) []byte {
		f := files[name]
		if f == nil || f.UncompressedSize64 > uint64(limit) {
			return nil
		}
		delete(files, name)
		r, err := f.Open()
		if err != nil {
			return nil
		}
		defer r.Close()
		b, err := io.ReadAll(io.LimitReader(r, limit+1))
		if err != nil || uint64(len(b)) != f.UncompressedSize64 {
			return nil
		}
		return b
	}
	raw := read("bundle.json", 4<<20)
	mac := read("manifest.mac", sha256.Size)
	head := read("manifest.json", 8<<20)
	var source Metadata
	if json.Unmarshal(raw, &source) != nil || (source.Version != 1 && source.Version != Version) || !hmac.Equal(mac, signature(key, raw, source.Version)) {
		return invalid()
	}
	p, want, err := describe(raw, mac, func(name, sum string, size int64, index int) error {
		f := files[name]
		if f == nil || f.UncompressedSize64 != uint64(size) {
			return ErrCorrupt
		}
		if sink != nil {
			body := read(name, size)
			if body == nil || digest(body) != sum {
				return ErrCorrupt
			}
			return sink(name, index, body)
		}
		delete(files, name)
		r, err := f.Open()
		if err != nil {
			return ErrCorrupt
		}
		defer r.Close()
		h := sha256.New()
		n, err := io.Copy(h, io.LimitReader(r, size+1))
		if err != nil || n != size || fmt.Sprintf("%x", h.Sum(nil)) != sum {
			return ErrCorrupt
		}
		return nil
	})
	if err != nil {
		return Metadata{}, nil, err
	}
	if len(files) != 0 || !bytes.Equal(head, want) {
		return invalid()
	}
	return p.Metadata, raw, nil
}
