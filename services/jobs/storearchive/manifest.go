package storearchive

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"tabcommerce.io/jobs/internal/modules/storeexit"
	"tabcommerce.io/platform/schemaversion"
)

type archiveHeader struct {
	Format        string `json:"format"`
	FormatVersion int    `json:"format_version"`
	Store         string `json:"store_id"`
	Shop          string `json:"shop"`
	Job           string `json:"job"`
	EngineVersion string `json:"engine_version"`
	EngineImage   string `json:"engine_image"`
	SchemaVersion int    `json:"schema_version"`
	Snapshot      string `json:"snapshot_at"`
	Sealing       struct {
		Fingerprints map[string]string `json:"fingerprints"`
		Fields       json.RawMessage   `json:"fields"`
	} `json:"sealing"`
	Media   json.RawMessage   `json:"media"`
	Digests map[string]string `json:"sha256"`
}

func headerBytes(raw, key []byte) ([]byte, error) {
	type volume struct{ Name, SHA256 string }
	type member struct{ Parts []volume }
	var profile struct {
		Format            string
		FormatVersion     int    `json:"format_version"`
		Store             string `json:"store_id"`
		Shop, Job         string
		EngineVersion     string `json:"engine_version"`
		EngineImage       string `json:"engine_image"`
		SchemaVersion     int    `json:"schema_version"`
		Snapshot          string `json:"snapshot_at"`
		Sealing           map[string]string
		Fields            json.RawMessage `json:"sealed_fields"`
		Media             json.RawMessage
		Members, Instance []member
	}
	if err := json.Unmarshal(raw, &profile); err != nil {
		return nil, err
	}
	if profile.Format != "merqa/store-export" || profile.FormatVersion != FormatVersion || profile.SchemaVersion != schemaversion.Head {
		return nil, ErrCorrupt
	}
	var media []storeexit.MediaFile
	if err := json.Unmarshal(profile.Media, &media); err != nil {
		return nil, err
	}
	sums := map[string]string{"bundle.json": fmt.Sprintf("%x", sha256.Sum256(raw)), "manifest.mac": fmt.Sprintf("%x", sha256.Sum256(signature(key, raw)))}
	for _, m := range append(profile.Members, profile.Instance...) {
		for _, p := range m.Parts {
			sums[memberPath(p.Name)] = p.SHA256
		}
	}
	for _, m := range media {
		sums[m.ArchivePath()] = m.SHA256
	}
	h := archiveHeader{Format: profile.Format, FormatVersion: profile.FormatVersion, Store: profile.Store, Shop: profile.Shop, Job: profile.Job, EngineVersion: profile.EngineVersion, EngineImage: profile.EngineImage, SchemaVersion: profile.SchemaVersion, Snapshot: profile.Snapshot, Media: profile.Media, Digests: sums}
	h.Sealing.Fingerprints = profile.Sealing
	h.Sealing.Fields = profile.Fields
	return json.Marshal(h)
}
