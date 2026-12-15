package externalapp

import (
	"bytes"
	"runtime"
	"testing"
)

// Review finding XS-07. Whoever answers at the directory's address, without any key, chooses these bytes:
// they are parsed before the signature is checked. A refused file must cost about what it weighs.
func TestReviewUnsignedDirectoryStaysCheap(t *testing.T) {
	for _, open := range []string{"[", `{"a":`} {
		raw := bytes.Repeat([]byte(open), MaxDirectoryBytes/len(open))
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		if _, err := VerifyDirectory(t.Context(), raw, nil, checkTime); err == nil {
			t.Fatal("accepted an unsigned file")
		}
		runtime.ReadMemStats(&after)
		if grown := (after.Sys - before.Sys) >> 20; grown > 64 {
			t.Errorf("%d MiB of %q took another %d MiB from the system", len(raw)>>20, open, grown)
		}
	}
}
