package themedev

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
)

type PublicationRequest struct {
	OperationID              uuid.UUID  `json:"operation_id"`
	RevisionID               uuid.UUID  `json:"revision_id"`
	ExpectedMainThemeID      *uuid.UUID `json:"expected_main_theme_id" nullable:"true"`
	ExpectedMainRevisionID   *uuid.UUID `json:"expected_main_revision_id" nullable:"true"`
	ExpectedSourceRevisionID *uuid.UUID `json:"expected_source_revision_id" nullable:"true"`
	AcknowledgeSourceDrift   bool       `json:"acknowledge_source_drift"`
}
type PublicationState struct {
	Candidate                               uuid.UUID
	Current                                 bool
	MainTheme, MainRevision, SourceRevision *uuid.UUID
	SourceDrift                             bool
}

var ErrPublicationChanged = errors.New("publication review is stale or incomplete")

func samePublicationID(a, b *uuid.UUID) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}
func ValidatePublication(s PublicationState, r PublicationRequest) error {
	if r.OperationID == uuid.Nil || r.RevisionID == uuid.Nil || !s.Current || s.Candidate != r.RevisionID || !samePublicationID(s.MainTheme, r.ExpectedMainThemeID) || !samePublicationID(s.MainRevision, r.ExpectedMainRevisionID) || !samePublicationID(s.SourceRevision, r.ExpectedSourceRevisionID) || s.SourceDrift && !r.AcknowledgeSourceDrift {
		return ErrPublicationChanged
	}
	return nil
}

func PublicationHash(theme uuid.UUID, req PublicationRequest) []byte {
	raw, _ := json.Marshal(struct {
		Theme   uuid.UUID
		Request PublicationRequest
	}{theme, req})
	sum := sha256.Sum256(raw)
	return sum[:]
}
