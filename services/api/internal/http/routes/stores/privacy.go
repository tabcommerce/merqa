package stores

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/accounts"
	"tabcommerce.io/api/internal/modules/stores"
	platformhttp "tabcommerce.io/platform/http"
)

// maxConcurrentArchiveReads bounds the archive volumes (at most 8 MiB each)
// this process verifies in memory before it releases them.
const maxConcurrentArchiveReads = 8

// ExitArchive is the store's one persistent exit archive.
type ExitArchive struct {
	RequestID      uuid.UUID  `json:"request_id" doc:"Names this request in object downloads; a newer request replaces it"`
	State          string     `json:"state" enum:"requested,building,ready,withdrawn"`
	Reason         string     `json:"reason" enum:",erasure,expired,failed" doc:"Why a withdrawn archive is gone; empty otherwise"`
	RequestedAt    time.Time  `json:"requested_at"`
	ReadyAt        *time.Time `json:"ready_at" nullable:"true"`
	ExpiresAt      *time.Time `json:"expires_at" nullable:"true" doc:"Downloads stop here; request the archive again afterwards"`
	ManifestSHA256 string     `json:"manifest_sha256" doc:"Hex SHA-256 of manifest.json, which lists every volume with its length and digest; empty until ready"`
	Bytes          int64      `json:"bytes"`
	Files          int        `json:"files" doc:"Objects in the archive, manifest.json included"`
}

type exitArchiveOutput struct {
	Body platformhttp.Envelope[ExitArchive]
}

type exitArchiveObjectInput struct {
	RequestID string `path:"request_id" format:"uuid"`
	Name      string `path:"name" maxLength:"128" doc:"manifest.json, or a volume name listed in it"`
}

// PrivacyErasure is one durable erasure request for one data subject.
type PrivacyErasure struct {
	ID          uuid.UUID  `json:"id"`
	State       string     `json:"state" enum:"pending,erasing,purging,completed" doc:"purging: every matching row is erased and private objects that held a copy are being deleted. completed: those objects are confirmed deleted"`
	Email       string     `json:"email" doc:"Empty when the request named none, and once completed"`
	CustomerID  string     `json:"customer_id" doc:"Decimal customer ID; empty when the request named none, and once completed"`
	RequestedAt time.Time  `json:"requested_at"`
	ErasedAt    *time.Time `json:"erased_at" nullable:"true" doc:"When the last matching row was erased"`
	CompletedAt *time.Time `json:"completed_at" nullable:"true" doc:"When the last private copy was confirmed deleted"`
	Retrying    bool       `json:"retrying" doc:"The last attempt failed; the platform keeps retrying"`
}

type erasureInput struct {
	Body struct {
		Email      string `json:"email,omitempty" maxLength:"254" doc:"The data subject's email address"`
		CustomerID string `json:"customer_id,omitempty" pattern:"^[1-9][0-9]{0,18}$" doc:"The data subject's customer ID in this store, as a decimal string"`
	}
}

type erasureIDInput struct {
	ID string `path:"id" format:"uuid"`
}

type erasureOutput struct {
	Body platformhttp.Envelope[PrivacyErasure]
}

type erasuresOutput struct {
	Body platformhttp.Envelope[[]PrivacyErasure]
}

const ownerOnlyNote = " Owner only: the signed-in user must be an owner of the store when the request is served, whatever role or permission the session carries."

func (h *Handler) registerExitArchive(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "getStoreExitArchive", Method: http.MethodGet, Path: "/api/v1/store/exit-archive",
		Summary:     "Read the store's exit archive request",
		Description: "The store has one archive at a time. Data is null until an owner requests one." + ownerOnlyNote,
		Tags:        []string{"stores"}, Errors: []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound},
	}, h.exitArchiveStatus)
	huma.Register(api, huma.Operation{
		OperationID: "requestStoreExitArchive", Method: http.MethodPost, Path: "/api/v1/store/exit-archive",
		Summary:     "Request a complete exit archive of the store",
		Description: "Queues a private archive of the store's platform data, built in the background and kept for 24 hours. A request already queued or being built, and an archive generated in the last ten minutes, are returned as they are. Plan, pause and exit state do not prevent it. Erasing personal data withdraws the archive; request it again." + ownerOnlyNote,
		Tags:        []string{"stores"}, DefaultStatus: http.StatusAccepted,
		Errors: []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusServiceUnavailable},
	}, h.exitArchiveRequest)
	huma.Register(api, huma.Operation{
		OperationID: "downloadStoreExitArchiveObject", Method: http.MethodGet, Path: "/api/v1/store/exit-archive/{request_id}/objects/{name}",
		Summary:     "Download one object of the store's current exit archive",
		Description: "Download manifest.json first; it lists each volume's name, length and SHA-256. Every object is authorized by its own call and verified against its record before any byte is sent. No link or storage key is issued. 404 exit_archive_not_found for anything that is not an object of this store's current, unexpired archive, including after it was withdrawn or replaced." + ownerOnlyNote,
		Tags:        []string{"stores"},
		Errors:      []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable},
		Responses: map[string]*huma.Response{
			"200": {
				Description: "The object's exact bytes; X-Merqa-Content-Sha256 carries their hex SHA-256",
				Content:     map[string]*huma.MediaType{"application/octet-stream": {Schema: &huma.Schema{Type: "string", Format: "binary"}}},
			},
		},
	}, h.exitArchiveObject)
}

