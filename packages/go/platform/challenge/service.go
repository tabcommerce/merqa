// Package challenge issues scoped, signed proof-of-work challenges.
package challenge

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	TTL     = 2 * time.Minute
	MinBits = 12
	MaxBits = 24
)

var ErrInvalid = errors.New("invalid challenge proof")

// Scope is chosen by the server. Platform actions have no store or host.
type Scope struct {
	Store  uuid.UUID `json:"s"`
	Host   string    `json:"h"`
	Action string    `json:"a"`
}

type claims struct {
	Scope
	Nonce uuid.UUID `json:"n"`
	Until int64     `json:"e"`
	Bits  int       `json:"b"`
}

type Challenge struct {
	Token     string `json:"token"`
	Bits      int    `json:"bits"`
	ExpiresAt int64  `json:"expires_at"`
}

type Proof struct {
	Token   string `json:"token"`
	Counter uint32 `json:"counter"`
}

// Consume atomically records an unused nonce and returns false on a replay.
// Its storage must expire records only after the proof's deadline.
type Consume func(context.Context, uuid.UUID, time.Time) (bool, error)

type Service struct {
	validScope func(Scope) bool
	key        []byte
	now        func() time.Time
	consume    Consume
}

func New(secret []byte, purpose string, validScope func(Scope) bool, now func() time.Time, consume Consume) (*Service, error) {
	if len(secret) < 32 || purpose == "" || validScope == nil || now == nil || consume == nil {
		return nil, errors.New("challenge requires a signing key, clock and replay storage")
	}
	key := hmac.New(sha256.New, secret)
	key.Write([]byte(purpose))
	return &Service{validScope: validScope, key: key.Sum(nil), now: now, consume: consume}, nil
}

// Issue chooses no challenge state in storage. The requested difficulty is a
// server-side decision and is covered by the same MAC as the nonce and scope.
func (s *Service) Issue(scope Scope, bits int) (Challenge, error) {
	if !s.validScope(scope) || bits < MinBits || bits > MaxBits {
		return Challenge{}, ErrInvalid
	}
	nonce, err := uuid.NewRandom()
	if err != nil {
		return Challenge{}, err
	}
	until := s.now().Add(TTL).Unix()
	payload, err := json.Marshal(claims{Scope: scope, Nonce: nonce, Until: until, Bits: bits})
	if err != nil {
		return Challenge{}, err
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	sig := base64.RawURLEncoding.EncodeToString(s.sign(encoded))
	return Challenge{Token: encoded + "." + sig, Bits: bits, ExpiresAt: until}, nil
}

func (s *Service) Verify(ctx context.Context, scope Scope, proof Proof, minimum int) error {
	if !s.validScope(scope) || len(proof.Token) > 1024 || minimum < MinBits || minimum > MaxBits {
		return ErrInvalid
	}
	payload, sig, ok := strings.Cut(proof.Token, ".")
	if !ok {
		return ErrInvalid
	}
	tag, err := base64.RawURLEncoding.Strict().DecodeString(sig)
	if err != nil || !hmac.Equal(tag, s.sign(payload)) {
		return ErrInvalid
	}
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(payload)
	if err != nil {
		return ErrInvalid
	}
	var data claims
	if json.Unmarshal(decoded, &data) != nil || data.Scope != scope || data.Bits < minimum || data.Bits > MaxBits ||
		data.Nonce == uuid.Nil || data.Until <= s.now().Unix() {
		return ErrInvalid
	}
	digest := sha256.Sum256([]byte(proof.Token + ":" + strconv.FormatUint(uint64(proof.Counter), 10)))
	if !leadingZeroBits(digest, data.Bits) {
		return ErrInvalid
	}
	accepted, err := s.consume(ctx, data.Nonce, time.Unix(data.Until, 0))
	if err != nil {
		return err
	}
	if !accepted {
		return ErrInvalid
	}
	return nil
}

func (s *Service) sign(payload string) []byte {
	mac := hmac.New(sha256.New, s.key)
	mac.Write([]byte(payload))
	return mac.Sum(nil)
}

func leadingZeroBits(digest [sha256.Size]byte, bits int) bool {
	whole := bits / 8
	for _, value := range digest[:whole] {
		if value != 0 {
			return false
		}
	}
	return digest[whole]>>(8-bits%8) == 0
}

// ParseProof reads the token and decimal uint32 used by the browser worker.
func ParseProof(header string) (Proof, error) {
	token, raw, ok := strings.Cut(header, ":")
	counter, err := strconv.ParseUint(raw, 10, 32)
	if !ok || token == "" || len(token) > 1024 || err != nil {
		return Proof{}, ErrInvalid
	}
	return Proof{Token: token, Counter: uint32(counter)}, nil
}
