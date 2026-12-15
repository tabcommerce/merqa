package notifications

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"

	"tabcommerce.io/themeproto/client"
	"tabcommerce.io/themeproto/rendertest"
)

func TestEmailTemplatesRenderTheSameThroughTheWorker(t *testing.T) {
	ctx := client.WithExecutor(t.Context(), rendertest.New(t).Run)
	digest := sha256.New()
	for _, tpl := range Defaults() {
		out, err := Render(ctx, tpl, Sample())
		if err != nil {
			t.Fatalf("%s: %v", tpl.Key, err)
		}
		fmt.Fprintf(digest, "%s\x00%s\x00%s\x00", tpl.Key, out.Subject, out.HTML)
	}
	// Byte-for-byte baseline from the in-process renderer, in Defaults order.
	if got := fmt.Sprintf("%x", digest.Sum(nil)); got != "f3ffe2eded51e6b98e30d63c0ec87e589e2f8a019f539dce6ee900f239d0ffba" {
		t.Errorf("built-in email digest %s", got)
	}
	for name, html := range map[string]string{
		"include": "{% include 'file' %}",
		"steps":   "{% for i in (1..200) %}{% for j in (1..limit) %}x{% endfor %}{% endfor %}",
		"output":  "{% for i in (1..17) %}{{ chunk }}{% endfor %}",
	} {
		tpl := EmailTemplate{Subject: "Hello", HTML: html}
		if _, err := Render(ctx, tpl, map[string]any{"limit": maxRenderSteps / 100, "chunk": strings.Repeat("x", maxRenderOutput/16)}); err == nil || errors.Is(err, ErrRenderWorker) {
			t.Errorf("%s: expected template rejection, got %v", name, err)
		}
		if name == "include" && Validate(tpl) == nil {
			t.Error("include passed validation")
		}
	}
}

func TestEmailRenderFailureIsRetryable(t *testing.T) {
	failure := errors.New("worker start failed")
	ctx := client.WithExecutor(t.Context(), func(context.Context, string, func() ([]byte, error)) ([]byte, error) { return nil, failure })
	tpl := EmailTemplate{Subject: "Order {{ id }}", HTML: "<p>{{ id }}</p>"}
	vars := map[string]any{"id": "123"}
	if out, err := Render(ctx, tpl, vars); !errors.Is(err, ErrRenderWorker) || !errors.Is(err, failure) || out != (Rendered{}) {
		t.Fatalf("worker failure returned %+v, %v", out, err)
	}
	if out, err := Render(t.Context(), tpl, vars); err != nil || out != (Rendered{Subject: "Order 123", HTML: "<p>123</p>"}) {
		t.Fatalf("retry returned %+v, %v", out, err)
	}
}
