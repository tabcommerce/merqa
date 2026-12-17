// Command replenishment-shadow replays a synthetic purchase history offline.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"tabcommerce.io/jobs/internal/modules/replenishment"
)

func main() {
	if err := run(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(in io.Reader, out io.Writer) error {
	const maxSize = 1 << 20
	data, err := io.ReadAll(io.LimitReader(in, maxSize+1))
	if err != nil || len(data) > maxSize {
		return errors.New("expected at most 1 MiB of scenario data")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	var scenario replenishment.Scenario
	if d.Decode(&scenario) != nil || d.Decode(new(any)) != io.EOF {
		return errors.New("expected one valid scenario")
	}
	rows, err := replenishment.Replay(scenario)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(rows)
}
