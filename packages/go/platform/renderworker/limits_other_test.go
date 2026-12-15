//go:build !linux

package renderworker

import "errors"

func probeLimits() ([]byte, error) { return nil, errors.New("no kernel limits here") }
