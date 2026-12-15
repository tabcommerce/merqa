//go:build !linux

package fence

import (
	"os"
	"path/filepath"
)

func witnessPath(dir, holder string) string { return filepath.Join(dir, "lease-"+holder+".lock") }

func createWitness(string, string) (*os.File, error) { return nil, errNoWitness }

func lockExitedWitness(string, string) (*os.File, error) { return nil, errNoWitness }

func sweepWitnesses(string) {}

func witnessSupported(string) bool { return false }
