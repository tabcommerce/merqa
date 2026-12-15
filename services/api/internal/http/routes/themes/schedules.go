package themes

import (
	"context"
	"errors"
	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/themes"
	platformhttp "tabcommerce.io/platform/http"
)

type ThemeScheduleRequest themes.ScheduleRequest
type ThemeSchedule themes.ScheduledPublication
type scheduleInput struct {
	ThemeID uuid.UUID `path:"theme_id"`
	Body    ThemeScheduleRequest
}
type scheduleOutput struct {
	Body platformhttp.Envelope[ThemeSchedule]
}
type scheduleListOutput struct {
	Body platformhttp.Envelope[[]ThemeSchedule]
}

func (h *Handler) registerSchedules(api huma.API) {
	op := func(id, method, path string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: "/api/v1/themes" + path, Tags: []string{"themes"}, MaxBodyBytes: 16384, Errors: []int{401, 403, 404, 409, 422}, Middlewares: huma.Middlewares{func(c huma.Context, next func(huma.Context)) {
			c.SetHeader("Cache-Control", "private, no-store")
			next(c)
		}}}
	}
	huma.Register(api, op("scheduleThemePublication", "POST", "/{theme_id}/schedule"), h.scheduleCreate)
	huma.Register(api, op("listThemeSchedules", "GET", "/schedules"), h.scheduleList)
	huma.Register(api, op("getThemeSchedule", "GET", "/schedules/{operation_id}"), h.scheduleGet)
	huma.Register(api, op("cancelThemeSchedule", "POST", "/schedules/{operation_id}/cancel"), h.scheduleCancel)
}
func scheduleError(e error) error {
	if errors.Is(e, themes.ErrScheduleTime) {
		return platformhttp.NewHumaError(422, "theme_schedule_time", e.Error())
	}
	if errors.Is(e, themes.ErrSchedulePending) {
		return platformhttp.NewHumaError(409, "theme_schedule_pending", e.Error())
	}
	return MapError(e)
}
func (h *Handler) scheduleCreate(ctx context.Context, in *scheduleInput) (*scheduleOutput, error) {
	store, e := identity.Store(ctx)
	if e != nil {
		return nil, e
	}
	r, e := h.themes.SchedulePublication(ctx, store, in.ThemeID, themes.ScheduleRequest(in.Body))
	if e != nil {
		return nil, scheduleError(e)
	}
	return &scheduleOutput{Body: platformhttp.Data(ThemeSchedule(r))}, nil
}
func (h *Handler) scheduleList(ctx context.Context, _ *struct{}) (*scheduleListOutput, error) {
	store, e := identity.Store(ctx)
	if e != nil {
		return nil, e
	}
	rows, e := h.themes.ScheduleList(ctx, store)
	if e != nil {
		return nil, MapError(e)
	}
	out := make([]ThemeSchedule, 0, len(rows))
	for _, r := range rows {
		out = append(out, ThemeSchedule(r))
	}
	return &scheduleListOutput{Body: platformhttp.Data(out)}, nil
}
func (h *Handler) scheduleGet(ctx context.Context, in *publicationInput) (*scheduleOutput, error) {
	store, e := identity.Store(ctx)
	if e != nil {
		return nil, e
	}
	r, e := h.themes.ScheduleStatus(ctx, store, in.OperationID)
	if e != nil {
		return nil, MapError(e)
	}
	return &scheduleOutput{Body: platformhttp.Data(ThemeSchedule(r))}, nil
}
func (h *Handler) scheduleCancel(ctx context.Context, in *publicationInput) (*scheduleOutput, error) {
	store, e := identity.Store(ctx)
	if e != nil {
		return nil, e
	}
	r, e := h.themes.CancelSchedule(ctx, store, in.OperationID)
	if e != nil {
		return nil, MapError(e)
	}
	return &scheduleOutput{Body: platformhttp.Data(ThemeSchedule(r))}, nil
}
