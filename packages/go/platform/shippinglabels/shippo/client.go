package shippo

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"

	labels "tabcommerce.io/platform/shippinglabels"
)

type Client struct {
	origin string
	http   *http.Client
}

func New() *Client { return &Client{"https://api.goshippo.com", labels.HTTPClient()} }

var (
	shippoTestKeyPattern = regexp.MustCompile(`^shippo_test_[A-Za-z0-9_-]{8,200}$`)
	shippoLiveKeyPattern = regexp.MustCompile(`^shippo_live_[A-Za-z0-9_-]{8,200}$`)
)

// ValidateKey checks the mode prefix and performs an authenticated read before saving the key.
func (a *Client) ValidateKey(ctx context.Context, mode, key string) *labels.Problem {
	if (mode == "test" && !shippoTestKeyPattern.MatchString(key)) || (mode == "live" && !shippoLiveKeyPattern.MatchString(key)) {
		return &labels.Problem{Status: 422, Code: "invalid_api_key", Message: "Enter a token starting with shippo_" + mode + "_.", Details: nil}
	}
	status, _, err := a.shippoRequest(ctx, key, http.MethodGet, "/webhooks", nil)
	switch {
	case err == nil && (status == 401 || status == 403):
		return &labels.Problem{Status: 422, Code: "invalid_api_key", Message: "Shippo did not accept this token.", Details: nil}
	case err != nil || status != 200:
		return &labels.Problem{Status: 502, Code: "carrier_unavailable", Message: "Shippo could not be reached. Try again.", Details: nil}
	}
	return nil
}

func (a *Client) Quote(ctx context.Context, apiKey string, shipment labels.Shipment, rec *labels.Receipt) *labels.Problem {
	shipmentBody := map[string]any{
		"address_from": shipment.From, "address_to": shipment.To,
		"parcels":  []labels.Parcel{rec.Parcel},
		"metadata": transactionMetadata(*rec),
		"async":    false,
	}

	declarationID := ""
	if rec.Customs != nil {
		status, raw, err := a.shippoRequest(ctx, apiKey, http.MethodPost, "/customs/declarations/", declarationBody(*rec.Customs, transactionMetadata(*rec)))
		switch {
		case err == nil && (status == 401 || status == 403):
			return &labels.Problem{Status: 409, Code: "credential_rejected", Message: "Shippo did not accept the saved token. Connect it again in Settings.", Details: nil}
		case err != nil || status >= 500 || status == 408 || status == 429:
			return &labels.Problem{Status: 502, Code: "carrier_unavailable", Message: "Shippo could not take the customs declaration right now. Try again.", Details: nil}
		case status >= 400:
			return &labels.Problem{Status: 422, Code: "customs_rejected", Message: "Shippo did not accept the customs declaration.", Details: shippoMessages(raw)}
		}
		var decl struct {
			ObjectID string `json:"object_id"`
		}
		if json.Unmarshal(raw, &decl) != nil || decl.ObjectID == "" {
			return &labels.Problem{Status: 502, Code: "invalid_provider_response", Message: "Shippo returned an unexpected customs answer. Try again.", Details: nil}
		}
		declarationID = decl.ObjectID
		shipmentBody["customs_declaration"] = declarationID
	}

	status, raw, shipErr := a.shippoRequest(ctx, apiKey, http.MethodPost, "/shipments/", shipmentBody)
	switch {
	case shipErr == nil && (status == 401 || status == 403):
		return &labels.Problem{Status: 409, Code: "credential_rejected", Message: "Shippo did not accept the saved token. Connect it again in Settings.", Details: nil}
	case shipErr != nil || status >= 500 || status == 408 || status == 429:
		return &labels.Problem{Status: 502, Code: "carrier_unavailable", Message: "Shippo could not calculate rates right now. Try again.", Details: nil}
	case status >= 400:
		return &labels.Problem{Status: 422, Code: "shipment_rejected", Message: "Shippo did not accept this shipment. Check the addresses and parcel.", Details: shippoMessages(raw)}
	}
	var shipResp struct {
		Rates []struct {
			ObjectID      string `json:"object_id"`
			Provider      string `json:"provider"`
			Amount        string `json:"amount"`
			Currency      string `json:"currency"`
			EstimatedDays int    `json:"estimated_days"`
			Servicelevel  struct {
				Name string `json:"name"`
			} `json:"servicelevel"`
		} `json:"rates"`
		Messages []struct {
			Text string `json:"text"`
		} `json:"messages"`
	}
	_ = json.Unmarshal(raw, &shipResp)
	rates := make([]labels.Rate, 0, len(shipResp.Rates))
	for _, rt := range shipResp.Rates {
		if rt.ObjectID == "" || len(rates) >= 50 {
			continue
		}
		rates = append(rates, labels.Rate{ID: rt.ObjectID, Carrier: trimText(rt.Provider, 64), Service: trimText(rt.Servicelevel.Name, 100), Amount: rt.Amount, Currency: rt.Currency, EstimatedDays: rt.EstimatedDays})
	}
	if len(rates) == 0 {
		var messages []string
		for _, msg := range shipResp.Messages {
			if t := trimText(msg.Text, 200); t != "" && len(messages) < 5 {
				messages = append(messages, t)
			}
		}
		return &labels.Problem{Status: 422, Code: "no_rates", Message: "No carrier rates were returned for this parcel and address.", Details: messages}
	}

	rec.Rates, rec.DeclarationID = rates, declarationID
	return nil
}
