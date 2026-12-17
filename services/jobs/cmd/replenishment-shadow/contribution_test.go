package main

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestContributionByEligibility(t *testing.T) {
	data, err := os.ReadFile("testdata/contribution.json")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := report(bytes.NewReader(data), &out); err != nil {
		t.Fatal(err)
	}
	var rows []struct {
		Group                         string
		Mature, Observing, TotalCents int64
		PerEligibleCents              *int64
	}
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil || len(rows) != 2 {
		t.Fatal(out.String(), err)
	}
	r, a := rows[0], rows[1]
	if r.Group != "reminder" || r.Mature != 2 || r.Observing != 0 || r.TotalCents != 1930 || r.PerEligibleCents == nil || *r.PerEligibleCents != 965 ||
		a.Group != "automatic" || a.Mature != 1 || a.Observing != 1 || a.TotalCents != 3400 || a.PerEligibleCents == nil || *a.PerEligibleCents != 3400 {
		t.Fatal(out.String())
	}
	for _, bad := range []string{
		strings.Replace(string(data), `"Customer": 3`, `"Customer": 1`, 1),
		strings.Replace(string(data), `"Discount": 400`, `"Discount": -1`, 1),
		strings.Replace(string(data), `"Gross": 4000`, `"Gross": 9223372036854775807`, 1),
		strings.Replace(string(data), `"Group": "automatic"`, `"Group": "secret_sample"`, 1),
		strings.Replace(string(data), `"Customer": 4`, `"client_secret": "secret_sample"`, 1),
		string(data) + "{}",
	} {
		out.Reset()
		err := report(strings.NewReader(bad), &out)
		if err == nil || out.Len() != 0 || strings.Contains(err.Error(), "secret_sample") {
			t.Fatal("accepted invalid or sensitive input")
		}
	}
}

func TestContributionSeparatesChannelsAndOpenWindows(t *testing.T) {
	const data = `{"AsOf":"2027-02-26T00:00:00Z","Exposures":[
{"Merchant":"sample","SKU":"food","Channel":"web","Customer":1,"Group":"automatic","At":"2027-01-01T00:00:00Z",
"Entries":[{"At":"2027-01-02T00:00:00Z","Support":5}]},
{"Merchant":"sample","SKU":"food","Channel":"web","Customer":2,"Group":"automatic","At":"2027-01-01T00:00:00Z"},
{"Merchant":"sample","SKU":"food","Channel":"email","Customer":3,"Group":"automatic","At":"2027-01-02T00:00:00Z"},
{"Merchant":"sample","SKU":"food-large","Channel":"web","Customer":1,"Group":"automatic","At":"2027-01-01T00:00:00Z"},
{"Merchant":"another","SKU":"food","Channel":"web","Customer":1,"Group":"automatic","At":"2027-01-01T00:00:00Z"}
]}`
	var out bytes.Buffer
	if err := report(strings.NewReader(data), &out); err != nil {
		t.Fatal(err)
	}
	var rows []contribution
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil || len(rows) != 4 || rows[0].TotalCents != -5 || rows[0].PerEligibleCents == nil || *rows[0].PerEligibleCents != -3 || rows[1].Observing != 1 || rows[1].PerEligibleCents != nil || rows[2].SKU != "food-large" || rows[3].Merchant != "another" {
		t.Fatal(out.String(), err)
	}
}
