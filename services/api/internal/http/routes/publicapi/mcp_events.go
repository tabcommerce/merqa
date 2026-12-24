package publicapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"tabcommerce.io/domain/supportwake"
)

// The SDK's ServerCapabilities lacks the draft events field. Preserve the
// negotiated version, instructions and every standard capability.
type supportCapabilities struct {
	*mcp.ServerCapabilities
	Events struct{} `json:"events"`
}
type supportInitialize struct {
	*mcp.InitializeResult
	Capabilities supportCapabilities `json:"capabilities"`
}

func advertiseSupportEvents(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		result, err := next(ctx, method, req)
		if init, ok := result.(*mcp.InitializeResult); ok && err == nil {
			return &supportInitialize{init, supportCapabilities{ServerCapabilities: init.Capabilities}}, nil
		}
		return result, err
	}
}

// The SDK checks its fixed method table before invoking middleware. Route
// just this request through a known method and replace that handler, keeping
// the SDK's HTTP host, protocol, request ID and content negotiation checks.
// The callback secret never enters the SDK or tool registry.
func (h *Handler) bindSupportEvent(server *mcp.Server, r *http.Request, body []byte, op string, token uuid.UUID, status *atomic.Int32) ([]byte, error) {
	message, err := jsonrpc.DecodeMessage(body)
	call, ok := message.(*jsonrpc.Request)
	if err != nil || !ok || !call.IsCall() || call.Method != op || len(body) > 16<<10 {
		return nil, supportwake.ErrInvalid
	}
	if methods := r.Header.Values("Mcp-Method"); len(methods) > 0 {
		if len(methods) != 1 || methods[0] != op {
			return nil, supportwake.ErrInvalid
		}
		r.Header.Set("Mcp-Method", "ping")
	}
	params := call.Params
	call.Method = "ping"
	call.Params = nil
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method != "ping" {
				return next(ctx, method, req)
			}
			result, err := h.supportEvent(ctx, token, op, params)
			if err == nil {
				return result, nil
			}
			status.Store(422)
			switch {
			case errors.Is(err, supportwake.ErrInvalid):
				return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "Invalid support event parameters"}
			case errors.Is(err, supportwake.ErrChallenge):
				return nil, &jsonrpc.Error{Code: -32015, Message: "Callback verification failed", Data: json.RawMessage(`{"reason":"challenge_failed"}`)}
			case errors.Is(err, supportwake.ErrForbidden):
				status.Store(403)
				return nil, &jsonrpc.Error{Code: -32000, Message: "Permission denied"}
			default:
				status.Store(503)
				return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "Support events unavailable"}
			}
		}
	})
	return jsonrpc.EncodeMessage(call)
}

type eventParams struct {
	Meta      json.RawMessage            `json:"_meta"`
	Cursor    *string                    `json:"cursor"`
	Name      string                     `json:"name"`
	Arguments map[string]json.RawMessage `json:"arguments"`
	Delivery  struct {
		Mode   string `json:"mode"`
		URL    string `json:"url"`
		Secret string `json:"secret"`
	} `json:"delivery"`
	TTL *int64 `json:"ttlMs"`
}

type eventCatalog struct {
	mcp.ResultBase
	Events []map[string]any `json:"events"`
}
type eventSubscription struct {
	mcp.ResultBase
	ID            uuid.UUID `json:"id"`
	RefreshBefore time.Time `json:"refreshBefore"`
	Cursor        *string   `json:"cursor"`
	Truncated     bool      `json:"truncated"`
}

func (h *Handler) supportEvent(ctx context.Context, token uuid.UUID, op string, raw json.RawMessage) (mcp.Result, error) {
	var p eventParams
	if len(raw) > 0 {
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		if d.Decode(&p) != nil || p.Cursor != nil || len(p.Arguments) > 0 {
			return nil, supportwake.ErrInvalid
		}
	}
	if op == "events/list" {
		return &eventCatalog{Events: []map[string]any{{
			"name": supportwake.EventName, "description": "Customers are awaiting a reply. Check the store's pending support queue.",
			"delivery":      []string{"webhook"},
			"inputSchema":   map[string]any{"type": "object", "properties": struct{}{}, "additionalProperties": false},
			"payloadSchema": map[string]any{"type": "object", "properties": map[string]any{"queue": map[string]string{"type": "string", "const": supportwake.EventName}}, "required": []string{"queue"}, "additionalProperties": false},
		}}}, nil
	}
	if p.Name != supportwake.EventName || p.Delivery.Mode != "webhook" || p.Delivery.URL == "" {
		return nil, supportwake.ErrInvalid
	}
	if op == "events/unsubscribe" {
		return &mcp.ResultBase{}, h.wake.Unsubscribe(ctx, token, supportwake.DotID(token, p.Delivery.URL))
	}
	var ttl time.Duration
	if p.TTL != nil {
		if *p.TTL <= 0 {
			return nil, supportwake.ErrInvalid
		}
		ttl = time.Duration(min(*p.TTL, (7*24*time.Hour).Milliseconds())) * time.Millisecond
	}
	id, expiry, err := h.wake.Subscribe(ctx, token, supportwake.Dot, p.Delivery.URL, p.Delivery.Secret, ttl)
	if err != nil {
		return nil, err
	}
	return &eventSubscription{ID: id, RefreshBefore: expiry.UTC()}, nil
}
