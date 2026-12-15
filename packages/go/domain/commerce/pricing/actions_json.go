package pricing

import (
	"bytes"
	"encoding/json"
	"strconv"
)

// Keep the distinction between an explicit zero price and an absent price.
// The other required numbers are positive and are checked by Validate.
func (a *Action) UnmarshalJSON(data []byte) error {
	type plain Action
	var decoded plain
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&decoded); err != nil {
		return err
	}
	switch decoded.Kind {
	case "bundle":
		var price struct {
			Amount *int64 `json:"amount_minor"`
		}
		if err := json.Unmarshal(data, &price); err != nil || price.Amount == nil {
			return invalidField("/action/amount_minor")
		}
	case "tiered":
		var tiers struct {
			Steps []struct {
				Amount *int64 `json:"amount"`
			} `json:"steps"`
		}
		if err := json.Unmarshal(data, &tiers); err != nil {
			return err
		}
		for i, step := range tiers.Steps {
			if step.Amount == nil {
				return invalidField("/action/steps/" + strconv.Itoa(i) + "/amount")
			}
		}
	}
	*a = Action(decoded)
	return nil
}

func (a Action) MarshalJSON() ([]byte, error) {
	type plain Action
	if a.Kind == "bundle" && a.AmountMinor == 0 {
		return json.Marshal(struct {
			plain
			AmountMinor int64 `json:"amount_minor"`
		}{plain(a), 0})
	}
	return json.Marshal(plain(a))
}
