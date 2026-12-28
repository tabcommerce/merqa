package analytics

// Transport DTOs; generated Admin API types are derived here.
type CommerceTotals struct {
	Sales              int64  `json:"sales"`
	SalesBeforeRefunds int64  `json:"sales_before_refunds"`
	Refunds            int64  `json:"refunds"`
	Orders             int64  `json:"orders"`
	AverageOrderValue  *int64 `json:"average_order_value"`
	CommerceParts
}

// CommerceParts is Shopify's sales breakdown: gross sales - discounts -
// returns = net sales; + shipping + taxes = total sales, exactly. Absent only
// from an hour that has not happened yet.
type CommerceParts struct {
	GrossSales *int64 `json:"gross_sales,omitempty" doc:"Selected sales before refunds, less shipping and taxes, plus discounts (includes fees)"`
	Discounts  *int64 `json:"discounts,omitempty" doc:"Order discounts, excluding tax"`
	Returns    *int64 `json:"returns,omitempty" doc:"Deducted refunds, excluding tax; 0 when refunds are not deducted"`
	Shipping   *int64 `json:"shipping,omitempty" doc:"Shipping charges, excluding tax"`
	Taxes      *int64 `json:"taxes,omitempty" doc:"Order and shipping tax less refunded tax; 0 when taxes are excluded"`
}

type CommerceDay struct {
	AverageOrderValue *int64 `json:"average_order_value" required:"false" nullable:"true" doc:"Average in shop minor units across orders included in sales. Null if none qualify."`
	Date              string `json:"date"`
	Sales             int64  `json:"sales"`
	Orders            int64  `json:"orders"`
	CommerceParts
}

type CommerceCustomers struct {
	New           int64 `json:"new"`
	Returning     int64 `json:"returning"`
	UnknownOrders int64 `json:"unknown_orders"`
}

type CommerceCurrencyGroup struct {
	Currency string `json:"currency"`
	Decimals int    `json:"decimals"`
	Unknown  bool   `json:"unknown_basis"`
	Orders   int64  `json:"orders"`
	Sales    int64  `json:"sales"`
	Refunds  int64  `json:"refunds"`
}

type CommerceRefundDay struct {
	Date     string `json:"date" doc:"Shop-local posting date"`
	Currency string `json:"currency"`
	Decimals int    `json:"decimals"`
	Unknown  bool   `json:"unknown_basis" doc:"Original tender reported because the accounting currency is unknown"`
	Amount   int64  `json:"amount" doc:"Refunded amount in this group's minor units"`
	Count    int64  `json:"count" doc:"Number of posted refund receipts"`
}

type CommercePeriod struct {
	CurrencyGroups []CommerceCurrencyGroup `json:"currency_groups,omitempty" doc:"Other frozen accounting units and unknown-basis original tender subtotals, excluded from main sales."`
	RefundsByDate  []CommerceRefundDay     `json:"refunds_by_date,omitempty" doc:"Refunds by posting date and frozen accounting unit, separate from order-date sales."`
	Attribution    *AttributionReport      `json:"attribution,omitempty"`
	Start          string                  `json:"start"`
	End            string                  `json:"end"`
	Totals         CommerceTotals          `json:"totals"`
	Daily          []CommerceDay           `json:"daily"`
	Customers      CommerceCustomers       `json:"customers"`
	Hourly         []CommerceHour          `json:"hourly,omitempty" doc:"Single-day reports only: 24 shop-local hours; hours after now are null"`
	Sessions       *SessionPeriod          `json:"sessions,omitempty" doc:"First-party sessions; absent when the store holds no counts at all"`
}

type CommerceHour struct {
	AverageOrderValue *int64 `json:"average_order_value" required:"false" nullable:"true" doc:"Average in shop minor units across orders included in sales. Null if none qualify."`
	Hour              int    `json:"hour" minimum:"0" maximum:"23"`
	Sales             *int64 `json:"sales"`
	Orders            *int64 `json:"orders"`
	CommerceParts
}

type SessionHour struct {
	Hour              int    `json:"hour" minimum:"0" maximum:"23"`
	Sessions          *int64 `json:"sessions"`
	CartSessions      *int64 `json:"cart_sessions"`
	CheckoutSessions  *int64 `json:"checkout_sessions"`
	ConvertedSessions *int64 `json:"converted_sessions" doc:"Sessions that resulted in an order, at most sessions; null before conversion counting started"`
}

