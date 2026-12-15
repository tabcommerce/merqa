package integrations

import (
	"context"
	"github.com/google/uuid"
	"slices"
	"strings"
)

// WooPair renders the key at issuance or rotation, while the secret is available.
func (c Created) WooPair() (string, string) {
	suffix, ok := strings.CutPrefix(c.Token, "mq_api_")
	if !ok || suffix == "" {
		return "", ""
	}
	return "ck_" + c.Credential.ID.String(), "cs_" + suffix
}
func (s *Service) BeginWoo(ctx context.Context, key, secret, scope, operation string) (Admission, error) {
	id, ok := strings.CutPrefix(key, "ck_")
	suffix, valid := strings.CutPrefix(secret, "cs_")
	if !ok || !valid || len(id) != 36 {
		return Admission{}, ErrUnauthorized
	}
	a, err := s.Begin(ctx, "mq_api_"+suffix, "", operation, uuid.New())
	if err != nil {
		return Admission{}, err
	}
	if a.ID.String() != id {
		s.Finish(ctx, a, 401)
		return Admission{}, ErrUnauthorized
	}
	if !slices.Contains(a.Scopes, scope) {
		s.Finish(ctx, a, 403)
		return Admission{}, ErrScope
	}
	return a, nil
}
