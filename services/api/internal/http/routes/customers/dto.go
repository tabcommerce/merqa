package customers

import (
	"tabcommerce.io/api/internal/modules/customers"
	platformhttp "tabcommerce.io/platform/http"
)

type Customer customers.Customer
type CustomerSummary customers.CustomerSummary
type CustomerProfile customers.Profile
type CustomerProfileInput customers.ProfileInput
type CustomerWorkspaceResult customers.WorkspaceResult
type CustomerSegments customers.CustomerSegments
type CustomerSegmentsInput customers.SegmentsInput
type CustomerBulkTagsInput customers.BulkTagsInput
type CustomerBulkTagsResult customers.BulkTagsResult
type CustomerExportInput customers.ExportInput
type CustomerExport customers.CustomerExport

type profileOutput struct {
	Body platformhttp.Envelope[CustomerProfile]
}
type profileInput struct {
	ID   string `path:"customer_id" minLength:"4" maxLength:"400"`
	Body CustomerProfileInput
}
type workspaceOutput struct {
	Body platformhttp.Envelope[CustomerWorkspaceResult]
}
type segmentsOutput struct {
	Body platformhttp.Envelope[CustomerSegments]
}
type segmentsInput struct{ Body CustomerSegmentsInput }
type bulkTagsInput struct{ Body CustomerBulkTagsInput }
type bulkTagsOutput struct {
	Body platformhttp.Envelope[CustomerBulkTagsResult]
}
type exportInput struct{ Body CustomerExportInput }
type exportOutput struct {
	Body platformhttp.Envelope[CustomerExport]
}
type workspaceInput struct {
	OrderBy         string `query:"orderby" enum:"last_order_at,name,email,orders_count,total_spent" default:"last_order_at"`
	Order           string `query:"order" enum:"asc,desc" default:"desc"`
	Page            int    `query:"page" minimum:"1" maximum:"100000" default:"1"`
	PerPage         int    `query:"per_page" minimum:"1" maximum:"100" default:"25"`
	Q               string `query:"q" maxLength:"200"`
	Country         string `query:"country" pattern:"^[A-Z]{2}$"`
	Registered      string `query:"registered" enum:"account,guest"`
	Consent         string `query:"consent" enum:"not_subscribed,pending,subscribed,unsubscribed"`
	Tag             string `query:"tag" maxLength:"40"`
	MinOrders       string `query:"min_orders" pattern:"^\\d{1,9}$"`
	MinSpent        string `query:"min_spent" pattern:"^\\d{1,12}(\\.\\d{1,4})?$"`
	LastOrderBefore string `query:"last_order_before" pattern:"^\\d{4}-\\d{2}-\\d{2}$"`
}
