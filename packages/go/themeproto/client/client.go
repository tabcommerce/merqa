// Package client executes bounded requests through a host-supplied subprocess pool.
package client

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/fonts"
	"tabcommerce.io/themeproto/settings"
	"tabcommerce.io/themeproto/values"
)

const MaxEmails = 32

func IsRender(op string) bool { return op == "page" || op == "section" || op == "sections" }
func ResultLimit(op string) int {
	switch op {
	case "prepare":
		return 2 << 20
	case "schemas", "translatable", "email":
		return 6 << 20
	}
	return themeproto.MaxResultBytes
}
func (out Response) Check(op string) error {
	if len(out.RenderedPackages) > 32 || (op != "page" && len(out.RenderedPackages) != 0) {
		return fmt.Errorf("invalid rendered package list")
	}
	if op == "prepare" && out.Prepared == nil {
		return fmt.Errorf("missing prepare result")
	}
	if p := out.Prepared; p != nil {
		n := len(p.Fonts) + len(p.Refs)
		if p.Plan != nil {
			n += len(p.Plan.Selections)
		}
		if n > 4096 {
			return fmt.Errorf("prepare exceeds result budget")
		}
	}
	if len(out.Content) > 20000 || len(out.Schemas) > themeproto.MaxFiles || len(out.Emails) > MaxEmails || len(out.Parts) > themeproto.MaxRenderSections {
		return fmt.Errorf("worker result exceeds count limit")
	}
	return nil
}

func inspect(ctx context.Context, r themeproto.Reader, op, name string, markets, paths []string) (Response, error) {
	return callWorker(ctx, op, func() (Request, error) {
		q, err := freeze(ctx, r, paths)
		q.Operation, q.Name, q.Markets = op, name, markets
		return q, err
	})
}

