package shipping

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/riverqueue"
	labels "tabcommerce.io/platform/shippinglabels"
)

func (s *LabelService) schedule(ctx context.Context, tx pgx.Tx, id int64) error {
	queue, err := riverqueue.New(s.db, &river.Config{})
	if err != nil {
		return err
	}
	_, err = queue.InsertTx(ctx, tx, labels.ReconcileArgs{LabelID: id}, &river.InsertOpts{Queue: "periodic", ScheduledAt: time.Now().Add(labels.RecoveryDelay)})
	return err
}

func (s *LabelService) Purchase(ctx context.Context, order int64, in BuyInput) (Label, error) {
	if in.Provider != "shippo" {
		return Label{}, labelProblem(422, "invalid_provider", "Choose Shippo to create a shipping label")
	}
	q, err := s.readQuote(ctx, in.RateID)
	if err != nil {
		return Label{}, err
	}
	rawInput, _ := json.Marshal(in.RatesInput)
	if q.Receipt.OrderID != order || q.Provider != in.Provider || sha256.Sum256(rawInput) != q.InputDigest {
		return Label{}, labelProblem(409, "rate_mismatch", "The rate belongs to another order or provider")
	}
	rec := q.Receipt
	rec.ClientKey = in.IdempotencyKey
	rec.QuoteDigest = fmt.Sprintf("%x", sha256.Sum256([]byte(in.RateID)))
	rec.RateID = q.Rate.ID
	rec.State = "requested"
	rec.Carrier = q.Rate.Carrier
	raw, err := rec.Stored()
	if err != nil {
		return Label{}, err
	}
	replay := func(row sqlc.CommerceShippingLabel) (Label, error) {
		var stored labels.Receipt
		if err := json.Unmarshal(row.Receipt, &stored); err != nil {
			return Label{}, err
		}
		if stored.ClientKey == rec.ClientKey && stored.QuoteDigest != rec.QuoteDigest {
			return Label{}, labelProblem(409, "rate_mismatch", "This purchase key already selected a different quote")
		}
		if row.Provider != q.Provider || stored.RateID != q.Rate.ID || row.AmountMinor.Int64 != q.Minor || row.Currency.String != q.Rate.Currency {
			return Label{}, labelProblem(409, "rate_mismatch", "This attempt already selected a different rate")
		}
		return labelView(row), nil
	}
	byKey := func() (sqlc.CommerceShippingLabel, error) {
		return s.q.ReadLabelClientKey(ctx, sqlc.ReadLabelClientKeyParams{OrderID: order, ClientKey: in.IdempotencyKey})
	}
	if row, e := byKey(); e == nil {
		return replay(row)
	} else if !errors.Is(e, pgx.ErrNoRows) {
		return Label{}, e
	}
	prior := func() (Label, error) {
		if row, e := byKey(); e == nil {
			return replay(row)
		} else if !errors.Is(e, pgx.ErrNoRows) {
			return Label{}, e
		}
		row, e := s.q.ReadPurchaseAttempt(ctx, rec.RequestID)
		if errors.Is(e, pgx.ErrNoRows) {
			return Label{}, labelProblem(409, "label_conflict", "Refresh this order and select a current rate")
		}
		if e != nil {
			return Label{}, e
		}
		return replay(row)
	}
	if row, e := s.q.ReadPurchaseAttempt(ctx, rec.RequestID); e == nil {
		return replay(row)
	} else if !errors.Is(e, pgx.ErrNoRows) {
		return Label{}, e
	}
	if time.Now().After(q.Expiry) {
		return Label{}, labelProblem(409, "rate_expired", "Request a fresh quote")
	}
	c, _, err := s.credential(ctx, q.Provider)
	if err != nil {
		return Label{}, err
	}
	var row sqlc.CommerceShippingLabel
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		queries := s.q.WithTx(tx)
		// Serialize with shipment reversal before checking the quote's order
		// version and active fulfillment. Provider I/O follows the commit.
		if _, e := queries.AdminLockOrder(ctx, order); e != nil {
			return e
		}
		items, e := queries.LabelCustomsLines(ctx, sqlc.LabelCustomsLinesParams{OrderID: order, Fulfillment: q.Fulfillment})
		if e != nil {
			return e
		}
		if sha256.Sum256(items) != q.ItemsDigest {
			return labelProblem(409, "label_conflict", "The items to ship have changed. Request a fresh quote")
		}
		if e := queries.LockLabelProvider(ctx, q.Provider); e != nil {
			return e
		}
		row, e = queries.ClaimLabelPurchase(ctx, sqlc.ClaimLabelPurchaseParams{FulfillmentID: q.Fulfillment, Provider: q.Provider, IdempotencyKey: rec.RequestID, Attempt: q.Attempt, Carrier: q.Rate.Carrier, Service: q.Rate.Service, AmountMinor: q.Minor, Currency: q.Rate.Currency, Receipt: raw, OrderID: order, OrderVersion: q.Version, ConnectionVersion: q.Verified})
		if e != nil {
			return e
		}
		return s.schedule(ctx, tx, row.ID)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return prior()
	}
	if err != nil {
		return Label{}, err
	}
	call, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	s.adapters[q.Provider].Buy(call, c.Key, &rec)
	return s.finish(ctx, row, rec)
}