func (h *Handler) registerErasures(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "listPrivacyErasures", Method: http.MethodGet, Path: "/api/v1/store/privacy/erasures",
		Summary: "The store's latest personal data erasure requests", Description: "Newest first, at most 50." + ownerOnlyNote,
		Tags: []string{"stores"}, Errors: []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound},
	}, h.erasureList)
	huma.Register(api, huma.Operation{
		OperationID: "requestPrivacyErasure", Method: http.MethodPost, Path: "/api/v1/store/privacy/erasures",
		Summary:     "Erase one person's data held by the platform for this store",
		Description: "Names the person by email address, by the store's customer ID, or both. The request is durable: the platform erases matching App Data rows, reviews and the customer's account in the background, withdraws the exit archive, and reports completed only after every private object that held a copy is confirmed deleted. Asking again while that person's erasure is open returns the open request. 429 erasure_requests_limit at 100 open requests." + ownerOnlyNote,
		Tags:        []string{"stores"}, DefaultStatus: http.StatusAccepted,
		Errors: []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity, http.StatusTooManyRequests},
	}, h.erasureRequest)
	huma.Register(api, huma.Operation{
		OperationID: "getPrivacyErasure", Method: http.MethodGet, Path: "/api/v1/store/privacy/erasures/{id}",
		Summary: "Read one erasure request's progress", Description: ownerOnlyNote,
		Tags: []string{"stores"}, Errors: []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound},
	}, h.erasureStatus)
}

// owner is the first of two checks: the session must be the store's owner.
// The statements behind every operation here check the membership again.
func owner(ctx context.Context) (accounts.Access, error) {
	access, err := identity.Access(ctx)
	if err != nil {
		return accounts.Access{}, err
	}
	if access.Role != "owner" {
		return accounts.Access{}, platformhttp.NewHumaError(http.StatusForbidden, "owner_required", "Only the store's owner can do this.")
	}
	return access, nil
}

func (h *Handler) privacyError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, stores.ErrArchiveNotFound):
		return platformhttp.NewHumaError(http.StatusNotFound, "exit_archive_not_found", "This store has no such exit archive.")
	case errors.Is(err, stores.ErrArchiveUnavailable):
		return platformhttp.NewHumaError(http.StatusServiceUnavailable, "exit_archive_unavailable", "Exit archives are not available on this installation.")
	case errors.Is(err, stores.ErrArchiveCorrupt):
		h.logger.ErrorContext(ctx, "exit archive object differs from its record")
		return platformhttp.NewHumaError(http.StatusBadGateway, "exit_archive_integrity_failed", "This archive can't be downloaded. Request a new one.")
	case errors.Is(err, stores.ErrErasureNotFound):
		return platformhttp.NewHumaError(http.StatusNotFound, "privacy_erasure_not_found", "This store has no such erasure request.")
	case errors.Is(err, stores.ErrErasureSubject):
		return platformhttp.NewHumaError(http.StatusUnprocessableEntity, "invalid_erasure_subject", "Enter the person's email address, their customer ID, or both.")
	case errors.Is(err, stores.ErrErasureBusy):
		return platformhttp.NewHumaError(http.StatusTooManyRequests, "erasure_requests_limit", "Too many erasure requests are still in progress. Try again when some have completed.")
	}
	return err
}

func exitArchiveView(a stores.ExitArchive) ExitArchive {
	return ExitArchive{RequestID: a.RequestID, State: a.State, Reason: a.Reason, RequestedAt: a.RequestedAt, ReadyAt: a.ReadyAt, ExpiresAt: a.ExpiresAt,
		ManifestSHA256: a.ManifestSHA256, Bytes: a.Bytes, Files: a.Files}
}

type currentArchiveOutput struct {
	Body platformhttp.OptionalData[ExitArchive]
}

func (h *Handler) exitArchiveStatus(ctx context.Context, _ *struct{}) (*currentArchiveOutput, error) {
	access, err := owner(ctx)
	if err != nil {
		return nil, err
	}
	archive, err := h.archives.Current(ctx, access.StoreID, access.UserID)
	if err != nil {
		return nil, h.privacyError(ctx, err)
	}
	out := &currentArchiveOutput{}
	if archive != nil {
		view := exitArchiveView(*archive)
		out.Body.Data = &view
	}
	return out, nil
}

