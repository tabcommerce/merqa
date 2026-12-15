package sendcloud

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	labels "tabcommerce.io/platform/shippinglabels"
)

// exportReasons maps the declaration's contents onto v3 `customs_information.export_reason`.
var exportReasons = map[string]string{
	"MERCHANDISE": "commercial_goods", "GIFT": "gift", "DOCUMENTS": "documents", "SAMPLE": "commercial_sample",
	"RETURN_MERCHANDISE": "returned_goods", "HUMANITARIAN_DONATION": "gift", "OTHER": "commercial_goods",
}

func perUnit(total string, quantity int) float64 {
	v, _ := strconv.ParseFloat(total, 64)
	if quantity <= 0 {
		return v
	}
	return v / float64(quantity)
}

// customsBody is v3 `customs_information` (invoice_number and export_reason required) and the
// international `parcel_items` (description, quantity, weight, price, hs_code, origin_country), per
// unit (https://sendcloud.dev/docs/shipments/international-shipping).
func customsBody(c labels.Customs, orderID int64) (map[string]any, []map[string]any) {
	items := make([]map[string]any, 0, len(c.Items))
	for _, it := range c.Items {
		unit := it.MassUnit
		if unit == "lb" {
			unit = "lbs"
		}
		weight := math.Max(perUnit(it.NetWeight, it.Quantity), 0.001)
		item := map[string]any{
			"description":    trimText(it.Description, 255),
			"quantity":       it.Quantity,
			"weight":         map[string]any{"value": math.Round(weight*1000) / 1000, "unit": unit},
			"price":          map[string]any{"value": strconv.FormatFloat(perUnit(it.ValueAmount, it.Quantity), 'f', 2, 64), "currency": it.ValueCurrency},
			"origin_country": it.OriginCountry,
		}
		if it.TariffNumber != "" {
			item["hs_code"] = it.TariffNumber
		}
		items = append(items, item)
	}
	reason := exportReasons[c.ContentsType]
	if reason == "" {
		reason = "commercial_goods"
	}
	return map[string]any{"invoice_number": strconv.FormatInt(orderID, 10), "export_reason": reason}, items
}

func externalReference(rec labels.Receipt) string { return "merqa-" + rec.RequestID }

func (a *Client) Buy(ctx context.Context, key string, next *labels.Receipt) {
	code, contract := splitRate(next.RateID)
	if next.Mode == "test" && code != testLetter {
		next.State, next.Reason = "failed", "test_mode_letter_only"
		return
	}
	if next.Recipient == nil || next.Sender == nil {
		next.State, next.Reason = "failed", "quote_incomplete"
		return
	}
	to := sendcloudAddress(*next.Recipient)
	body := map[string]any{
		"from_address":          sendcloudAddress(*next.Sender),
		"ship_with":             map[string]any{"type": "shipping_option_code", "properties": map[string]any{"shipping_option_code": code}},
		"order_number":          strconv.FormatInt(next.OrderID, 10),
		"external_reference_id": externalReference(*next),
		"label_details":         map[string]any{"mime_type": "application/pdf"},
	}
	if contract > 0 {
		body["ship_with"].(map[string]any)["properties"].(map[string]any)["contract_id"] = contract
	}
	parcel := sendcloudParcelBody(next.Parcel)
	if next.Customs != nil {
		customs, items := customsBody(*next.Customs, next.OrderID)
		body["customs_information"] = customs
		parcel["parcel_items"] = items
	}
	body["parcels"] = []map[string]any{parcel}
	if p := next.ServicePoint; p != nil {
		// The point is checked again right before the announcement; a closed point stops here, before
		// anything is bought.
		open, err := a.available(ctx, key, p.ID)
		if err != nil {
			next.State, next.Reason = "failed", "carrier_unavailable"
			next.Messages = []string{"Sendcloud could not check the pickup point. Try again."}
			return
		}
		if !open {
			next.State, next.Reason = "failed", "pickup_point_unavailable"
			next.Messages = []string{"The pickup point is closed."}
			return
		}
		body["to_service_point"] = map[string]any{"id": p.ID}
		if p.PostNumber != "" {
			// The DHL Postnummer goes in to_address.po_box
			// (https://sendcloud.dev/docs/service-points/create-a-shipment-with-service-point-delivery).
			to["po_box"] = p.PostNumber
		}
	}
	body["to_address"] = to
	status, raw, err := a.request(ctx, key, http.MethodPost, "/shipments/announce", nil, body)
	switch {
	case err != nil || status >= 500 || status == 408:
		// Sendcloud may have announced it: never buy again, reconcile by the external reference.
		next.State, next.Reason = "requested", "transport_unknown"
	case status == 201 || status == 200 || status == 409:
		shipment, ok := readShipment(raw)
		if !ok || (status == 409 && !ours(*next, shipment)) {
			next.State, next.Reason = "requested", "invalid_provider_response"
			return
		}
		applyShipment(next, shipment)
	default:
		// 4xx (and 429): Sendcloud answered and announced nothing.
		next.State, next.Reason = "failed", "provider_rejected"
		next.Messages = sendcloudMessages(raw)
	}
}

