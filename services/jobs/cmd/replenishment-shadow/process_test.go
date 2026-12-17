package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/domain/payments"
)

// The parent supplies synthetic store facts and verifies the projection as
// the recipient. The worker receives only the input and its own signing key.
func TestIndependentShadowWorker(t *testing.T) {
	type input struct {
		Ticket   payments.ShadowTicket
		Scenario json.RawMessage
		Signer   ed25519.PrivateKey
	}
	if os.Getenv("MERQA_SHADOW_CHILD") == "1" {
		var in input
		if err := json.NewDecoder(os.Stdin).Decode(&in); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := run(bytes.NewReader(in.Scenario), &out); err != nil {
			t.Fatal(err)
		}
		var rows []struct {
			Cycle    int
			Decision string
			Price    json.RawMessage
		}
		if err := json.Unmarshal(out.Bytes(), &rows); err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.Cycle == in.Ticket.Cycle && row.Decision == "projected" {
				var compact bytes.Buffer
				if err := json.Compact(&compact, row.Price); err != nil {
					t.Fatal(err)
				}
				in.Ticket.Quote = sha256.Sum256(compact.Bytes())
				signed, err := in.Ticket.Sign(in.Signer)
				if err != nil {
					t.Fatal(err)
				}
				if err := json.NewEncoder(os.Stdout).Encode(signed); err != nil {
					t.Fatal(err)
				}
				return
			}
		}
		t.Fatal("no projection")
	}
	data, err := os.ReadFile("testdata/two-cycles.json")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2027, 2, 3, 14, 0, 0, 0, time.UTC)
	expected := payments.ShadowTicket{
		Store: uuid.New(), Contract: uuid.New(), Version: 1, Cycle: 2, Authorization: 2, MerchantGeneration: 3,
		Order: 17, Inventory: uuid.New(), Expires: now.Add(time.Minute).Unix(),
	}
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(input{expected, data, priv})
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestIndependentShadowWorker$")
	cmd.Env = []string{"MERQA_SHADOW_CHILD=1"}
	cmd.Stdin = bytes.NewReader(body)
	result, err := cmd.Output()
	if err != nil {
		t.Fatal(err, string(result))
	}
	var signed payments.SignedShadowTicket
	if err := json.NewDecoder(bytes.NewReader(result)).Decode(&signed); err != nil {
		t.Fatal(err)
	}
	expected.Quote = sha256.Sum256([]byte(`{"Unit":3599,"Shipping":0,"Tax":0,"Total":3599}`))
	if !signed.Matches(pub, expected, now) {
		t.Fatal("independent worker projection rejected")
	}
	for _, alter := range []func(*payments.ShadowTicket){
		func(p *payments.ShadowTicket) { p.Cycle++ }, func(p *payments.ShadowTicket) { p.Version++ },
		func(p *payments.ShadowTicket) { p.Authorization++ }, func(p *payments.ShadowTicket) { p.MerchantGeneration++ },
		func(p *payments.ShadowTicket) { p.Quote[0]++ }, func(p *payments.ShadowTicket) { p.Inventory = uuid.New() },
		func(p *payments.ShadowTicket) { p.Store = uuid.New() }, func(p *payments.ShadowTicket) { p.Order++ },
	} {
		changed := expected
		alter(&changed)
		if signed.Matches(pub, changed, now) {
			t.Fatal("accepted stale facts")
		}
		tampered := signed
		tampered.Ticket = changed
		if tampered.Matches(pub, changed, now) {
			t.Fatal("accepted forged ticket")
		}
	}
	if signed.Matches(pub, expected, now.Add(time.Minute)) {
		t.Fatal("accepted expired ticket")
	}
}
