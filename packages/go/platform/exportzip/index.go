package exportzip

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
)

// IndexedVersion is opt-in until all offline consumers can read it.
const IndexedVersion = 3
const PageBytes = 1 << 20
const pageItems = 256
const maxItems = 65536

type Part struct {
	Name   string `json:"name"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

// Index is itself covered by the authenticated root. No external page list
// or ZIP iteration order participates in the decision to accept a generation.
type Index struct {
	Pages  int    `json:"pages"`
	Parts  int    `json:"parts"`
	Media  int    `json:"media"`
	SHA256 string `json:"sha256"`
}

type page struct {
	Number int         `json:"page"`
	Next   string      `json:"next_sha256"`
	Parts  []Part      `json:"parts,omitempty"`
	Media  []MediaFile `json:"media,omitempty"`
}

func PageName(n int) string { return fmt.Sprintf("index-%06d.json", n) }
func pageCount(n int) int   { return (n + pageItems - 1) / pageItems }

func (i Index) Valid() bool {
	return i.Parts > 0 && i.Parts <= maxItems && i.Media >= 0 && i.Media <= maxItems-i.Parts &&
		i.Pages == pageCount(i.Parts)+pageCount(i.Media) && len(i.SHA256) == 64
}

// WriteIndex writes backwards so each page commits to its successor. Logical
// member contents and media bodies are never buffered by the index writer.
func WriteIndex(groups [][]Part, media []MediaFile, put func(string, []byte) error) (*Index, error) {
	i := &Index{Media: len(media)}
	for _, group := range groups {
		if len(group) == 0 || len(group) > maxItems-i.Parts {
			return nil, ErrCorrupt
		}
		i.Parts += len(group)
	}
	if i.Parts == 0 || i.Media > maxItems-i.Parts {
		return nil, ErrCorrupt
	}
	parts := slices.Concat(groups...)
	i.Pages = pageCount(i.Parts) + pageCount(i.Media)
	for n := i.Pages - 1; n >= 0; n-- {
		p := page{Number: n, Next: i.SHA256}
		if n < pageCount(i.Parts) {
			start := n * pageItems
			p.Parts = parts[start:min(start+pageItems, i.Parts)]
		} else {
			start := (n - pageCount(i.Parts)) * pageItems
			p.Media = media[start:min(start+pageItems, i.Media)]
		}
		raw, err := json.Marshal(p)
		if err != nil || len(raw) > PageBytes {
			return nil, ErrCorrupt
		}
		if err = put(PageName(n), raw); err != nil {
			return nil, err
		}
		i.SHA256 = digest(raw)
	}
	return i, nil
}

// Walk authenticates one page at a time before passing its entries to a
// staging consumer. Only a successful return permits publishing its output.
func (i Index) Walk(get func(name, expected string) ([]byte, error), part func(Part) error, media func(int, MediaFile) error) error {
	if !i.Valid() {
		return ErrCorrupt
	}
	next := i.SHA256
	for n := 0; n < i.Pages; n++ {
		raw, err := get(PageName(n), next)
		if err != nil {
			return err
		}
		var p page
		if len(raw) > PageBytes || digest(raw) != next || json.Unmarshal(raw, &p) != nil || p.Number != n {
			return ErrCorrupt
		}
		canonical, err := json.Marshal(p)
		if err != nil || !bytes.Equal(raw, canonical) {
			return ErrCorrupt
		}
		next = p.Next
		if n < pageCount(i.Parts) {
			if len(p.Parts) != min(pageItems, i.Parts-n*pageItems) || len(p.Media) != 0 {
				return ErrCorrupt
			}
			for _, f := range p.Parts {
				if err := part(f); err != nil {
					return err
				}
			}
		} else {
			start := (n - pageCount(i.Parts)) * pageItems
			if len(p.Media) != min(pageItems, i.Media-start) || len(p.Parts) != 0 {
				return ErrCorrupt
			}
			for j, f := range p.Media {
				if err := media(start+j, f); err != nil {
					return err
				}
			}
		}
	}
	if next != "" {
		return ErrCorrupt
	}
	return nil
}
