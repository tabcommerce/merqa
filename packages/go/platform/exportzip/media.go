package exportzip

import (
	"encoding/hex"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/google/uuid"
)

// Size limits are part of the wire format, independent of live storage.
const (
	MaxSupportBytes  = 5 << 20
	MaxDownloadBytes = 32 << 20
)

// MediaFile describes one immutable native library object in the same SQL
// snapshot as commerce.media_files. Aliases may reference the same object.
type MediaFile struct {
	Key    string `json:"key"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	MIME   string `json:"mime"`
}

func (m MediaFile) Valid(id uuid.UUID) bool {
	sum, err := hex.DecodeString(m.SHA256)
	parts := strings.Split(m.Key, "/")
	if err != nil || len(sum) != 32 || hex.EncodeToString(sum) != m.SHA256 {
		return false
	}
	if len(parts) == 3 && parts[0] == "support" {
		file, err := uuid.Parse(parts[2])
		return err == nil && file != uuid.Nil && file.String() == parts[2] && parts[1] == id.String() && m.Size > 0 && m.Size <= MaxSupportBytes
	}
	if len(parts) == 3 && parts[0] == "downloads" {
		file, err := uuid.Parse(parts[1])
		return err == nil && file != uuid.Nil && parts[1] == file.String() && parts[2] == m.SHA256 && m.Size > 0 && m.Size <= MaxDownloadBytes && m.MIME == "application/octet-stream"
	}
	if len(parts) == 2 && parts[0] == "fonts" {
		return parts[1] == m.SHA256 && m.Size > 0 && m.Size <= 30<<20
	}
	if len(parts) == 5 && parts[0] == "stores" {
		_, e := uuid.Parse(parts[3])
		ext := path.Ext(parts[4])
		return parts[1] == id.String() && parts[2] == "uploads" && e == nil && strings.TrimSuffix(parts[4], ext) == m.SHA256 && slices.Contains([]string{".pdf", ".png", ".jpg", ".webp", ".gif", ".avif", ".mp4", ".webm"}, ext) && m.Size > 0 && m.Size <= 100<<20
	}
	return err == nil && len(sum) == 32 && m.Size > 0 && m.Size <= 20<<20 && len(parts) == 4 && parts[0] == "media" && parts[1] == id.String() && parts[2] == m.SHA256 && filepath.IsLocal(parts[3]) && path.Clean(m.Key) == m.Key && !strings.Contains(m.Key, "\\")
}
func (m MediaFile) ArchivePath() string {
	if strings.HasPrefix(m.Key, "downloads/") || strings.HasPrefix(m.Key, "support/") {
		return "private/" + m.Key
	}
	if strings.HasPrefix(m.Key, "media/") {
		return m.Key
	}
	return "media/" + m.Key
}
