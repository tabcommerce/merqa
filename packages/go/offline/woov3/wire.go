// Package woov3 defines offline Woo compatibility projections and import planning.
package woov3

import "encoding/json"

type Order struct {
	ID         int64       `json:"id"`
	Number     string      `json:"number"`
	Status     string      `json:"status"`
	Currency   string      `json:"currency"`
	CustomerID int64       `json:"customer_id"`
	Total      string      `json:"total"`
	Lines      []OrderLine `json:"line_items"`
}

type OrderLine struct {
	ID        int64  `json:"id"`
	ProductID int64  `json:"product_id"`
	VariantID int64  `json:"variation_id"`
	Name      string `json:"name"`
	Quantity  int64  `json:"quantity"`
	Total     string `json:"total"`
}

type Product struct {
	ID          int64           `json:"id"`
	Name        string          `json:"name"`
	Handle      string          `json:"slug"`
	Type        string          `json:"type"`
	SKU         string          `json:"sku"`
	Price       string          `json:"price"`
	Stock       *int64          `json:"stock_quantity"`
	Collections []CollectionRef `json:"categories"`
}

type CollectionRef struct {
	ID     int64  `json:"id"`
	Title  string `json:"name"`
	Handle string `json:"slug"`
}

type Customer struct {
	ID        int64  `json:"id"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Email     string `json:"email"`
}

type Shipment struct {
	Carrier string `json:"tracking_provider"`
	Number  string `json:"tracking_number"`
	Date    string `json:"date_shipped"`
}

func (v Product) MarshalJSON() ([]byte, error) {
	type wire Product
	if v.Collections == nil {
		v.Collections = []CollectionRef{}
	}
	return json.Marshal(wire(v))
}

func (v Order) MarshalJSON() ([]byte, error) {
	type wire Order
	if v.Lines == nil {
		v.Lines = []OrderLine{}
	}
	return json.Marshal(wire(v))
}