func (s *LabelService) finish(ctx context.Context, row sqlc.CommerceShippingLabel, r labels.Receipt) (Label, error) {
	raw, err := r.Stored()
	if err != nil {
		return Label{}, err
	}
	_, err = s.q.SaveLabelOutcome(ctx, sqlc.SaveLabelOutcomeParams{NextStatus: r.State, ShipmentID: r.TransactionID, Tracking: r.TrackingNumber, Reason: r.Reason, Details: raw, ID: row.ID, PreviousStatus: row.Status, Revision: row.UpdatedAt})
	if err != nil {
		return Label{}, err
	}
	row, err = s.q.ReadOrderLabel(ctx, row.ID)
	return labelView(row), err
}

func (s *LabelService) Void(ctx context.Context, id int64) (Label, error) {
	var row sqlc.CommerceShippingLabel
	var rec labels.Receipt
	var c labels.Credential
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		var e error
		row, e = q.ReadOrderLabel(ctx, id)
		if e != nil {
			return e
		}
		if row.Status != "purchased" {
			return pgx.ErrNoRows
		}
		if e = q.LockLabelProvider(ctx, row.Provider); e != nil {
			return e
		}
		connection, e := q.GetLabelCredential(ctx, row.Provider)
		if errors.Is(e, pgx.ErrNoRows) {
			return labelProblem(409, "not_configured", "Reconnect the original account before voiding this label")
		}
		if e != nil {
			return e
		}
		c, e = labels.OpenCredential(s.keys, row.Provider, connection.SealedCredentials)
		if e != nil {
			return e
		}
		if e = json.Unmarshal(row.Receipt, &rec); e != nil {
			return e
		}
		if rec.CredentialID != c.ID() {
			return labelProblem(409, "not_configured", "Reconnect the original account before voiding this label")
		}
		row, e = q.ClaimLabelVoid(ctx, id)
		if e != nil {
			return e
		}
		return s.schedule(ctx, tx, id)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		row, err = s.q.ReadOrderLabel(ctx, id)
		return labelView(row), err
	}
	if err != nil {
		return Label{}, err
	}
	rec.State = row.Status
	rec.Reason = ""
	s.adapters[row.Provider].Void(ctx, c.Key, &rec)
	return s.finish(ctx, row, rec)
}

func (s *LabelService) Document(ctx context.Context, id int64) ([]byte, error) {
	row, err := s.q.ReadOrderLabel(ctx, id)
	if err != nil {
		return nil, err
	}
	if row.Status != "purchased" {
		return nil, labelProblem(409, "label_unavailable", "The label is unavailable")
	}
	c, _, err := s.credential(ctx, row.Provider)
	if err != nil {
		return nil, err
	}
	var rec labels.Receipt
	if err = json.Unmarshal(row.Receipt, &rec); err != nil {
		return nil, err
	}
	if rec.CredentialID != c.ID() {
		return nil, labelProblem(409, "not_configured", "Reconnect the original account to download this label")
	}
	pdf, err := s.adapters[row.Provider].Document(ctx, c.Key, rec)
	if errors.Is(err, labels.ErrDocumentExpired) {
		return nil, labelProblem(410, "label_document_expired", "The carrier no longer has this label document")
	}
	if err != nil {
		return nil, labelProblem(502, "carrier_unavailable", "The carrier could not provide the label document")
	}
	return pdf, nil
}