// applyShipment moves a receipt to what Sendcloud says about its shipment's (single) parcel. Parcel
// status codes are not enumerated in v3; the reference examples show ANNOUNCING, READY_TO_SEND,
// ANNOUNCED, ANNOUNCEMENT_FAILED and CANCELLED. A failed announcement is still a 201, with the reason
// in data.errors.
func applyShipment(rec *labels.Receipt, s sendcloudShipment) {
	if !sendcloudShipmentID.MatchString(s.ID) {
		rec.State = "requested"
		rec.Reason = "invalid_provider_response"
		return
	}
	if len(s.ID) <= 128 {
		rec.TransactionID = s.ID
	}
	rec.Messages = errorTexts(s.Errors)
	if len(s.Parcels) == 0 {
		rec.State, rec.Reason = "requested", "invalid_provider_response"
		return
	}
	p := s.Parcels[0]
	if rec.Extra == nil {
		rec.Extra = map[string]string{}
	}
	rec.Extra["parcel_id"] = strconv.FormatInt(p.ID, 10)
	label := ""
	for _, d := range p.Documents {
		if d.DocumentType == "label" || d.Type == "label" {
			label = d.Link
		}
	}
	if label != "" && len(label) <= 500 {
		rec.LabelURL = label
	}
	if p.TrackingNumber != "" && len(p.TrackingNumber) <= 128 {
		rec.TrackingNumber = p.TrackingNumber
	}
	if p.TrackingURL != "" && len(p.TrackingURL) <= 500 {
		rec.TrackingURL = p.TrackingURL
	}
	switch strings.ToUpper(p.Status.Code) {
	case "ANNOUNCEMENT_FAILED":
		rec.State, rec.Reason = "failed", "provider_rejected"
	case "ANNOUNCING":
		rec.State, rec.Reason = "requested", "carrier_processing"
	case "CANCELLED":
		rec.State, rec.Reason, rec.RefundState = "voided", "", "success"
		if rec.RefundID == "" {
			rec.RefundID = "cancel-" + s.ID
		}
	default:
		if label == "" {
			rec.State, rec.Reason = "requested", "carrier_processing"
			return
		}
		rec.State, rec.Reason = "purchased", ""
		if rec.TrackingStatus == "" {
			rec.TrackingStatus = "PRE_TRANSIT"
		}
	}
}

// ours: a shipment someone attaches or a search finds must be this receipt's, never another order's.
func ours(rec labels.Receipt, s sendcloudShipment) bool {
	if s.ExternalReferenceID != "" {
		return s.ExternalReferenceID == externalReference(rec)
	}
	return false
}

