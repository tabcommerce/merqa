package customdata

import (
	"errors"
	"testing"

	"github.com/google/uuid"
)

func TestReferenceCursorBindsTargetAndSnapshot(t *testing.T) {
	scope := listScope{Store: uuid.New(), Schema: 7, Op: "references", TargetKind: "metaobject", TargetID: 42}
	const key = "9223372036854775807:9007199254740993:0"
	const root = "reference-test-key"
	token := *scope.seekCursor(root, key)
	if got, err := scope.seekKey(root, token); got != key || err != nil {
		t.Fatalf("seek key = %q, err = %v", got, err)
	}

	for name, change := range map[string]func(*listScope){
		"store":       func(s *listScope) { s.Store = uuid.New() },
		"schema":      func(s *listScope) { s.Schema++ },
		"operation":   func(s *listScope) { s.Op = "entries/list" },
		"target kind": func(s *listScope) { s.TargetKind = "product" },
		"target ID":   func(s *listScope) { s.TargetID++ },
	} {
		t.Run(name, func(t *testing.T) {
			changed := scope
			change(&changed)
			if _, err := changed.seekKey(root, token); !errors.Is(err, ErrInvalidEntry) {
				t.Fatalf("cursor accepted for a different %s: %v", name, err)
			}
		})
	}
	if _, err := scope.seekKey(root, "1"+token); !errors.Is(err, ErrInvalidEntry) {
		t.Fatalf("modified cursor returned %v", err)
	}
}
