// Command replenishment-shadow replays a synthetic purchase history offline.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"tabcommerce.io/jobs/internal/modules/replenishment"
)

func main() {
	contribution := flag.Bool("contribution", false, "summarize synthetic 56-day contributions by exposure group")
	flag.Parse()
	process := run
	if *contribution {
		process = report
	}
	if err := process(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func decode(in io.Reader, dest any) error {
	const maxSize = 1 << 20
	data, err := io.ReadAll(io.LimitReader(in, maxSize+1))
	if err != nil || len(data) > maxSize {
		return errors.New("expected at most 1 MiB of scenario data")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(dest) != nil || d.Decode(new(any)) != io.EOF {
		return errors.New("expected one valid scenario")
	}
	return nil
}

func run(in io.Reader, out io.Writer) error {
	var scenario replenishment.Scenario
	if err := decode(in, &scenario); err != nil {
		return err
	}
	rows, err := replenishment.Replay(scenario)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(rows)
}
