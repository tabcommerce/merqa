package forms

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/mail"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/domain/storefront"
	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/storefront/internal/modules/sites"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
	"tabcommerce.io/storefront/internal/storeapi"
)

func (s *Service) Withdrawal(ctx context.Context, host, market, locale string, shopper storeapi.Shopper, confirm bool, in storeapi.WithdrawalInput) (storeapi.WithdrawalResult, error) {
	store, err := s.store(ctx, host)
	if err != nil {
		return storeapi.WithdrawalResult{}, err
	}
	if s.deps.Markets == nil {
		return storeapi.WithdrawalResult{}, sites.ErrUnknownHost
	}
	dir, err := s.deps.Markets(ctx, store)
	if err != nil {
		return storeapi.WithdrawalResult{}, err
	}
	if dir == nil {
		return storeapi.WithdrawalResult{}, sites.ErrUnknownHost
	}
	selection, ok := storefront.Find(dir, market, locale)
	if !ok || !selection.WithdrawalEnabled() {
		return storeapi.WithdrawalResult{}, sites.ErrUnknownHost
	}
	if len(s.deps.WithdrawalKey) == 0 || s.deps.DB == nil {
		return storeapi.WithdrawalResult{}, storeapi.Unavailable()
	}
	statement := storeapi.WithdrawalStatement{Name: strings.TrimSpace(in.Name), Email: strings.TrimSpace(in.Email), OrderReference: strings.TrimSpace(in.OrderReference), Part: strings.TrimSpace(in.Part)}
	address, err := mail.ParseAddress(statement.Email)
	if err != nil || address.Address != statement.Email || statement.Name == "" || statement.OrderReference == "" {
		return storeapi.WithdrawalResult{}, &storeapi.Error{Status: 422, Message: "Invalid withdrawal statement"}
	}
	raw, _ := json.Marshal(statement)
	payload, _ := json.Marshal([]string{"withdrawal-review-v1", store.String(), selection.Market.ID, selection.Locale, in.Key, string(raw)})
	intent := sha256.Sum256(payload)
	mac := hmac.New(sha256.New, s.deps.WithdrawalKey)
	mac.Write(payload)
	proof := hex.EncodeToString(mac.Sum(nil))
	out := storeapi.WithdrawalResult{Statement: statement}
	if !confirm {
		out.Confirmation = proof
		return out, nil
	}
	if !hmac.Equal([]byte(proof), []byte(in.Confirmation)) {
		return out, &storeapi.Error{Status: 422, Message: "Review this statement before confirming"}
	}
	if storeapi.ChallengeFrom(ctx) != storeapi.ChallengeVerified {
		return out, &storeapi.Error{Status: 403, Message: "Verification required"}
	}
	err = pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.LockWithdrawalIntake(ctx); err != nil {
			return err
		}
		previous, err := q.PriorWithdrawal(ctx, in.Key)
		if err == nil {
			if !bytes.Equal(previous.Intent, intent[:]) {
				return &storeapi.Error{Status: 409, Message: "Statement already submitted with different details"}
			}
			out.ReceivedAt = previous.ReceivedAt.UTC().Format(time.RFC3339Nano)
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		limited := &storeapi.Error{Status: 429, Message: "Too many withdrawal requests"}
		if !s.allow(shopper.IP, -1, time.Now()) {
			return limited
		}
		customer, merchant := uuid.New(), uuid.New()
		r, err := q.RecordWithdrawal(ctx, sqlc.RecordWithdrawalParams{RequestKey: in.Key, Intent: intent[:], Statement: raw, Locale: selection.Locale, Market: selection.Market.ID, Email: statement.Email, Reference: statement.OrderReference, CustomerEvent: customer, MerchantEvent: merchant})
		if errors.Is(err, pgx.ErrNoRows) {
			return limited
		}
		if err != nil {
			return err
		}
		out.ReceivedAt = r.ReceivedAt.UTC().Format(time.RFC3339Nano)
		resource := map[string]string{"kind": "withdrawal", "id": strconv.FormatInt(r.ID, 10)}
		if r.OrderID.Valid {
			resource["parent_id"] = strconv.FormatInt(r.OrderID.Int64, 10)
			if err := q.InsertOrderEvent(ctx, sqlc.InsertOrderEventParams{OrderID: r.OrderID.Int64, Body: "Withdrawal statement received.", EventKey: "withdrawal:" + resource["id"], Kind: "withdrawal_received"}); err != nil {
				return err
			}
		}
		entries := make([]eventbus.Entry, 0, 2)
		for template, id := range map[string]uuid.UUID{"customer_withdrawal": customer, "merchant_withdrawal": merchant} {
			body, _ := json.Marshal(map[string]any{"version": 1, "id": id, "store_id": store, "time": r.ReceivedAt, "type": "email.requested", "origin": platformevents.OriginPlatform, "resource": resource, "changes": map[string]string{"template": template}})
			entries = append(entries, eventbus.Entry{ID: id.String(), Body: body})
		}
		if err := eventbus.PublishMessagesTx(ctx, tx, eventbus.Topic, slog.Default(), entries...); err != nil {
			return err
		}
		return platformevents.Publish(ctx, tx, "withdrawal.received", r.OrderID.Int64, r.ID)
	})
	return out, err
}
