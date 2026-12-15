package refs

import (
	"encoding/json"
	"fmt"
)

func MergeDataPlans(a, b *DataPlan) (*DataPlan, error) {
	if b == nil {
		return a, nil
	}
	if a == nil {
		return &DataPlan{Version: 1, Selections: append([]DataSelection(nil), b.Selections...)}, nil
	}
	seen := map[string]bool{}
	out := &DataPlan{Version: 1}
	for _, p := range []*DataPlan{a, b} {
		for _, s := range p.Selections {
			raw, _ := json.Marshal(s)
			if !seen[string(raw)] {
				seen[string(raw)] = true
				out.Selections = append(out.Selections, s)
			}
		}
	}
	if len(out.Selections) > 200 {
		return nil, fmt.Errorf("custom data selection budget exceeded")
	}
	return out, nil
}
