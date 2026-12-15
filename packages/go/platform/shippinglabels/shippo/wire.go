package shippo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"

	labels "tabcommerce.io/platform/shippinglabels"
)

const shippoAPIVersion = "2018-02-08"

func (a *Client) shippoRequest(ctx context.Context, apiKey, method, path string, body any) (int, []byte, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.origin+path, reader)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "ShippoToken "+apiKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("SHIPPO-API-VERSION", shippoAPIVersion)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := a.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, (2<<20)+1))
	if len(raw) > 2<<20 {
		return res.StatusCode, nil, errors.New("carrier response too large")
	}
	return res.StatusCode, raw, err
}

// refused: Shippo answered and did not do it (a 4xx other than a timeout or rate limit, which may be retried).
func refused(status int) bool {
	return status >= 400 && status < 500 && status != 408 && status != 429
}

// shippoMessages collects the readable text of a Shippo error or messages list (at most 5, each bounded),
// so the merchant sees what Shippo said instead of a generic failure.
func shippoMessages(raw []byte) []string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	var walk func(prefix string, v any)
	walk = func(prefix string, v any) {
		if len(out) >= 5 {
			return
		}
		switch x := v.(type) {
		case string:
			text := trimText(x, 200)
			if prefix != "" && prefix != "detail" && prefix != "text" && prefix != "__all__" && prefix != "non_field_errors" {
				text = strings.ReplaceAll(prefix, "_", " ") + ": " + text
			}
			if text != "" && !seen[text] {
				seen[text] = true
				out = append(out, text)
			}
		case []any:
			for _, item := range x {
				walk(prefix, item)
			}
		case map[string]any:
			if text, ok := x["text"].(string); ok {
				walk("", text)
				return
			}
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				if k == "object_id" || k == "object_state" || k == "object_created" || k == "code" || k == "source" {
					continue
				}
				walk(k, x[k])
			}
		}
	}
	walk("", v)
	return out
}

type shippoTransaction struct {
	ObjectID       string `json:"object_id"`
	Status         string `json:"status"`
	Rate           string `json:"rate"`
	Test           bool   `json:"test"`
	Metadata       string `json:"metadata"`
	LabelURL       string `json:"label_url"`
	TrackingNumber string `json:"tracking_number"`
	TrackingURL    string `json:"tracking_url_provider"`
	TrackingStatus string `json:"tracking_status"`
	Messages       []struct {
		Text string `json:"text"`
	} `json:"messages"`
}

func transactionMetadata(rec labels.Receipt) string {
	return fmt.Sprintf("merqa:req=%s;order=%d;mode=%s", rec.RequestID, rec.OrderID, rec.Mode)
}

// applyTransaction moves a receipt to what Shippo says about its transaction.
func applyTransaction(rec *labels.Receipt, tx shippoTransaction) {
	if tx.ObjectID != "" {
		rec.TransactionID = tx.ObjectID
	}
	if tx.LabelURL != "" && len(tx.LabelURL) <= 8192 {
		rec.LabelURL = tx.LabelURL
	}
	if tx.TrackingNumber != "" && len(tx.TrackingNumber) <= 128 {
		rec.TrackingNumber = tx.TrackingNumber
	}
	if tx.TrackingURL != "" && len(tx.TrackingURL) <= 500 {
		rec.TrackingURL = tx.TrackingURL
	}
	if tx.TrackingStatus != "" && len(tx.TrackingStatus) > 32 {
		tx.TrackingStatus = ""
	}
	if tx.TrackingStatus != "" {
		rec.TrackingStatus = tx.TrackingStatus
	}
	rec.Messages = nil
	for _, m := range tx.Messages {
		if t := trimText(m.Text, 200); t != "" && len(rec.Messages) < 5 {
			rec.Messages = append(rec.Messages, t)
		}
	}
	switch strings.ToUpper(tx.Status) {
	case "SUCCESS":
		if tx.ObjectID == "" {
			rec.State = "requested"
			rec.Reason = "invalid_provider_response"
			return
		}
		rec.State = "purchased"
		rec.Reason = ""
	case "QUEUED", "WAITING":
		rec.State = "requested"
		rec.Reason = "carrier_processing"
	case "ERROR":
		rec.State = "failed"
		rec.Reason = "provider_rejected"
	default:
		rec.State = "requested"
		rec.Reason = "unexpected_transaction_status"
	}
}

func declarationBody(c labels.Customs, metadata string) map[string]any {
	items := make([]map[string]any, 0, len(c.Items))
	for _, it := range c.Items {
		item := map[string]any{
			"description":    it.Description,
			"quantity":       it.Quantity,
			"net_weight":     it.NetWeight,
			"mass_unit":      it.MassUnit,
			"value_amount":   it.ValueAmount,
			"value_currency": it.ValueCurrency,
			"origin_country": it.OriginCountry,
		}
		if it.TariffNumber != "" {
			item["tariff_number"] = it.TariffNumber
		}
		items = append(items, item)
	}
	body := map[string]any{
		"certify":             true,
		"certify_signer":      c.Signer,
		"contents_type":       c.ContentsType,
		"non_delivery_option": c.NonDeliveryOption,
		"incoterm":            c.Incoterm,
		"items":               items,
		"metadata":            metadata,
	}
	if c.ContentsType == "OTHER" {
		body["contents_explanation"] = c.ContentsExplanation
	}
	if c.EELPFC != "" {
		body["eel_pfc"] = c.EELPFC
	}
	if c.AESITN != "" {
		body["aes_itn"] = c.AESITN
	}
	return body
}

func trimText(s string, max int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > max {
		return string(r[:max])
	}
	return s
}
