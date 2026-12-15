package reviews

import (
	model "tabcommerce.io/domain/reviews"
	"tabcommerce.io/storefront/internal/modules/reviews"
)

type Input struct {
	// OrderNumber is the order as the shopper sees it (order-numbers.md); there is no order_id field,
	// so a body naming the order's internal id is refused (422).
	OrderNumber string  `json:"order_number,omitempty" maxLength:"64"`
	ProductID   int64   `json:"product_id" minimum:"0"`
	Token       string  `json:"token,omitempty" maxLength:"2048"`
	Rating      int     `json:"rating,omitempty" minimum:"0" maximum:"5"`
	Text        string  `json:"text,omitempty" maxLength:"5000"`
	Key         string  `json:"idempotency_key,omitempty" maxLength:"100"`
	Version     string  `json:"expected_version,omitempty" maxLength:"64"`
	MediaIDs    []int64 `json:"media_ids,omitempty" maxItems:"6"`
	Name        string  `json:"name,omitempty" maxLength:"200"`
	MIME        string  `json:"mime_type,omitempty" maxLength:"100"`
	Bytes       string  `json:"bytes,omitempty" maxLength:"27962028"`
	ID          int64   `json:"id,omitempty" minimum:"0"`
}
type Filter struct {
	ProductID int64 `json:"product_id" minimum:"1"`
	Page      int   `json:"page,omitempty" minimum:"0" maximum:"10000"`
	Rating    int   `json:"rating,omitempty" minimum:"0" maximum:"5"`
	MediaOnly bool  `json:"media_only,omitempty"`
}
type Context struct {
	Orders []Order `json:"orders"`
}
type Order struct {
	Number string       `json:"order_number"`
	Items  []model.Item `json:"items"`
}
type PrivateMedia struct {
	MIME  string `json:"mime_type"`
	Bytes string `json:"bytes"`
}

func (in Input) command() reviews.Input {
	return reviews.Input{OrderNumber: in.OrderNumber, ProductID: in.ProductID, Token: in.Token, Rating: in.Rating, Text: in.Text, Key: in.Key, Version: in.Version, MediaIDs: in.MediaIDs, Name: in.Name, MIME: in.MIME, Bytes: in.Bytes, ID: in.ID}
}
func contextDTO(in reviews.Context) Context {
	out := Context{Orders: []Order{}}
	for _, o := range in.Orders {
		out.Orders = append(out.Orders, Order{Number: o.Number, Items: o.Items})
	}
	return out
}