// The memo owns the typed result. Clone even on the first read so a caller
// can never mutate the value seen by another request.
func cached[T any](ctx context.Context, r themeproto.Reader, key string, clone func(T) T, compute func() (T, error)) (T, error) {
	var out T
	if ExecutorFrom(ctx) == nil {
		return out, fmt.Errorf("missing render worker executor")
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	m, ok := r.(themeproto.Memoizer)
	if !ok {
		return compute()
	}
	raw, err := m.Memo("worker/v5/"+key, func() (any, error) { return compute() })
	if err != nil {
		return out, err
	}
	return clone(raw.(T)), nil
}

func clonePrepared(p Prepared) Prepared {
	p.Refs = slices.Clone(p.Refs)
	p.Fonts = slices.Clone(p.Fonts)
	if p.Plan != nil {
		plan := *p.Plan
		plan.Selections = slices.Clone(plan.Selections)
		for i, s := range plan.Selections {
			plan.Selections[i].Path = slices.Clone(s.Path)
		}
		p.Plan = &plan
	}
	return p
}

func cloneSchemas(schemas map[string]Schema) map[string]Schema {
	out := maps.Clone(schemas)
	for k, s := range out {
		s.JSON = slices.Clone(s.JSON)
		s.Static = slices.Clone(s.Static)
		s.Groups = slices.Clone(s.Groups)
		out[k] = s
	}
	return out
}

func Validate(ctx context.Context, r themeproto.Reader, paths []string) ([]themeproto.Issue, error) {
	out, err := inspect(ctx, r, "validate", "", nil, paths)
	return out.Issues, err
}
func Prepare(ctx context.Context, r themeproto.Reader, name string, markets []string) (Prepared, error) {
	if len(markets) > 32 {
		return Prepared{}, fmt.Errorf("market chain too long")
	}
	key := strconv.Quote(name)
	for _, market := range markets {
		key += "/" + strconv.Quote(market)
	}
	return cached(ctx, r, "prepare/"+key, clonePrepared, func() (Prepared, error) {
		out, err := inspect(ctx, r, "prepare", name, markets, nil)
		if err != nil {
			return Prepared{}, err
		}
		return *out.Prepared, nil
	})
}
func Translatable(ctx context.Context, r themeproto.Reader) ([]settings.ContentItem, error) {
	out, err := inspect(ctx, r, "translatable", "", nil, nil)
	return out.Content, err
}
func Schemas(ctx context.Context, r themeproto.Reader) (map[string]Schema, error) {
	return cached(ctx, r, "schemas", cloneSchemas, func() (map[string]Schema, error) {
		out, err := inspect(ctx, r, "schemas", "", nil, nil)
		return out.Schemas, err
	})
}
func Email(ctx context.Context, templates []EmailTemplate, vars values.Bindings, check bool) ([]EmailResult, error) {
	if len(templates) > MaxEmails {
		return nil, fmt.Errorf("email batch too large")
	}
	out, err := callWorker(ctx, "email", func() (Request, error) {
		b, err := values.Encode(vars)
		return Request{Protocol: WorkerProtocol, Operation: "email", Emails: templates, Check: check, Bindings: b}, err
	})
	if err == nil && len(out.Emails) != len(templates) {
		return nil, fmt.Errorf("incomplete email result")
	}
	return out.Emails, err
}

type Options struct {
	AppExtensions  *themeproto.AppExtensions
	Locale, Header string
	Compat         bool
	Fonts          map[string]fonts.FontFamily
	Forms          map[string]themeproto.LiveForm
	Fixtures       []themeproto.FormPreviewFixture
	Limits         themeproto.Limits
}

func render(ctx context.Context, r themeproto.Reader, op, name, id string, ids []string, b values.Bindings, opts []Options) (Response, error) {
	if len(opts) > 1 || len(ids) > themeproto.MaxRenderSections {
		return Response{}, fmt.Errorf("invalid render options or section count")
	}
	var o Options
	if len(opts) == 1 {
		o = opts[0]
	}
	if o.Limits == (themeproto.Limits{}) {
		o.Limits = themeproto.DefaultLimits
	}
	return callWorker(ctx, op, func() (Request, error) {
		q, err := freeze(ctx, r, nil)
		if err != nil {
			return q, err
		}
		q.Bindings, err = values.Encode(b)
		q.Operation, q.Name, q.Section, q.Sections = op, name, id, ids
		q.Locale, q.Header, q.Compat, q.Limits, q.Fonts = o.Locale, o.Header, o.Compat, o.Limits, o.Fonts
		q.Forms, q.Fixtures = o.Forms, o.Fixtures
		q.AppExtensions = o.AppExtensions
		return q, err
	})
}
func RenderPage(ctx context.Context, r themeproto.Reader, name string, b values.Bindings, opts ...Options) ([]byte, error) {
	html, _, err := RenderPageWithPackages(ctx, r, name, b, opts...)
	return html, err
}

// RenderPageWithPackages returns the page and the package IDs the worker
// rendered into it. Workers without extension reporting return no IDs.
func RenderPageWithPackages(ctx context.Context, r themeproto.Reader, name string, b values.Bindings, opts ...Options) ([]byte, []string, error) {
	out, err := render(ctx, r, "page", name, "", nil, b, opts)
	if err != nil {
		return nil, nil, err
	}
	return out.HTML, out.RenderedPackages, nil
}
func RenderSection(ctx context.Context, r themeproto.Reader, name, id string, b values.Bindings, opts ...Options) ([]byte, error) {
	out, err := render(ctx, r, "section", name, id, nil, b, opts)
	return out.HTML, err
}
func RenderSections(ctx context.Context, r themeproto.Reader, name string, ids []string, b values.Bindings, opts ...Options) (map[string][]byte, error) {
	out, err := render(ctx, r, "sections", name, "", ids, b, opts)
	if err == nil && out.Parts == nil {
		out.Parts = map[string][]byte{}
	}
	return out.Parts, err
}
