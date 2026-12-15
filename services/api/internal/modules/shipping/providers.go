package shipping

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/sealedbox"
	labels "tabcommerce.io/platform/shippinglabels"
	"tabcommerce.io/platform/shippinglabels/sendcloud"
	"tabcommerce.io/platform/shippinglabels/shippo"
)

type LabelService struct {
	db       *pgxpool.Pool
	q        *sqlc.Queries
	keys     *sealedbox.PrivateKey
	adapters map[string]labels.Provider
}

func NewLabelService(db *pgxpool.Pool, keys *sealedbox.PrivateKey) *LabelService {
	return &LabelService{db: db, q: sqlc.New(db), keys: keys, adapters: map[string]labels.Provider{"shippo": shippo.New(), "sendcloud": sendcloud.New()}}
}

type ProviderCredentials struct {
	APIKey string `json:"api_key" maxLength:"256"`
}

type ProviderConnection struct {
	Provider      string     `json:"provider" enum:"shippo,sendcloud"`
	Connected     bool       `json:"connected"`
	Mode          *string    `json:"mode" enum:"test,live"`
	VerifiedAt    *time.Time `json:"verified_at"`
	ServicePoints bool       `json:"service_points"`
}

func labelProblem(status int, code, message string) error {
	return &labels.Problem{Status: status, Code: code, Message: message}
}

func (s *LabelService) Connections(ctx context.Context) ([]ProviderConnection, error) {
	rows, err := s.q.ListLabelConnections(ctx)
	if err != nil {
		return nil, err
	}
	conn := ProviderConnection{Provider: "shippo"}
	for _, r := range rows {
		if r.Provider != conn.Provider {
			continue
		}
		var settings struct{ Mode string }
		if err = json.Unmarshal(r.Settings, &settings); err != nil {
			return nil, err
		}
		conn.Connected = true
		conn.Mode = &settings.Mode
		conn.VerifiedAt = &r.VerifiedAt
	}
	return []ProviderConnection{conn}, nil
}

// Sendcloud credentials can still be removed after outstanding operations finish.
// The adapter is retained only for managing existing labels.
func (s *LabelService) Configure(ctx context.Context, id string, in *ProviderCredentials) (ProviderConnection, error) {
	p := s.adapters[id]
	if p == nil || (in != nil && id != "shippo") {
		return ProviderConnection{}, labelProblem(422, "invalid_provider", "Unknown shipping provider")
	}
	var saved sqlc.ConnectLabelProviderParams
	if in != nil {
		key, mode := in.APIKey, "live"
		if strings.HasPrefix(key, "shippo_test_") {
			mode = "test"
		}
		if problem := p.ValidateKey(ctx, mode, key); problem != nil {
			return ProviderConnection{}, problem
		}
		raw, _ := json.Marshal(labels.Credential{Provider: id, Mode: mode, Key: key})
		box, err := s.keys.Public().Seal(raw)
		if err != nil {
			return ProviderConnection{}, err
		}
		settings, _ := json.Marshal(map[string]string{"mode": mode})
		saved = sqlc.ConnectLabelProviderParams{Provider: id, SealedCredentials: box, SealingKeyID: hex.EncodeToString(s.keys.Public().KeyID()), Settings: settings}
	}
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		if err := q.LockLabelProvider(ctx, id); err != nil {
			return err
		}
		var n int64
		var err error
		if in == nil {
			n, err = q.DisconnectLabelProvider(ctx, id)
		} else {
			n, err = q.ConnectLabelProvider(ctx, saved)
		}
		if err == nil && n == 0 {
			return labelProblem(409, "connection_in_use", "Resolve outstanding shipping labels before changing the connection")
		}
		return err
	})
	if err != nil {
		return ProviderConnection{}, err
	}
	if in == nil {
		return ProviderConnection{Provider: id}, nil
	}
	list, err := s.Connections(ctx)
	for _, v := range list {
		if v.Provider == id {
			return v, nil
		}
	}
	return ProviderConnection{}, err
}

func (s *LabelService) credential(ctx context.Context, id string) (labels.Credential, time.Time, error) {
	row, err := s.q.GetLabelCredential(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		err = labelProblem(409, "not_configured", "Connect the shipping provider in Settings")
	}
	if err != nil {
		return labels.Credential{}, time.Time{}, err
	}
	c, err := labels.OpenCredential(s.keys, id, row.SealedCredentials)
	return c, row.VerifiedAt, err
}