type SessionCounts struct {
	Sessions          int64  `json:"sessions"`
	CartSessions      int64  `json:"cart_sessions"`
	CheckoutSessions  int64  `json:"checkout_sessions"`
	ConvertedSessions *int64 `json:"converted_sessions" doc:"Converted sessions on the period's counted days, at most sessions; null when none was counted"`
}

type SessionDay struct {
	Date              string `json:"date"`
	Sessions          *int64 `json:"sessions" doc:"Null before sessions_since"`
	CartSessions      *int64 `json:"cart_sessions"`
	CheckoutSessions  *int64 `json:"checkout_sessions"`
	ConvertedSessions *int64 `json:"converted_sessions" doc:"Sessions that resulted in an order, at most sessions; null before conversion counting started"`
}

type SessionBreakdown struct {
	Key               string `json:"key"`
	Sessions          int64  `json:"sessions"`
	CartSessions      int64  `json:"cart_sessions"`
	CheckoutSessions  int64  `json:"checkout_sessions"`
	ConvertedSessions *int64 `json:"converted_sessions" doc:"Converted sessions, at most sessions; null while conversions are not counted"`
}

type SessionPeriod struct {
	Totals       SessionCounts      `json:"totals"`
	Complete     bool               `json:"complete" doc:"Counts cover the whole period"`
	Daily        []SessionDay       `json:"daily"`
	Hourly       []SessionHour      `json:"hourly,omitempty" doc:"Single-day reports only"`
	Channels     []SessionBreakdown `json:"channels"`
	Sources      []SessionBreakdown `json:"sources"`
	LandingPages []SessionBreakdown `json:"landing_pages"`
	Devices      []SessionBreakdown `json:"devices"`
	Countries    []SessionBreakdown `json:"countries"`
}

type CommerceProduct struct {
	ProductID   int64   `json:"product_id"`
	VariationID int64   `json:"variation_id"`
	Name        string  `json:"name"`
	Quantity    float64 `json:"quantity"`
	Sales       int64   `json:"sales"`
}

type CommerceStock struct {
	ProductID int64   `json:"product_id"`
	ParentID  int64   `json:"parent_id"`
	Name      string  `json:"name"`
	Quantity  float64 `json:"quantity"`
	Threshold float64 `json:"threshold"`
}

type CommerceReport struct {
	Currency          string            `json:"currency"`
	Decimals          int               `json:"decimals"`
	Timezone          string            `json:"timezone"`
	Today             string            `json:"today"`
	GeneratedAt       string            `json:"generated_at"`
	Current           CommercePeriod    `json:"current"`
	Previous          CommercePeriod    `json:"previous"`
	Products          []CommerceProduct `json:"products"`
	ProductSalesTotal int64             `json:"product_sales_total" doc:"Sales across all product lines before the top 50 cutoff, including item taxes and deducting allocated refunds, in shop minor units."`
	LowStock          []CommerceStock   `json:"low_stock"`
	LowStockTotal     int64             `json:"low_stock_total"`
	SessionsSince     *string           `json:"sessions_since" doc:"First shop day with first-party session counts"`
	ConversionsSince  *string           `json:"conversions_since" doc:"First shop day converted sessions were counted; null while conversions are not counted"`
	SessionsDropped   int64             `json:"sessions_dropped" doc:"Sessions in the current period dropped before they were stored"`
}

type AttributionReport struct {
	Model            string           `json:"model"`
	WindowDays       int              `json:"window_days"`
	AttributedOrders int64            `json:"attributed_orders"`
	UnknownOrders    int64            `json:"unknown_orders"`
	Channels         []AttributionRow `json:"channels"`
	Sources          []AttributionRow `json:"sources"`
	Campaigns        []AttributionRow `json:"campaigns"`
}
type AttributionRow struct {
	AverageOrderValue *int64 `json:"average_order_value" required:"false" nullable:"true" doc:"Average in shop minor units across orders included in sales. Null if none qualify."`
	Key               string `json:"key"`
	Orders            int64  `json:"orders"`
	Sales             int64  `json:"sales"`
}
