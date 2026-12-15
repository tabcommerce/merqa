package sendcloud

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

const DefaultSendcloudOrigin = "https://panel.sendcloud.sc"

const sendcloudBase = "/api/v3"

var sendcloudKeyPart = regexp.MustCompile(`^[A-Za-z0-9_-]{8,128}$`)

// sendcloudPair splits the sealed credential: the public and the secret key, sealed together as one
// value under the `sendcloud_key` purpose.
func sendcloudPair(key string) (public, secret string, ok bool) {
	public, secret, ok = strings.Cut(key, "\n")
	return public, secret, ok && sendcloudKeyPart.MatchString(public) && sendcloudKeyPart.MatchString(secret)
}

func (a *Client) request(ctx context.Context, key, method, path string, query url.Values, body any) (int, []byte, error) {
	public, secret, ok := sendcloudPair(key)
	if !ok {
		return 0, nil, errors.New("sendcloud key pair is malformed")
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		reader = bytes.NewReader(raw)
	}
	target := a.origin + sendcloudBase + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return 0, nil, err
	}
	req.SetBasicAuth(public, secret)
	req.Header.Set("Accept", "application/json")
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

// sendcloudErrors is v3's JSON:API error list: {"errors":[{"status":"400","code":"…","detail":"…",
// "source":{"pointer"|"parameter":…}}]} (ErrorObject in the reference pages, e.g.
// https://sendcloud.dev/api/v3/service-points/retrieve-a-list-of-service-points).
type sendcloudError struct {
	Code   string `json:"code"`
	Detail string `json:"detail"`
	Source struct {
		Pointer   string `json:"pointer"`
		Parameter string `json:"parameter"`
	} `json:"source"`
}

// sendcloudMessages collects what Sendcloud said (at most 5, each bounded) so the merchant reads it.
func sendcloudMessages(raw []byte) []string {
	var body struct {
		Errors []sendcloudError `json:"errors"`
		Data   struct {
			Errors []sendcloudError `json:"errors"`
		} `json:"data"`
	}
	_ = json.Unmarshal(raw, &body)
	return errorTexts(append(body.Errors, body.Data.Errors...))
}

func errorTexts(errs []sendcloudError) []string {
	var out []string
	seen := map[string]bool{}
	for _, e := range errs {
		text := trimText(e.Detail, 200)
		if field := strings.Trim(strings.ReplaceAll(e.Source.Pointer, "/", " "), " "); field != "" && text != "" {
			text = trimText(strings.ReplaceAll(field, "_", " ")+": "+text, 200)
		}
		if text != "" && !seen[text] && len(out) < 5 {
			seen[text] = true
			out = append(out, text)
		}
	}
	return out
}

// Shipping options: POST /shipping-options
// (https://sendcloud.dev/api/v3/shipping-options/return-a-list-of-available-shipping-options).
// Answer {"data":[ShippingOption]|null,"message":string|null}.
type sendcloudAmount struct {
	Value string `json:"value"`
	Unit  string `json:"unit"`
}

type sendcloudOption struct {
	Code    string `json:"code"`
	Name    string `json:"name"`
	Carrier struct {
		Code string `json:"code"`
		Name string `json:"name"`
	} `json:"carrier"`
	Product struct {
		Code string `json:"code"`
		Name string `json:"name"`
	} `json:"product"`
	Functionalities struct {
		LastMile string `json:"last_mile"`
	} `json:"functionalities"`
	Contract *struct {
		ID int64 `json:"id"`
	} `json:"contract"`
	Weight struct {
		Min sendcloudAmount `json:"min"`
		Max sendcloudAmount `json:"max"`
	} `json:"weight"`
	Requirements struct {
		IsServicePointRequired bool `json:"is_service_point_required"`
	} `json:"requirements"`
	QuoteError *struct {
		Code  string `json:"code"`
		Title string `json:"title"`
	} `json:"quote_error"`
	Quotes []struct {
		LeadTime *int `json:"lead_time"`
		Price    struct {
			Total struct {
				Value    string `json:"value"`
				Currency string `json:"currency"`
			} `json:"total"`
		} `json:"price"`
	} `json:"quotes"`
}

// toPoint: the option's last mile ends at a service point or locker (`functionalities.last_mile`
// enum home_delivery, service_point, mailbox, locker, locker_or_service_point).
func (o sendcloudOption) toPoint() bool {
	switch o.Functionalities.LastMile {
	case "service_point", "locker", "locker_or_service_point", "locker_or_servicepoint":
		return true
	}
	return o.Requirements.IsServicePointRequired
}

type sendcloudOptions struct {
	Data    []sendcloudOption `json:"data"`
	Message *string           `json:"message"`
}

// Shipments: POST /shipments/announce
// (https://sendcloud.dev/api/v3/shipments/create-and-announce-a-shipment-synchronously) answers 201
// {"data":Shipment}; a repeated external_reference_id answers 409 with the existing shipment (its
// wrapper is not shown, so both forms are read). GET /shipments/{id}
// (https://sendcloud.dev/api/v3/shipments/retrieve-a-shipment) answers {"data":Shipment}; GET
// /shipments?external_reference_id=… (https://sendcloud.dev/api/v3/shipments/retrieve-shipments)
// answers {"data":[Shipment]}.
type sendcloudParcel struct {
	ID     int64 `json:"id"`
	Status struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"status"`
	TrackingNumber string `json:"tracking_number"`
	TrackingURL    string `json:"tracking_url"`
	Documents      []struct {
		Type         string `json:"type"`
		DocumentType string `json:"document_type"`
		Link         string `json:"link"`
	} `json:"documents"`
}

type sendcloudShipment struct {
	ID                  string            `json:"id"`
	OrderNumber         string            `json:"order_number"`
	ExternalReferenceID string            `json:"external_reference_id"`
	Parcels             []sendcloudParcel `json:"parcels"`
	Errors              []sendcloudError  `json:"errors"`
}

// readShipment reads {"data":Shipment} or a bare Shipment.
func readShipment(raw []byte) (sendcloudShipment, bool) {
	var wrapped struct {
		Data *sendcloudShipment `json:"data"`
	}
	if json.Unmarshal(raw, &wrapped) == nil && wrapped.Data != nil && wrapped.Data.ID != "" {
		return *wrapped.Data, true
	}
	var bare sendcloudShipment
	if json.Unmarshal(raw, &bare) == nil && bare.ID != "" {
		return bare, true
	}
	return sendcloudShipment{}, false
}
