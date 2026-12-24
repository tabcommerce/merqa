package client

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"

	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/fonts"
	"tabcommerce.io/themeproto/refs"
	"tabcommerce.io/themeproto/settings"
	"tabcommerce.io/themeproto/values"
)

type Executor func(context.Context, string, func() ([]byte, error)) ([]byte, error)
type executorKey struct{}
type tenantKey struct{}

// WithExecutor is installed by the host before accepting requests. A worker
// always uses a fresh background context without this callback.
func WithExecutor(ctx context.Context, execute Executor) context.Context {
	return context.WithValue(ctx, executorKey{}, execute)
}
func WithTenant(ctx context.Context, tenant string) context.Context {
	return context.WithValue(ctx, tenantKey{}, tenant)
}
func ExecutorFrom(ctx context.Context) Executor {
	fn, _ := ctx.Value(executorKey{}).(Executor)
	return fn
}

// SessionExecutor is an Executor whose worker may stay and serve later
// requests of the same tenant and key (renderworker.Pool.RunSession). open
// runs once the request is admitted; the builder it returns is told whether
// the worker already holds the snapshot the key names.
type SessionExecutor func(ctx context.Context, tenant string, open func() (key string, build func(held bool) ([]byte, error), err error)) ([]byte, error)
type sessionExecutorKey struct{}
type reuseKey struct{}

// WithSessionExecutor is installed next to WithExecutor by a host that keeps
// workers. It is used only for renders marked with WithWorkerReuse.
func WithSessionExecutor(ctx context.Context, execute SessionExecutor) context.Context {
	return context.WithValue(ctx, sessionExecutorKey{}, execute)
}

// WithWorkerReuse lets the page and section renders of ctx share a worker
// process with other renders of the same store and the same theme snapshot.
// The worker keeps the snapshot and its parsed templates, never a request's
// bindings. Mark only renders of pages every shopper sees alike: a page that
// carries one shopper's data (account, order, checkout, cart) gets a process
// of its own.
func WithWorkerReuse(ctx context.Context) context.Context {
	return context.WithValue(ctx, reuseKey{}, true)
}

const WorkerProtocol = themeproto.WorkerProtocol

// WorkerProbe is the request hosts send before admitting traffic, to prove
// the configured worker subprocess starts: an empty validation in the
// current protocol.
func WorkerProbe() []byte {
	return []byte(fmt.Sprintf(`{"protocol":%d,"operation":"validate","files":{},"paths":[]}`, WorkerProtocol))
}

type Request struct {
	AppExtensions *themeproto.AppExtensions `json:"app_extensions,omitempty"`
	Markets       []string                  `json:"markets,omitempty"`
	Emails        []EmailTemplate           `json:"emails,omitempty"`
	Check         bool                      `json:"check,omitempty"`

	Protocol  int    `json:"protocol"`
	Operation string `json:"operation"`
	// Snapshot names Files, Paths, Assets and FileURLs by content
	// (Snapshot.Key). A worker keeps the four of a request that names them; a
	// Held request leaves them out and is rendered with the ones kept.
	Snapshot                      string            `json:"snapshot,omitempty"`
	Held                          bool              `json:"held,omitempty"`
	Files                         map[string][]byte `json:"files"`
	Paths                         []string          `json:"paths"`
	Assets                        map[string]string `json:"assets"`
	FileURLs                      map[string]string `json:"file_urls"`
	Bindings                      values.WireValue  `json:"bindings"`
	Sections                      []string          `json:"sections,omitempty"`
	Name, Section, Locale, Header string
	Compat                        bool
	Fonts                         map[string]fonts.FontFamily
	Limits                        themeproto.Limits
	Forms                         map[string]themeproto.LiveForm
	Fixtures                      []themeproto.FormPreviewFixture
}
type Response struct {
	// RenderedPackages contains installation IDs only, never script sources.
	RenderedPackages []string               `json:"rendered_packages,omitempty"`
	Prepared         *Prepared              `json:"prepared,omitempty"`
	Content          []settings.ContentItem `json:"content"`
	Schemas          map[string]Schema      `json:"schemas,omitempty"`
	Emails           []EmailResult          `json:"emails,omitempty"`

	HTML   []byte             `json:"html,omitempty"`
	Parts  map[string][]byte  `json:"parts,omitempty"`
	Issues []themeproto.Issue `json:"issues,omitempty"`
	Error  string             `json:"error,omitempty"`
}

// StaticBlock describes a literal content_for 'block' declaration. It is also
// used by the editor to expose settings before an entry is first saved.
type StaticBlock struct {
	ID   string `json:"id"`
	Type string `json:"type"`
}

type Schema struct {
	Groups []string      `json:"groups"`
	JSON   []byte        `json:"json"`
	Static []StaticBlock `json:"static"`
}
type Prepared struct {
	Refs  []refs.ResourceRef `json:"refs"`
	Plan  *refs.DataPlan     `json:"plan"`
	Fonts []string           `json:"fonts"`
}
type EmailTemplate struct {
	Subject string `json:"subject"`
	HTML    string `json:"html"`
}
type EmailResult struct {
	Subject string `json:"subject,omitempty"`
	HTML    string `json:"html,omitempty"`
	Error   string `json:"error,omitempty"`
}

