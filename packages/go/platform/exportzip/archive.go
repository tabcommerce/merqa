// Package exportzip checks whole-store exports without database access.
// Verification accepts earlier wire versions for offline custody. Only the
// matching engine and schema can restore their business records.
package exportzip

import (
	"archive/zip"
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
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
const MaxSchema = 93

var ErrManifestTooLarge = errors.New("exit manifest too large")
var ErrCorrupt = errors.New("invalid archive or sealing key")

type Metadata struct {
	MoveChallenge string `json:"move_challenge,omitempty"`
	Format        string `json:"format"`
	Version       int    `json:"format_version"`
	Store         string `json:"store_id"`
	Shop          string `json:"shop"`
	Job           string `json:"job"`
	Engine        string `json:"engine_version"`
	Image         string `json:"engine_image"`
	Schema        int    `json:"schema_version"`
	Snapshot      string `json:"snapshot_at"`
}

type header struct {
	Index *Index `json:"index,omitempty"`
	Metadata
	Sealing struct {
		Fingerprints map[string]string `json:"fingerprints"`
		Fields       json.RawMessage   `json:"fields"`
	} `json:"sealing"`
	Media   json.RawMessage   `json:"media"`
	Digests map[string]string `json:"sha256"`
}

type member struct {
	Part
	Parts []Part
}

type profile struct {
	Index     *Index
	PartBytes int64 `json:"part_bytes"`
	Metadata
	Sealing           map[string]string
	Fields            json.RawMessage `json:"sealed_fields"`
	Media             json.RawMessage
	Members, Instance []member
}

func ValidDigest(value string) bool {
	b, err := hex.DecodeString(value)
	return err == nil && len(b) == sha256.Size && hex.EncodeToString(b) == value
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
	var source Metadata
	if len(raw) > 4<<20 || json.Unmarshal(raw, &source) != nil || (source.Version != Version && source.Version != IndexedVersion) {
		return nil, nil, ErrCorrupt
	}
	mac = signature(key, raw, source.Version)
	p, head, err := describe(raw, mac, nil)
	if err != nil || p.Schema != MaxSchema || len(key) == 0 {
		return nil, nil, ErrCorrupt
	}
	if len(head) > 8<<20 {
		return nil, nil, ErrManifestTooLarge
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
	if p.MoveChallenge != "" && (p.Version == 1 || !ValidDigest(p.MoveChallenge)) {
		return invalid()
	}
	switch p.Version {
	case 1:
		if p.Schema < 1 || p.Schema > 73 {
			return invalid()
		}
	case IndexedVersion:
		if p.Schema < 92 || p.Schema > MaxSchema || p.Index == nil || !p.Index.Valid() || p.PartBytes < 1 || p.PartBytes > 8<<20 || p.Job == "" {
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
	if p.Version != IndexedVersion && (p.Index != nil || json.Unmarshal(p.Media, &media) != nil) {
		return invalid()
	}
	h := header{Metadata: p.Metadata, Media: p.Media, Digests: map[string]string{"bundle.json": digest(raw), "manifest.mac": digest(mac)}}
	h.Sealing.Fingerprints = p.Sealing
	h.Sealing.Fields = p.Fields
	if p.Version == IndexedVersion {
		if len(p.Media) != 0 && string(p.Media) != "null" {
			return invalid()
		}
		for _, m := range append(p.Members, p.Instance...) {
			if m.Parts != nil || m.Bytes <= 0 || !fs.ValidPath(m.Name) || strings.ContainsAny(m.Name, "/:\\\x00") {
				return invalid()
			}
		}
		h.Index = p.Index
		b, err := json.Marshal(h)
		return p, b, err
	}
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
	return verify(z, key, sink, nil)
}

// VerifyStream copies entries into private staging while hashing. No staged
// bytes can be trusted or published unless the entire verification succeeds.
func VerifyStream(z *zip.Reader, key []byte, sink func(name string, index int, body io.Reader) error) (Metadata, []byte, error) {
	return verify(z, key, nil, sink)
}

func verify(z *zip.Reader, key []byte, verified Sink, sink func(name string, index int, body io.Reader) error) (Metadata, []byte, error) {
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
	if json.Unmarshal(raw, &source) != nil || (source.Version != 1 && source.Version != Version && source.Version != IndexedVersion) || !hmac.Equal(mac, signature(key, raw, source.Version)) {
		return invalid()
	}
	visit := func(name, sum string, size int64, index int) error {
		f := files[name]
		if f == nil || f.UncompressedSize64 != uint64(size) {
			return ErrCorrupt
		}
		if verified != nil {
			body := read(name, size)
			if body == nil || digest(body) != sum {
				return ErrCorrupt
			}
			return verified(name, index, body)
		}
		delete(files, name)
		r, err := f.Open()
		if err != nil {
			return ErrCorrupt
		}
		defer r.Close()
		h := sha256.New()
		body := &io.LimitedReader{R: r, N: size + 1}
		if sink != nil {
			err = sink(name, index, io.TeeReader(body, h))
		} else {
			_, err = io.Copy(h, body)
		}
		if err != nil {
			if sink != nil && !errors.Is(err, zip.ErrChecksum) && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, zip.ErrFormat) {
				return err
			}
			return ErrCorrupt
		}
		n := size + 1 - body.N
		if n != size || fmt.Sprintf("%x", h.Sum(nil)) != sum {
			return ErrCorrupt
		}
		return nil
	}
	p, want, err := describe(raw, mac, visit)
	if err != nil {
		return Metadata{}, nil, err
	}
	if p.Version == IndexedVersion {
		err = p.verifyIndex(func(name, expected string) ([]byte, error) {
			body := read(name, PageBytes)
			if body == nil || digest(body) != expected {
				return nil, ErrCorrupt
			}
			if verified != nil {
				if err := verified(name, -1, body); err != nil {
					return nil, err
				}
			}
			if sink != nil {
				if err := sink(name, -1, bytes.NewReader(body)); err != nil {
					return nil, err
				}
			}
			return body, nil
		}, visit)
		if err != nil {
			return Metadata{}, nil, err
		}
	}
	if len(files) != 0 || !bytes.Equal(head, want) {
		return invalid()
	}
	return p.Metadata, raw, nil
}

func (p profile) verifyIndex(get func(string, string) ([]byte, error), visit visitor) error {
	id, err := uuid.Parse(p.Store)
	if err != nil {
		return ErrCorrupt
	}
	members := append(p.Members, p.Instance...)
	next, ordinal := 0, 0
	var offset int64
	err = p.Index.Walk(get, func(f Part) error {
		if next >= len(members) {
			return ErrCorrupt
		}
		m := members[next]
		if f.Name != fmt.Sprintf("%s.part-%06d", m.Name, ordinal+1) || f.Bytes != min(p.PartBytes, m.Bytes-offset) {
			return ErrCorrupt
		}
		ordinal++
		offset += f.Bytes
		if offset == m.Bytes {
			next++
			ordinal = 0
			offset = 0
		}
		return visit(MemberPath(f.Name), f.SHA256, f.Bytes, -1)
	}, func(n int, m MediaFile) error {
		if !m.Valid(id) {
			return ErrCorrupt
		}
		return visit(m.ArchivePath(), m.SHA256, m.Size, n)
	})
	if err != nil {
		return err
	}
	if next != len(members) {
		return ErrCorrupt
	}
	return nil
}
