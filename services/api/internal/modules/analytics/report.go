package analytics

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

var ErrReportRange = errors.New("choose valid start and end dates, no more than 366 days apart")

type ReportInput struct {
	// Total sales always include taxes and deduct refunds (commerce-analytics.md, as on Shopify).
	Start string `json:"start"`
	End   string `json:"end"`
	// Today selects the shop's current day; it excludes explicit dates.
	Today bool `json:"today"`
}

func validateReportRange(in ReportInput) error {
	if in.Start == "" && in.End == "" {
		return nil
	}
	if in.Today {
		return ErrReportRange
	}
	start, e1 := time.Parse(time.DateOnly, in.Start)
	end, e2 := time.Parse(time.DateOnly, in.End)
	if e1 != nil || e2 != nil || end.Before(start) || end.Sub(start) > 365*24*time.Hour {
		return ErrReportRange
	}
	return nil
}

// CommerceReport is the store's order report with its first-party sessions (packages/contracts/commerce-analytics.md).
func (s *Service) CommerceReport(ctx context.Context, store uuid.UUID, in ReportInput) (CommerceReport, error) {
	if err := validateReportRange(in); err != nil {
		return CommerceReport{}, err
	}
	out, err := s.orderReport(ctx, store, in)
	if err != nil {
		return CommerceReport{}, err
	}
	if err := s.reportSessions(ctx, store, &out); err != nil {
		return CommerceReport{}, err
	}
	start, e1 := time.Parse(time.DateOnly, out.Current.Start)
	end, e2 := time.Parse(time.DateOnly, out.Current.End)
	if e1 != nil || e2 != nil {
		return CommerceReport{}, errFacts
	}
	out.SessionsDropped, err = sqlc.New(s.deps.DB).SessionsDroppedBetween(ctx, sqlc.SessionsDroppedBetweenParams{StartDay: pgtype.Date{Time: start, Valid: true}, EndDay: pgtype.Date{Time: end, Valid: true}})
	if err != nil {
		return CommerceReport{}, err
	}
	return out, nil
}

type CommerceTotals struct {
	Sales              int64  `json:"sales"`
	SalesBeforeRefunds int64  `json:"sales_before_refunds"`
	Refunds            int64  `json:"refunds"`
	Orders             int64  `json:"orders"`
	AverageOrderValue  *int64 `json:"average_order_value"`
	CommerceParts
}

// CommerceParts is the sales breakdown (packages/contracts/commerce-analytics.md): gross sales - discounts -
// returns + shipping + taxes = sales. Nil only for an hour that has not happened yet.
type CommerceParts struct {
	GrossSales *int64 `json:"gross_sales,omitempty"`
	Discounts  *int64 `json:"discounts,omitempty"`
	Returns    *int64 `json:"returns,omitempty"`
	Shipping   *int64 `json:"shipping,omitempty"`
	Taxes      *int64 `json:"taxes,omitempty"`
}

