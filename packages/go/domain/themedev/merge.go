package themedev

import "sort"

type Difference struct {
	Path   string `json:"path"`
	Base   string `json:"base"`
	Local  string `json:"local"`
	Remote string `json:"remote"`
	State  string `json:"state"`
}

// Compare includes removals and additions. Empty hashes mean absent files.
// No content, including structured JSON, is automatically field-merged.
func Compare(base, local, remote []Entry) ([]Difference, error) {
	sets := []map[string]string{}
	paths := map[string]bool{}
	for _, entries := range [][]Entry{base, local, remote} {
		if _, err := Digest(entries); err != nil {
			return nil, err
		}
		values := map[string]string{}
		for _, e := range entries {
			values[e.Path] = e.SHA256
			paths[e.Path] = true
		}
		sets = append(sets, values)
	}
	ordered := make([]string, 0, len(paths))
	for p := range paths {
		ordered = append(ordered, p)
	}
	sort.Strings(ordered)
	out := make([]Difference, 0, len(paths))
	for _, p := range ordered {
		b, l, r := sets[0][p], sets[1][p], sets[2][p]
		state := "conflict"
		switch {
		case l == r:
			state = "same"
		case b == r:
			state = "local"
		case b == l:
			state = "remote"
		}
		out = append(out, Difference{Path: p, Base: b, Local: l, Remote: r, State: state})
	}
	return out, nil
}
