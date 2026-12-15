// Package reviews defines the native Woo review wire data used by API, Jobs and Storefront.
package reviews

import "encoding/json"

type Media struct {
	ID   int64  `json:"id"`
	MIME string `json:"mime_type"`
	Name string `json:"name"`
	Size int64  `json:"size"`
	URL  string `json:"url"`
}
type Reply struct {
	CreatedAt string `json:"created_at,omitempty" format:"date-time"`
	ID        int64  `json:"id"`
	Text      string `json:"text"`
	Reviewer  string `json:"reviewer"`
}
type Review struct {
	ID          int64  `json:"id"`
	ProductID   int64  `json:"product_id"`
	ProductName string `json:"product_name"`
	Reviewer    string `json:"reviewer"`
	Title       string `json:"title,omitempty"`
	Text        string `json:"text"`
	Rating      int    `json:"rating"`
	Verified    bool   `json:"verified"`
	// Customer: the Admin can open this reviewer's customer record (merchant views only).
	Customer  bool    `json:"customer,omitempty"`
	CreatedAt string  `json:"created_at"`
	Media     []Media `json:"media"`
	Replies   []Reply `json:"replies"`
	Status    string  `json:"status,omitempty"`
	Version   string  `json:"version,omitempty"`
}

// UnmarshalJSON reads a status that is not a string as empty: Bridge releases before 2026-11-28
// answer false for a review of a trashed product, and one such review must not fail a whole order
// page, invitation list or invitation scan (product-reviews.md "Private review status").
func (r *Review) UnmarshalJSON(data []byte) error {
	type plain Review
	var in struct {
		*plain
		Status json.RawMessage `json:"status"`
	}
	in.plain = (*plain)(r)
	if err := json.Unmarshal(data, &in); err != nil {
		return err
	}
	r.Status = ""
	if len(in.Status) > 0 && in.Status[0] == '"' {
		return json.Unmarshal(in.Status, &r.Status)
	}
	return nil
}

type List struct {
	Items          []Review       `json:"items"`
	Total          int            `json:"total"`
	Page           int            `json:"page"`
	Pages          int            `json:"pages"`
	Average        float64        `json:"average"`
	RatingCounts   map[string]int `json:"rating_counts"`
	ReviewsAllowed bool           `json:"reviews_allowed"`
}
type Item struct {
	ProductID      int64   `json:"product_id"`
	Name           string  `json:"name"`
	Image          string  `json:"image"`
	ReviewsAllowed bool    `json:"reviews_allowed"`
	Published      bool    `json:"published"`
	Quantity       int     `json:"quantity"`
	Review         *Review `json:"review"`
}

// Purchase is confidential Bridge data. Never return it from a public route.
type Purchase struct {
	OrderID int64 `json:"order_id"`
	// Number is the order number the shopper sees (order-numbers.md), the only order name the
	// Storefront may pass on to browsers.
	Number      string     `json:"number,omitempty"`
	CustomerID  int64      `json:"customer_id"`
	Email       string     `json:"email"`
	Name        string     `json:"name"`
	Status      string     `json:"status"`
	CompletedAt int64      `json:"completed_at"`
	Binding     string     `json:"binding"`
	Items       []Item     `json:"items"`
	Orders      []Purchase `json:"orders,omitempty"`
}
type Mail struct {
	OrderID int64  `json:"order_id"`
	Binding string `json:"binding"`
	Key     string `json:"idempotency_key"`
	URL     string `json:"url"`
	Subject string `json:"subject"`
	Message string `json:"message"`
	// Template is review_invitation (default) or review_reminder.
	Template string `json:"template,omitempty"`
	// Unsubscribe is the customer's link to stop review emails (same token as URL).
	Unsubscribe string `json:"unsubscribe_url,omitempty"`
}
type Receipt struct {
	Key   string `json:"idempotency_key"`
	State string `json:"state"`
}

// InvitationPolicy is persisted only in Woo; platform rows retain keys/cursors.
type InvitationPolicy struct {
	Enabled   bool  `json:"enabled"`
	DelayDays int32 `json:"delay_days"`
	Version   int64 `json:"version"`
	EnabledAt int64 `json:"enabled_at"`
	// ReminderDays sends one reminder that many days after the first invitation (0: off).
	ReminderDays int32 `json:"reminder_days"`
}
