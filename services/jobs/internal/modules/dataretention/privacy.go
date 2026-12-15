package dataretention

import (
	"strings"

	"github.com/google/uuid"
)

// PrivacySubject is resolved by the trusted request processor. A customer ID
// is meaningful only with the Woo source that confirmed it.
type PrivacySubject struct {
	Email    string
	Source   uuid.UUID
	Customer int64
}

func privacyEmail(s string) string { return strings.ToLower(strings.TrimSpace(s)) }
