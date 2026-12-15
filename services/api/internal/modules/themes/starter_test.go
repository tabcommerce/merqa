package themes

import (
	"bytes"
	"testing"

	"tabcommerce.io/starter"
)

func TestEmbeddedStarterMetadataOnly(t *testing.T) {
	s := New(Deps{})
	if s.deps.Starter.Files != nil {
		t.Fatal("embedded starter retained by service")
	}
	files, err := starter.Files()
	if err != nil {
		t.Fatal(err)
	}
	if s.deps.Starter.Version != starter.Version || !bytes.Equal(s.digest, starter.Digest(files)) {
		t.Fatal("release metadata differs from embedded files")
	}
}