func (h *Handler) exitArchiveRequest(ctx context.Context, _ *struct{}) (*exitArchiveOutput, error) {
	access, err := owner(ctx)
	if err != nil {
		return nil, err
	}
	archive, err := h.archives.Request(ctx, access.StoreID, access.UserID)
	if err != nil {
		return nil, h.privacyError(ctx, err)
	}
	return &exitArchiveOutput{Body: platformhttp.Data(exitArchiveView(archive))}, nil
}

func (h *Handler) exitArchiveObject(ctx context.Context, in *exitArchiveObjectInput) (*huma.StreamResponse, error) {
	access, err := owner(ctx)
	if err != nil {
		return nil, err
	}
	request, err := uuid.Parse(in.RequestID)
	if err != nil {
		return nil, h.privacyError(ctx, stores.ErrArchiveNotFound)
	}
	select {
	case h.archiveReads <- struct{}{}:
	default:
		return nil, platformhttp.NewHumaError(http.StatusTooManyRequests, "exit_archive_busy", "Other archive downloads are running. Try again in a moment.")
	}
	release := func() { <-h.archiveReads }
	// Open has read and verified the whole object, and authorized it again afterwards.
	object, err := h.archives.Open(ctx, access.StoreID, access.UserID, request, in.Name)
	if err != nil {
		release()
		if mapped := h.privacyError(ctx, err); mapped != err {
			return nil, mapped
		}
		// A storage failure may name the object key; it is logged, not returned.
		h.logger.ErrorContext(ctx, "exit archive object read failed", "store_id", access.StoreID, "error", err)
		return nil, platformhttp.NewHumaError(http.StatusBadGateway, "exit_archive_storage_failed", "The archive could not be read. Try again in a moment.")
	}
	return &huma.StreamResponse{Body: func(hc huma.Context) {
		defer release()
		defer object.Body.Close()
		hc.SetHeader("Content-Type", "application/octet-stream")
		hc.SetHeader("Content-Disposition", `attachment; filename="`+object.Name+`"`)
		hc.SetHeader("Content-Length", strconv.FormatInt(object.Bytes, 10))
		hc.SetHeader("X-Merqa-Content-Sha256", object.SHA256)
		hc.SetHeader("Cache-Control", "private, no-store")
		hc.SetHeader("X-Content-Type-Options", "nosniff")
		hc.SetStatus(http.StatusOK)
		if _, err := io.Copy(hc.BodyWriter(), object.Body); err != nil {
			h.logger.ErrorContext(hc.Context(), "exit archive download failed mid-stream", "store_id", access.StoreID, "error", err)
			panic(http.ErrAbortHandler)
		}
	}}, nil
}

func erasureView(e stores.Erasure) PrivacyErasure {
	out := PrivacyErasure{ID: e.ID, State: e.State, Email: e.Email, RequestedAt: e.RequestedAt, ErasedAt: e.ErasedAt, CompletedAt: e.CompletedAt, Retrying: e.Retrying}
	if e.CustomerID > 0 {
		out.CustomerID = strconv.FormatInt(e.CustomerID, 10)
	}
	return out
}

func (h *Handler) erasureRequest(ctx context.Context, in *erasureInput) (*erasureOutput, error) {
	access, err := owner(ctx)
	if err != nil {
		return nil, err
	}
	var customer int64
	if in.Body.CustomerID != "" {
		// A decimal string: Woo IDs above 2^53 do not survive a JSON number.
		if customer, err = strconv.ParseInt(in.Body.CustomerID, 10, 64); err != nil || customer < 1 {
			return nil, h.privacyError(ctx, stores.ErrErasureSubject)
		}
	}
	erasure, err := h.erasures.Request(ctx, access.StoreID, access.UserID, in.Body.Email, customer)
	if err != nil {
		return nil, h.privacyError(ctx, err)
	}
	return &erasureOutput{Body: platformhttp.Data(erasureView(erasure))}, nil
}

func (h *Handler) erasureStatus(ctx context.Context, in *erasureIDInput) (*erasureOutput, error) {
	access, err := owner(ctx)
	if err != nil {
		return nil, err
	}
	id, err := uuid.Parse(in.ID)
	if err != nil {
		return nil, h.privacyError(ctx, stores.ErrErasureNotFound)
	}
	erasure, err := h.erasures.Get(ctx, access.StoreID, access.UserID, id)
	if err != nil {
		return nil, h.privacyError(ctx, err)
	}
	return &erasureOutput{Body: platformhttp.Data(erasureView(erasure))}, nil
}

func (h *Handler) erasureList(ctx context.Context, _ *struct{}) (*erasuresOutput, error) {
	access, err := owner(ctx)
	if err != nil {
		return nil, err
	}
	list, err := h.erasures.List(ctx, access.StoreID, access.UserID)
	if err != nil {
		return nil, h.privacyError(ctx, err)
	}
	out := make([]PrivacyErasure, 0, len(list))
	for _, e := range list {
		out = append(out, erasureView(e))
	}
	return &erasuresOutput{Body: platformhttp.Data(out)}, nil
}
