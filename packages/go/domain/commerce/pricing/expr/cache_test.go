package expr

import (
	"fmt"
	"testing"
)

func TestCompileCacheIsBounded(t *testing.T) {
	e := newEngine(2)
	a, _ := e.compile("1 == 1")
	b, _ := e.compile("2 == 2")
	hit, _ := e.compile("1 == 1")
	e.compile("3 == 3")
	again, _ := e.compile("2 == 2")
	if a == nil || b == nil || hit != a || again == b || e.cache.Len() != 2 {
		t.Fatal(fmt.Sprint(e.cache.Keys()))
	}
}
