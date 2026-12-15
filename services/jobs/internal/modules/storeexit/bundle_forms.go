package storeexit

import (
	"encoding/json"
	"io"
)

type formMember struct {
	ID int64 `json:"id"`
}

func writeFormRows(w io.Writer, page func(int64) ([][]byte, error)) (int64, error) {
	var cursor int64
	return writeRows(w, func() ([]json.RawMessage, error) {
		rows, err := page(cursor)
		if err != nil {
			return nil, err
		}
		out := make([]json.RawMessage, len(rows))
		for i, raw := range rows {
			var row formMember
			if err = json.Unmarshal(raw, &row); err != nil || row.ID <= cursor {
				return nil, ErrInvalidBundle
			}
			cursor = row.ID
			out[i] = raw
		}
		return out, nil
	})
}
func restoreFormRows(r io.Reader, n int64, insert func([]byte) error) error {
	var last int64
	return restoreRows(r, n, func(raw json.RawMessage) bool {
		var row formMember
		if json.Unmarshal(raw, &row) != nil || row.ID <= last {
			return false
		}
		last = row.ID
		return true
	}, func(batch []byte, _ int) error { return insert(batch) })
}