func freeze(ctx context.Context, r themeproto.Reader, paths []string) (Request, error) {
	if err := ctx.Err(); err != nil {
		return Request{}, err
	}
	load := func() (Request, error) {
		s, err := themeproto.Freeze(ctx, r, paths)
		return Request{Protocol: WorkerProtocol, Files: s.Files, Paths: s.Paths, Assets: s.Assets, FileURLs: s.FileURLs}, err
	}
	m, ok := r.(themeproto.Memoizer)
	if !ok || paths != nil {
		return load()
	}
	// Only the snapshot fields are set here. Each request gets a value copy,
	// and EncodeRequest reads the shared maps, paths and file bytes in place.
	v, err := m.Memo("worker/v5/snapshot", func() (any, error) {
		req, err := load()
		if err != nil {
			return nil, err
		}
		req.Snapshot = snapshotKey(req)
		return req, nil
	})
	if err != nil {
		return Request{}, err
	}
	return v.(Request), nil
}

func snapshotKey(req Request) string {
	return (themeproto.Snapshot{Files: req.Files, Paths: req.Paths, Assets: req.Assets, FileURLs: req.FileURLs}).Key()
}

const maxWorkerInput = themeproto.MaxWireBytes

func EncodeRequest(req Request) ([]byte, error) {
	if len(req.Files) == 0 {
		input, err := json.Marshal(req)
		if err != nil || len(input) > maxWorkerInput {
			return nil, fmt.Errorf("worker input exceeds budget")
		}
		return input, nil
	}
	// Marshal the typed envelope without files. Append standard JSON byte
	// strings directly to the final frame so encoding/json doesn't grow,
	// retain and then copy a second full base64 snapshot.
	meta, err := json.Marshal(struct {
		Request
		Files map[string][]byte `json:"files,omitempty"`
	}{Request: req})
	if err != nil {
		return nil, fmt.Errorf("worker input exceeds budget")
	}
	const start = `,"files":{`
	size := len(meta) - 1 + len(start) + 2
	names := slices.Sorted(maps.Keys(req.Files))
	keys := make([][]byte, len(names))
	for i, name := range names {
		keys[i], _ = json.Marshal(name)
		size += len(keys[i]) + 1 // colon
		if i > 0 {
			size++
		}
		if body := req.Files[name]; body == nil {
			size += len("null")
		} else {
			size += 2 + base64.StdEncoding.EncodedLen(len(body))
		}
	}
	if size > maxWorkerInput {
		return nil, fmt.Errorf("worker input exceeds budget")
	}
	input := make([]byte, 0, size)
	input = append(input, meta[:len(meta)-1]...)
	input = append(input, start...)
	for i, name := range names {
		if i > 0 {
			input = append(input, ',')
		}
		input = append(input, keys[i]...)
		input = append(input, ':')
		if body := req.Files[name]; body == nil {
			input = append(input, "null"...)
		} else {
			input = append(input, '"')
			input = base64.StdEncoding.AppendEncode(input, body)
			input = append(input, '"')
		}
	}
	return append(input, '}', '}'), nil
}

// callWorker runs one request in a worker. share allows a worker kept for the
// request's store and snapshot, where ctx has a host that keeps workers and
// the render was marked with WithWorkerReuse.
func callWorker(ctx context.Context, op string, prepare func() (Request, error)) (Response, error) {
	var out Response
	if ExecutorFrom(ctx) == nil {
		return out, errors.New("missing render worker executor")
	}
	tenant, _ := ctx.Value(tenantKey{}).(string)
	if tenant == "" {
		tenant = "local"
	}
	var raw []byte
	var err error
	if session, _ := ctx.Value(sessionExecutorKey{}).(SessionExecutor); IsRender(op) && session != nil && ctx.Value(reuseKey{}) != nil {
		raw, err = session(ctx, tenant, func() (string, func(bool) ([]byte, error), error) {
			req, err := prepare()
			if err != nil {
				return "", nil, err
			}
			if req.Snapshot == "" {
				req.Snapshot = snapshotKey(req)
			}
			return req.Snapshot, func(held bool) ([]byte, error) {
				send := req
				if held {
					send.Held, send.Files, send.Paths, send.Assets, send.FileURLs = true, nil, nil, nil, nil
				}
				return EncodeRequest(send)
			}, nil
		})
	} else {
		raw, err = ExecutorFrom(ctx)(ctx, tenant, func() ([]byte, error) {
			req, err := prepare()
			if err != nil {
				return nil, err
			}
			req.Snapshot = "" // Only session workers retain snapshots.
			return EncodeRequest(req)
		})
	}
	if err != nil {
		return out, err
	}
	if len(raw) > ResultLimit(op) {
		return out, fmt.Errorf("worker result exceeds budget")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || dec.Decode(&out) != nil || dec.Decode(new(any)) != io.EOF {
		return out, fmt.Errorf("invalid worker result")
	}
	if out.Error != "" {
		return out, errors.New(out.Error)
	}
	return out, out.Check(op)
}
