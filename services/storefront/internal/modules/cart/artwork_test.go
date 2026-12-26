package cart

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func TestPrivateArtworkOrder(t *testing.T) {
	s := newShop(t)
	id := s.Product("Custom", "custom", "10")
	s.Exec(`UPDATE commerce.products SET metadata=coalesce(metadata,'{}')||'{"customization_fields":[{"key":"art","type":"file","label":"Design","required":true},{"key":"message","type":"text","label":"Message","max_length":10}]}'::jsonb WHERE id=$1`, id)
	for _, bad := range []string{"", "url", "upload:logo.pdf|AAAA", "upload:../logo.pdf|JVBERi0xLjQKJXRlc3QKJSVFT0Y="} {
		if _, _, err := s.svc.Cart(t.Context(), s.visit(""), Change{Add: id, Quantity: 1, Customization: map[string]string{"art": bad}}); err == nil {
			t.Fatal("accepted invalid artwork")
		}
	}
	raw := base64.StdEncoding.EncodeToString([]byte("%PDF-1.4\n%test\n%%EOF"))
	add := Change{Add: id, Quantity: 1, Customization: map[string]string{"art": "upload:logo.pdf|" + raw, "message": "Hello"}}
	c, token, err := s.svc.Cart(t.Context(), s.visit(""), add)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(c)
	if strings.Contains(string(b), raw) || !strings.Contains(string(b), "logo.pdf") {
		t.Fatal("cart must disclose only metadata")
	}
	add.Customization["message"] = "Other"
	c, _, err = s.svc.Cart(t.Context(), s.visit(token), add)
	if err != nil || len(c.Items) != 2 {
		t.Fatal("different designs must stay separate", err)
	}
	qt := s.addressed(t, token).Cart
	if len(qt.Items) != 2 || len(qt.Items[0].Customization) != 2 {
		t.Fatal("checkout lost design fields")
	}
	order, err := s.submit(t, s.visit(token), qt.Total, "cod")
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := s.svc.Receipt(t.Context(), s.visit(token), 0, order.Order.Key, "ada@example.test")
	if err != nil || receipt.Order == nil {
		t.Fatal("receipt unavailable", err)
	}
	body, err := json.Marshal(receipt.Order.LineItems)
	if err != nil || strings.Contains(string(body), raw) || strings.Contains(string(body), `"body"`) || strings.Count(string(body), "logo.pdf") != 2 || !strings.Contains(string(body), "Hello") || !strings.Contains(string(body), "Other") {
		t.Fatal("receipt must show both customizations without private content")
	}
	if s.Count(`SELECT count(*) FROM commerce.order_lines WHERE product_id=$1 AND customization->0->>'body'=$2 AND customization->1->>'value'='Hello'`, id, raw) != 1 {
		t.Fatal("original lost")
	}
}
