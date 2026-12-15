package shipping

// CertifiedPackage is assembled from an admitted store's resolved inputs. It
// deliberately has no store, URL, rate amount, or arbitrary plugin parameters.
type CertifiedPackage struct {
	Plugin      string             `json:"plugin"`
	InstanceID  int64              `json:"instance_id"`
	Items       []PackageItem      `json:"items"`
	Destination PackageDestination `json:"destination"`
	Currency    string             `json:"currency"`
	Decimals    int                `json:"decimals"`
}

type PackageItem struct {
	ProductID   int64 `json:"product_id"`
	VariationID int64 `json:"variation_id,omitempty"`
	Quantity    int64 `json:"quantity"`
	Subtotal    int64 `json:"subtotal"`
}

type PackageDestination struct {
	Country  string `json:"country"`
	State    string `json:"state,omitempty"`
	Postcode string `json:"postcode,omitempty"`
	City     string `json:"city,omitempty"`
}

type CertifiedRate struct {
	RateID string
	Amount int64 // minor units in the requested currency and scale, before shipping tax
}
