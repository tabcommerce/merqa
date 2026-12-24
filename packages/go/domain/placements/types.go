// Package placements binds merchant-selected app files to themes and hosted checkout.
package placements

import (
	"encoding/json"
	"errors"

	"github.com/google/uuid"
)

var (
	ErrOwner    = errors.New("active owner required")
	ErrInvalid  = errors.New("invalid or unavailable app placement")
	ErrConflict = errors.New("placement revision, retry key or rollback conflict")
	ErrNotFound = errors.New("theme not found")
)

type AppPlacement struct {
	ID             string         `json:"id" minLength:"1" maxLength:"64"`
	InstallationID uuid.UUID      `json:"installation_id"`
	Path           string         `json:"path" maxLength:"140"`
	Target         string         `json:"target" enum:"theme.block,theme.embed,checkout.summary,checkout.shipping,checkout.thank_you"`
	Template       string         `json:"template,omitempty" maxLength:"128"`
	Section        string         `json:"section,omitempty" maxLength:"64"`
	Index          int            `json:"index,omitempty" minimum:"0"`
	Position       string         `json:"position,omitempty" enum:"head,body_end"`
	Settings       map[string]any `json:"settings,omitempty"`
	Disabled       bool           `json:"disabled,omitempty"`
}

type PlacementCommand struct {
	ExpectedRevision int64          `json:"expected_revision" minimum:"0"`
	IdempotencyKey   string         `json:"idempotency_key" pattern:"^[!-~]{1,128}$"`
	Action           string         `json:"action" enum:"save,publish,rollback"`
	Draft            []AppPlacement `json:"draft,omitempty" maxItems:"32" nullable:"false"`
}

type PlacementState struct {
	Revision    int64          `json:"revision"`
	Draft       []AppPlacement `json:"draft" nullable:"false"`
	Published   []AppPlacement `json:"published" nullable:"false"`
	CanRollback bool           `json:"can_rollback"`
}

type PlacementPreview struct {
	Draft    []AppPlacement `json:"draft,omitempty" maxItems:"32" nullable:"false"`
	Target   string         `json:"target"`
	Template string         `json:"template,omitempty"`
}

type PlacementPreviewItem struct {
	AppPlacement AppPlacement `json:"placement"`
	Text         string       `json:"text,omitempty"`
}

type PlacementExtension struct {
	InstallationID uuid.UUID       `json:"installation_id"`
	Sequence       int64           `json:"sequence"`
	Version        string          `json:"version"`
	Path           string          `json:"path"`
	Targets        []string        `json:"targets" nullable:"false"`
	Schema         json.RawMessage `json:"schema,omitempty"`
}
