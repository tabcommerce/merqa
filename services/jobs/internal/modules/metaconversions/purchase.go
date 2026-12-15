package metaconversions

type PurchaseLine struct {
	FeedIDs     map[string]string `json:"feed_ids,omitempty"`
	ProductID   int64             `json:"product_id"`
	VariationID int64             `json:"variation_id"`
	Quantity    int               `json:"quantity"`
	ItemPrice   float64           `json:"item_price"`
}
type Purchase struct {
	MarketingConsent bool              `json:"marketing_consent"`
	EventTime        int64             `json:"event_time"`
	EventSourceURL   string            `json:"event_source_url"`
	Currency         string            `json:"currency"`
	Value            float64           `json:"value"`
	Lines            []PurchaseLine    `json:"lines"`
	UserData         map[string]string `json:"user_data"`
}