type CommerceDay struct {
	AverageOrderValue *int64 `json:"average_order_value"`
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

// CommerceCurrencyGroup isolates earlier accounting units and imports whose
// original tender is known but whose accounting basis is missing.
type CommerceCurrencyGroup struct {
	Currency string `json:"currency"`
	Decimals int    `json:"decimals"`
	Unknown  bool   `json:"unknown_basis"`
	Orders   int64  `json:"orders"`
	Sales    int64  `json:"sales"`
	Refunds  int64  `json:"refunds"`
}

// CommerceRefundDay counts posted receipts independently of order-date sales.
type CommerceRefundDay struct {
	Date     string `json:"date"`
	Currency string `json:"currency"`
	Decimals int    `json:"decimals"`
	Unknown  bool   `json:"unknown_basis"`
	Amount   int64  `json:"amount"`
	Count    int64  `json:"count"`
}

type CommercePeriod struct {
	CurrencyGroups []CommerceCurrencyGroup `json:"currency_groups,omitempty"`
	RefundsByDate  []CommerceRefundDay     `json:"refunds_by_date,omitempty"`
	Attribution    *AttributionReport      `json:"attribution,omitempty"`
	Start          string                  `json:"start"`
	End            string                  `json:"end"`
	Totals         CommerceTotals          `json:"totals"`
	Daily          []CommerceDay           `json:"daily"`
	Customers      CommerceCustomers       `json:"customers"`
	// Hourly is present for single-day reports only; future hours are nil.
	Hourly []CommerceHour `json:"hourly,omitempty"`
	// Sessions is nil when the store holds no first-party session counts at all.
	Sessions *SessionPeriod `json:"sessions"`
}

type CommerceHour struct {
	AverageOrderValue *int64 `json:"average_order_value"`
	Hour              int    `json:"hour"`
	Sales             *int64 `json:"sales"`
	Orders            *int64 `json:"orders"`
	CommerceParts
}

type SessionHour struct {
	Hour              int    `json:"hour"`
	Sessions          *int64 `json:"sessions"`
	CartSessions      *int64 `json:"cart_sessions"`
	CheckoutSessions  *int64 `json:"checkout_sessions"`
	ConvertedSessions *int64 `json:"converted_sessions"`
}

// First-party sessions (packages/contracts/commerce-analytics.md).
type SessionCounts struct {
	Sessions          int64  `json:"sessions"`
	CartSessions      int64  `json:"cart_sessions"`
	CheckoutSessions  int64  `json:"checkout_sessions"`
	ConvertedSessions *int64 `json:"converted_sessions"`
}

// SessionDay counts are nil for days before collection started.
type SessionDay struct {
	Date              string `json:"date"`
	Sessions          *int64 `json:"sessions"`
	CartSessions      *int64 `json:"cart_sessions"`
	CheckoutSessions  *int64 `json:"checkout_sessions"`
	ConvertedSessions *int64 `json:"converted_sessions"`
}

type SessionBreakdown struct {
	Key               string `json:"key"`
	Sessions          int64  `json:"sessions"`
	CartSessions      int64  `json:"cart_sessions"`
	CheckoutSessions  int64  `json:"checkout_sessions"`
	ConvertedSessions *int64 `json:"converted_sessions"`
}

type SessionPeriod struct {
	Totals       SessionCounts      `json:"totals"`
	Complete     bool               `json:"complete"`
	Daily        []SessionDay       `json:"daily"`
	Hourly       []SessionHour      `json:"hourly,omitempty"`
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
	// SessionsSince is the first shop day with counts. SessionsDropped counts
	// the current period's sessions that were dropped before they were stored.
	SessionsSince *string `json:"sessions_since"`
	// ConversionsSince is the first shop day converted sessions were counted.
	ConversionsSince *string `json:"conversions_since"`
	SessionsDropped  int64   `json:"sessions_dropped"`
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
	AverageOrderValue *int64 `json:"average_order_value"`
	Key               string `json:"key"`
	Orders            int64  `json:"orders"`
	Sales             int64  `json:"sales"`
}

// SalesPeriod excludes session, attribution and inventory information. The owner
// can grant order reports without granting any store analytics or stock access.
type SalesPeriod struct {
	CurrencyGroups []CommerceCurrencyGroup `json:"currency_groups,omitempty"`
	Start          string                  `json:"start"`
	End            string                  `json:"end"`
	Totals         CommerceTotals          `json:"totals"`
	Daily          []CommerceDay           `json:"daily"`
	Hourly         []CommerceHour          `json:"hourly,omitempty"`
	Customers      CommerceCustomers       `json:"customers"`
}
type SalesReport struct {
	Currency    string            `json:"currency"`
	Decimals    int               `json:"decimals"`
	Timezone    string            `json:"timezone"`
	GeneratedAt string            `json:"generated_at"`
	Current     SalesPeriod       `json:"current"`
	Previous    SalesPeriod       `json:"previous"`
	Products    []CommerceProduct `json:"products"`
}

func (s *Service) Sales(ctx context.Context, store uuid.UUID, in ReportInput) (SalesReport, error) {
	if err := validateReportRange(in); err != nil {
		return SalesReport{}, err
	}
	report, err := s.orderReport(ctx, store, in)
	if err != nil {
		return SalesReport{}, err
	}
	period := func(p CommercePeriod) SalesPeriod {
		return SalesPeriod{CurrencyGroups: p.CurrencyGroups, Start: p.Start, End: p.End, Totals: p.Totals, Daily: p.Daily, Hourly: p.Hourly, Customers: p.Customers}
	}
	return SalesReport{report.Currency, report.Decimals, report.Timezone, report.GeneratedAt, period(report.Current), period(report.Previous), report.Products}, nil
}
