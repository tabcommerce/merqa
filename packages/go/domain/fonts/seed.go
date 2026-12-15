package fonts

import (
	_ "embed"
	"encoding/json"
)

//go:embed seed.json
var seedJSON []byte

// Seed lists the Fontsource ids of the library's first families.
func Seed() []string {
	var doc struct {
		Fontsource []string `json:"fontsource"`
	}
	if err := json.Unmarshal(seedJSON, &doc); err != nil {
		panic("fonts: seed.json: " + err.Error())
	}
	return doc.Fontsource
}
