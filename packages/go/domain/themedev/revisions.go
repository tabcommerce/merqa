package themedev

import "time"

// Revision is immutable server identity; local metadata never confers authority.
type Revision struct {
	ID              string    `json:"id"`
	ThemeID         string    `json:"theme_id"`
	Version         int64     `json:"theme_version"`
	ProtocolVersion int32     `json:"protocol_version"`
	Digest          string    `json:"digest"`
	Source          string    `json:"source"`
	ActorID         string    `json:"actor_id,omitempty"`
	PredecessorID   string    `json:"predecessor_id,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
}

type RevisionManifest struct {
	Revision Revision `json:"revision"`
	Files    []Entry  `json:"files"`
}
