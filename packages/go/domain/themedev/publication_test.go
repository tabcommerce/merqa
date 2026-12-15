package themedev

import (
	"github.com/google/uuid"
	"testing"
)

func TestPublicationGuardRejectsChangedReview(t *testing.T) {
	candidate, main, rev, source := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	state := PublicationState{Candidate: candidate, Current: true, MainTheme: &main, MainRevision: &rev, SourceRevision: &source}
	req := PublicationRequest{OperationID: uuid.New(), RevisionID: candidate, ExpectedMainThemeID: &main, ExpectedMainRevisionID: &rev, ExpectedSourceRevisionID: &source}
	if err := ValidatePublication(state, req); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*PublicationState){func(s *PublicationState) { s.Current = false }, func(s *PublicationState) { s.Candidate = uuid.New() }, func(s *PublicationState) { s.MainTheme = nil }, func(s *PublicationState) { s.MainRevision = nil }, func(s *PublicationState) { s.SourceRevision = nil }, func(s *PublicationState) { s.SourceDrift = true }} {
		altered := state
		change(&altered)
		if ValidatePublication(altered, req) == nil {
			t.Fatalf("changed review accepted %+v", altered)
		}
	}
	state.SourceDrift = true
	req.AcknowledgeSourceDrift = true
	if e := ValidatePublication(state, req); e != nil {
		t.Fatal(e)
	}
}
