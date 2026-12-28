package analytics

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"tabcommerce.io/api/internal/http/identity"
	module "tabcommerce.io/api/internal/modules/analytics"
	platformhttp "tabcommerce.io/platform/http"
)

type commerceInput struct {
	Start string `query:"start" pattern:"^\\d{4}-\\d{2}-\\d{2}$"`
	End   string `query:"end" pattern:"^\\d{4}-\\d{2}-\\d{2}$"`
	Today bool   `query:"today" doc:"The shop's current day; not with start/end"`
}
type commerceOutput struct {
	Body platformhttp.Envelope[CommerceReport]
}

func (h *Handler) registerCommerce(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "getCommerceReport", Method: http.MethodGet, Path: "/api/v1/analytics/commerce", Summary: "Commerce report in shop currency and timezone", Tags: []string{"analytics"}, Errors: []int{400, 401, 403, 422, 502, 503, 504}}, h.commerce)
}
func (h *Handler) commerce(ctx context.Context, in *commerceInput) (*commerceOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.CommerceReport(ctx, store, module.ReportInput{Start: in.Start, End: in.End, Today: in.Today})
	if errors.Is(err, module.ErrReportRange) {
		return nil, platformhttp.NewHumaError(422, "invalid_report_range", err.Error())
	}
	if err != nil {
		return nil, mapError(err)
	}
	return &commerceOutput{Body: platformhttp.Data(reportDTO(out))}, nil
}
func totalsDTO(in module.CommerceTotals) CommerceTotals {
	return CommerceTotals{Sales: in.Sales, SalesBeforeRefunds: in.SalesBeforeRefunds, Refunds: in.Refunds, Orders: in.Orders, AverageOrderValue: in.AverageOrderValue, CommerceParts: CommerceParts(in.CommerceParts)}
}
func periodDTO(in module.CommercePeriod) CommercePeriod {
	out := CommercePeriod{Start: in.Start, End: in.End, Totals: totalsDTO(in.Totals), Customers: CommerceCustomers(in.Customers), Daily: make([]CommerceDay, 0, len(in.Daily)), Sessions: sessionsDTO(in.Sessions)}
	for _, g := range in.CurrencyGroups {
		out.CurrencyGroups = append(out.CurrencyGroups, CommerceCurrencyGroup(g))
	}
	for _, r := range in.RefundsByDate {
		out.RefundsByDate = append(out.RefundsByDate, CommerceRefundDay(r))
	}
	if in.Attribution != nil {
		a := in.Attribution
		rows := func(in []module.AttributionRow) []AttributionRow {
			out := make([]AttributionRow, 0, len(in))
			for _, r := range in {
				out = append(out, AttributionRow(r))
			}
			return out
		}
		out.Attribution = &AttributionReport{Model: a.Model, WindowDays: a.WindowDays, AttributedOrders: a.AttributedOrders, UnknownOrders: a.UnknownOrders, Channels: rows(a.Channels), Sources: rows(a.Sources), Campaigns: rows(a.Campaigns)}
	}
	for _, day := range in.Daily {
		out.Daily = append(out.Daily, CommerceDay{Date: day.Date, Sales: day.Sales, Orders: day.Orders, AverageOrderValue: day.AverageOrderValue, CommerceParts: CommerceParts(day.CommerceParts)})
	}
	for _, h := range in.Hourly {
		out.Hourly = append(out.Hourly, CommerceHour{Hour: h.Hour, Sales: h.Sales, Orders: h.Orders, AverageOrderValue: h.AverageOrderValue, CommerceParts: CommerceParts(h.CommerceParts)})
	}
	return out
}
func sessionsDTO(in *module.SessionPeriod) *SessionPeriod {
	if in == nil {
		return nil
	}
	rows := func(in []module.SessionBreakdown) []SessionBreakdown {
		out := make([]SessionBreakdown, 0, len(in))
		for _, r := range in {
			out = append(out, SessionBreakdown(r))
		}
		return out
	}
	out := &SessionPeriod{Totals: SessionCounts(in.Totals), Complete: in.Complete, Daily: make([]SessionDay, 0, len(in.Daily)),
		Channels: rows(in.Channels), Sources: rows(in.Sources), LandingPages: rows(in.LandingPages), Devices: rows(in.Devices), Countries: rows(in.Countries)}
	for _, d := range in.Daily {
		out.Daily = append(out.Daily, SessionDay(d))
	}
	for _, h := range in.Hourly {
		out.Hourly = append(out.Hourly, SessionHour(h))
	}
	return out
}
func reportDTO(in module.CommerceReport) CommerceReport {
	out := CommerceReport{Currency: in.Currency, Decimals: in.Decimals, Timezone: in.Timezone, Today: in.Today, GeneratedAt: in.GeneratedAt, Current: periodDTO(in.Current), Previous: periodDTO(in.Previous), ProductSalesTotal: in.ProductSalesTotal, Products: make([]CommerceProduct, 0, len(in.Products)), LowStock: make([]CommerceStock, 0, len(in.LowStock)), LowStockTotal: in.LowStockTotal,
		SessionsSince: in.SessionsSince, ConversionsSince: in.ConversionsSince, SessionsDropped: in.SessionsDropped}
	for _, p := range in.Products {
		out.Products = append(out.Products, CommerceProduct(p))
	}
	for _, p := range in.LowStock {
		out.LowStock = append(out.LowStock, CommerceStock(p))
	}
	return out
}
