package shippo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	labels "tabcommerce.io/platform/shippinglabels"
)

func (a *Client) Buy(ctx context.Context, apiKey string, next *labels.Receipt) {
	txStatus, txRaw, txErr := a.shippoRequest(ctx, apiKey, http.MethodPost, "/transactions/", map[string]any{
		"rate":            next.RateID,
		"label_file_type": "PDF",
		"async":           false,
		"metadata":        transactionMetadata(*next),
	})
	switch {
	case txErr != nil || txStatus >= 500 || txStatus == 408:
		// Shippo may have bought it: never buy again, reconcile.
		next.State = "requested"
		next.Reason = "transport_unknown"
	case refused(txStatus) || txStatus == 429:
		// Shippo answered and made no transaction.
		next.State = "failed"
		next.Reason = "provider_rejected"
		next.Messages = shippoMessages(txRaw)
	default:
		var tx shippoTransaction
		if json.Unmarshal(txRaw, &tx) != nil {
			next.State = "requested"
			next.Reason = "invalid_provider_response"
		} else {
			applyTransaction(next, tx)
		}
	}
}

func (a *Client) lookup(ctx context.Context, apiKey, txID string, rec *labels.Receipt) *labels.Problem {
	if !transactionIDPattern.MatchString(txID) {
		return &labels.Problem{Status: 422, Code: "invalid_transaction", Message: "Enter a Shippo transaction ID.", Details: nil}
	}
	status, raw, err := a.shippoRequest(ctx, apiKey, http.MethodGet, "/transactions/"+url.PathEscape(txID), nil)
	if status == 404 || status == 410 {
		return &labels.Problem{Status: 410, Code: "label_document_expired", Message: "Label expired"}
	}
	if err != nil || status != 200 {
		return &labels.Problem{Status: 502, Code: "carrier_unavailable", Message: "Shippo did not confirm this transaction. Try refreshing again.", Details: nil}
	}
	var tx shippoTransaction
	if json.Unmarshal(raw, &tx) != nil || tx.ObjectID == "" {
		return &labels.Problem{Status: 502, Code: "invalid_provider_response", Message: "Shippo returned an unexpected transaction payload.", Details: nil}
	}
	if tx.ObjectID != txID || !transactionMatches(*rec, tx) {
		return &labels.Problem{Status: 422, Code: "transaction_mismatch", Message: "That Shippo transaction does not match this receipt's environment, rate, or request.", Details: nil}
	}
	applyTransaction(rec, tx)
	return nil
}

func (a *Client) Recover(ctx context.Context, apiKey string, rec *labels.Receipt) (bool, error) {
	want := transactionMetadata(*rec)
	for page := 1; ; page++ {
		status, raw, err := a.shippoRequest(ctx, apiKey, http.MethodGet, fmt.Sprintf("/transactions/?results=100&page=%d", page), nil)
		if err != nil || status != 200 {
			return false, fmt.Errorf("shippo transaction list answered %d: %v", status, err)
		}
		var list struct {
			Next    *string             `json:"next"`
			Results []shippoTransaction `json:"results"`
		}
		if err := json.Unmarshal(raw, &list); err != nil {
			return false, err
		}
		if list.Results == nil {
			return false, errors.New("Shippo response missing transaction list")
		}
		for i := range list.Results {
			tx := list.Results[i]
			if tx.Metadata == want && tx.Test == (rec.Mode == "test") && (rec.RateID == "" || tx.Rate == "" || tx.Rate == rec.RateID) {
				applyTransaction(rec, tx)
				return true, nil
			}
		}
		if list.Next == nil || *list.Next == "" {
			break
		}
	}
	return false, nil
}

func (a *Client) Void(ctx context.Context, apiKey string, next *labels.Receipt) {
	status, raw, reqErr := a.shippoRequest(ctx, apiKey, http.MethodPost, "/refunds/", map[string]any{"transaction": next.TransactionID, "async": false})
	switch {
	case reqErr != nil || status >= 500 || status == 408 || status == 429:
		// Unknown: the refund is looked up on refresh.
		next.RefundState = "unknown"
	case status >= 400:
		next.State = "purchased"
		next.Reason = "refund_rejected"
		next.RefundState = "rejected"
		next.Messages = shippoMessages(raw)
	default:
		applyRefund(next, raw)
	}
}

type shippoRefund struct {
	ObjectID    string `json:"object_id"`
	Status      string `json:"status"`
	Transaction string `json:"transaction"`
}

func applyRefund(rec *labels.Receipt, raw []byte) {
	var refund shippoRefund
	if json.Unmarshal(raw, &refund) != nil || refund.ObjectID == "" {
		rec.RefundState = "unknown"
		return
	}
	rec.RefundID = refund.ObjectID
	switch strings.ToUpper(refund.Status) {
	case "SUCCESS":
		rec.State = "voided"
		rec.RefundState = "success"
	case "ERROR":
		rec.State = "purchased"
		rec.Reason = "refund_rejected"
		rec.RefundState = "rejected"
	default:
		rec.State = "void_requested"
		rec.RefundState = strings.ToLower(refund.Status)
	}
}

// followRefund reads the void's refund from Shippo; one requested without an answer is found by its
// transaction in the newest refunds.
func (a *Client) FollowVoid(ctx context.Context, apiKey string, rec *labels.Receipt) error {
	if rec.RefundID != "" {
		status, raw, err := a.shippoRequest(ctx, apiKey, http.MethodGet, "/refunds/"+url.PathEscape(rec.RefundID), nil)
		if err != nil || status != 200 {
			return fmt.Errorf("shippo refund answered %d: %v", status, err)
		}
		applyRefund(rec, raw)
		return nil
	}
	for page := 1; ; page++ {
		status, raw, err := a.shippoRequest(ctx, apiKey, http.MethodGet, fmt.Sprintf("/refunds/?results=100&page=%d", page), nil)
		if err != nil || status != 200 {
			return fmt.Errorf("shippo refund list answered %d: %v", status, err)
		}
		var list struct {
			Next    *string           `json:"next"`
			Results []json.RawMessage `json:"results"`
		}
		if err := json.Unmarshal(raw, &list); err != nil {
			return err
		}
		if list.Results == nil {
			return errors.New("Shippo response missing refunds")
		}
		for _, one := range list.Results {
			var refund shippoRefund
			if json.Unmarshal(one, &refund) == nil && refund.Transaction == rec.TransactionID {
				applyRefund(rec, one)
				return nil
			}
		}
		if list.Next == nil || *list.Next == "" {
			break
		}
	}
	// No refund was made: the label is still the merchant's.
	rec.State = "purchased"
	rec.RefundState = ""
	rec.Reason = "refund_not_found"
	return nil
}

// transactionMatches: a transaction someone attaches must be this receipt's (same environment, rate
// and request identity), never another order's label.
func transactionMatches(rec labels.Receipt, tx shippoTransaction) bool {
	if tx.Test != (rec.Mode == "test") {
		return false
	}
	if tx.Rate != "" && rec.RateID != "" && tx.Rate != rec.RateID {
		return false
	}
	return tx.Metadata == transactionMetadata(rec)
}

var transactionIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{8,128}$`)
