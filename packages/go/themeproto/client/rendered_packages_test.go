package client

import "testing"

func TestRenderedPackageLimits(t *testing.T) {
	response := Response{RenderedPackages: []string{"widget"}}
	if response.Check("page") != nil || response.Check("sections") == nil || response.Check("section") == nil {
		t.Fatal("only a page may report rendered packages")
	}
	response.RenderedPackages = make([]string, 33)
	if response.Check("page") == nil {
		t.Fatal("more IDs than placements")
	}
}
