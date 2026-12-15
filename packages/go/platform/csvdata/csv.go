// Package csvdata provides bounded CSV parsing and reversible spreadsheet-safe cells.
package csvdata

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

type Table struct {
	Header []string
	Rows   [][]string
}

func Read(text string, maxRows, maxBytes int) (Table, error) {
	if len(text) > maxBytes || !utf8.ValidString(text) {
		return Table{}, errors.New("CSV must be valid UTF-8 and within the file size limit")
	}
	r := csv.NewReader(strings.NewReader(strings.TrimPrefix(text, "\ufeff")))
	header, err := r.Read()
	if err != nil {
		return Table{}, fmt.Errorf("CSV header: %w", err)
	}
	seen := map[string]bool{}
	for i, name := range header {
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" || seen[name] {
			return Table{}, errors.New("CSV headers must be non-empty and unique")
		}
		seen[name] = true
		header[i] = name
	}
	if len(header) > 100 {
		return Table{}, errors.New("CSV has too many columns")
	}
	out := Table{Header: header, Rows: [][]string{}}
	for {
		row, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Table{}, fmt.Errorf("CSV row %d: %w", len(out.Rows)+2, err)
		}
		if len(out.Rows) >= maxRows {
			return Table{}, fmt.Errorf("CSV supports at most %d rows", maxRows)
		}
		out.Rows = append(out.Rows, row)
	}
	return out, nil
}
func formula(value string) bool {
	value = strings.TrimLeft(value, " \t\r\n")
	return value != "" && strings.ContainsRune("=+-@", rune(value[0]))
}

// SpreadsheetCell also quotes a literal apostrophe, making our format reversible.
func SpreadsheetCell(value string) string {
	if strings.HasPrefix(value, "'") || formula(value) {
		return "'" + value
	}
	return value
}

// RestoreCell is for a version-marked export only, never an arbitrary uploaded CSV.
func RestoreCell(value string) string {
	if strings.HasPrefix(value, "'") && (strings.HasPrefix(value[1:], "'") || formula(value[1:])) {
		return value[1:]
	}
	return value
}