// recoverPurchase looks the announcement up by its external reference (GET /shipments filter
// external_reference_id).
func (a *Client) Recover(ctx context.Context, key string, rec *labels.Receipt) (bool, error) {
	q := url.Values{"external_reference_id": {externalReference(*rec)}, "page_size": {"10"}}
	status, raw, err := a.request(ctx, key, http.MethodGet, "/shipments", q, nil)
	if err != nil || status != 200 {
		return false, fmt.Errorf("sendcloud shipment list answered %d: %v", status, err)
	}
	var list struct {
		Data []sendcloudShipment `json:"data"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return false, err
	}
	if list.Data == nil {
		return false, errors.New("Sendcloud response missing shipments")
	}
	for _, s := range list.Data {
		if s.ID != "" && ours(*rec, s) {
			applyShipment(rec, s)
			return true, nil
		}
	}
	return false, nil
}

// void cancels the shipment: POST /shipments/{id}/cancel answers 200 {"data":{"status":"cancelled"}},
// 202 {"data":{"status":"queued"}} (watched up to 14 days, then cancelled if unused), 409 when it is
// already being cancelled, cancelled, delivered or older than 42 days
// (https://sendcloud.dev/api/v3/shipments/cancel-a-shipment).
func (a *Client) Void(ctx context.Context, key string, next *labels.Receipt) {
	status, raw, err := a.request(ctx, key, http.MethodPost, "/shipments/"+url.PathEscape(next.TransactionID)+"/cancel", nil, nil)
	applyCancel(next, status, raw, err)
}

func applyCancel(next *labels.Receipt, status int, raw []byte, err error) {
	switch {
	case err != nil || status >= 500 || status == 408 || status == 429:
		next.RefundState = "unknown"
	case status == 200:
		next.State, next.RefundState, next.RefundID = "voided", "success", "cancel-"+next.TransactionID
	case status == 202:
		next.State, next.RefundState, next.RefundID = "void_requested", "queued", "cancel-"+next.TransactionID
	case status == 409 && strings.Contains(strings.ToLower(strings.Join(sendcloudMessages(raw), " ")), "already being cancelled"):
		next.State, next.RefundState, next.RefundID = "void_requested", "queued", "cancel-"+next.TransactionID
	default:
		next.State, next.Reason, next.RefundState = "purchased", "refund_rejected", "rejected"
		next.Messages = sendcloudMessages(raw)
	}
}

// followRefund reads the shipment: cancelled parcels end the void; a cancellation whose answer was
// lost is asked for again (Sendcloud answers 409 when it already has it).
func (a *Client) FollowVoid(ctx context.Context, key string, rec *labels.Receipt) error {
	status, raw, err := a.request(ctx, key, http.MethodGet, "/shipments/"+url.PathEscape(rec.TransactionID), nil, nil)
	if err != nil || status != 200 {
		return fmt.Errorf("sendcloud shipment answered %d: %v", status, err)
	}
	s, ok := readShipment(raw)
	if !ok || len(s.Parcels) == 0 {
		return errors.New("sendcloud shipment answer not understood")
	}
	if strings.EqualFold(s.Parcels[0].Status.Code, "CANCELLED") {
		rec.State, rec.RefundState = "voided", "success"
		if rec.RefundID == "" {
			rec.RefundID = "cancel-" + rec.TransactionID
		}
		return nil
	}
	if rec.RefundID != "" {
		return nil // queued: Sendcloud cancels it once the carrier window allows
	}
	status, raw, err = a.request(ctx, key, http.MethodPost, "/shipments/"+url.PathEscape(rec.TransactionID)+"/cancel", nil, nil)
	applyCancel(rec, status, raw, err)
	if rec.RefundState == "unknown" {
		return errors.New("sendcloud did not answer the cancellation")
	}
	return nil
}

// labelDocument downloads the label PDF: GET /parcels/{id}/documents/label with Accept
// application/pdf needs the key pair, so the merchant cannot open Sendcloud's link directly
// (https://sendcloud.dev/api/v3/parcel-documents/retrieve-a-parcel-document).
func (a *Client) Document(ctx context.Context, key string, rec labels.Receipt) ([]byte, error) {
	public, secret, ok := sendcloudPair(key)
	parcel, err := strconv.ParseInt(rec.Extra["parcel_id"], 10, 64)
	if !ok || err != nil || parcel < 1 {
		return nil, errors.New("the receipt has no Sendcloud parcel")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s%s/parcels/%d/documents/label", a.origin, sendcloudBase, parcel), nil)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(public, secret)
	req.Header.Set("Accept", "application/pdf")
	res, err := a.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode == 404 || res.StatusCode == 410 {
		return nil, labels.ErrDocumentExpired
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, (10<<20)+1))
	if err != nil || res.StatusCode != 200 || len(raw) > 10<<20 || !bytes.HasPrefix(raw, []byte("%PDF")) {
		return nil, fmt.Errorf("sendcloud label answered %d", res.StatusCode)
	}
	return raw, nil
}
