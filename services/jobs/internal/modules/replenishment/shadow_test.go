package replenishment

import (
	"testing"
	"time"
)

func sample() Scenario {
	o := Offer{SKU: "food", Market: "US", Currency: "USD", Quantity: 1, Available: 2, Regular: 3999}
	due := time.Date(2027, 2, 3, 14, 0, 0, 0, time.UTC)
	return Scenario{Choice: "shadow", Zone: "America/New_York", Anchor: "2027-01-06T09:00", Weeks: 4, DiscountBPS: 1000, First: o, Events: []Event{
		{Action: "notice", At: due.Add(-72 * time.Hour), Cycle: 2, Accepted: true, Offer: o}, {Action: "due", At: due, Cycle: 2, Offer: o},
	}}
}

func TestShadowAdmission(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		modify     func(*Scenario)
	}{
		{"unchanged", "projected", func(s *Scenario) {}},
		{"sale", "projected", func(s *Scenario) { s.Events[1].Offer.Sale = 3300 }},
		{"late", "notice_blocked", func(s *Scenario) { s.Events[0].At = s.Events[0].At.Add(time.Second) }},
		{"failed", "notice_blocked", func(s *Scenario) { s.Events[0].Accepted = false }},
		{"outage", "paused", func(s *Scenario) { s.Events[1].At = s.Events[1].At.Add(6*time.Hour + time.Second) }},
		{"over cap", "confirmation_required", func(s *Scenario) { s.Events[1].Offer.Regular = 4200 }},
		{"over notice", "confirmation_required", func(s *Scenario) { s.Events[0].Offer.Sale = 3300 }},
		{"shipping", "confirmation_required", func(s *Scenario) { s.Events[1].Offer.Sale = 3200; s.Events[1].Offer.Shipping = 1 }},
		{"stock", "stock_shortage", func(s *Scenario) { s.Events[1].Offer.Available = 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := sample()
			tc.modify(&s)
			s.Events = append(s.Events, s.Events[1])
			rows, err := Replay(s)
			if err != nil || rows[2].Decision != tc.want || rows[3].Decision == "projected" {
				t.Fatal(rows, err)
			}
			if tc.name == "sale" && rows[2].Price.Total != 3300 {
				t.Fatal("stacked discount")
			}
		})
	}
}

func TestCivilTime(t *testing.T) {
	zone, _ := time.LoadLocation("America/New_York")
	for local, want := range map[string]string{"2027-03-14T02:30": "2027-03-14T07:00", "2027-04-11T02:30": "2027-04-11T06:30", "2027-11-07T01:30": "2027-11-07T05:30"} {
		wall, _ := time.Parse(minute, local)
		if got := resolve(wall, zone).Format(minute); got != want {
			t.Fatal(got, want)
		}
	}
}

func TestSkipPauseResumeCancel(t *testing.T) {
	s := sample()
	action := func(name string, cycle int) Event { return Event{Action: name, At: s.Events[0].At, Cycle: cycle} }
	resume := action("resume", 3)
	resume.Date = "2027-04-01"
	s.Events = []Event{s.Events[0], action("skip", 2), action("pause", 3), resume, action("cancel", 4), action("resume", 4), s.Events[1]}
	rows, err := Replay(s)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"initial", "notified", "skipped", "paused", "resumed", "cancelled", "cancelled", "cancelled"} {
		if rows[i].Decision != want {
			t.Fatal(rows)
		}
	}
	if rows[3].Due.Format(minute) != "2027-03-03T14:00" || rows[5].Due.Format(minute) != "2027-04-01T13:00" {
		t.Fatal(rows)
	}
}

func TestInterestAndReminderCannotRenew(t *testing.T) {
	s := sample()
	s.Choice = "interest"
	if _, err := Replay(s); err == nil {
		t.Fatal("accepted renewal")
	}
	s.Events = nil
	rows, err := Replay(s)
	if err != nil || len(rows) != 2 || rows[0].Price.Total != 3999 || rows[1].Decision != "interest_only" || !rows[1].Due.IsZero() {
		t.Fatal(rows, err)
	}
	s.Choice = "reminder"
	offer := s.First
	offer.Regular = 4200
	due := sample().Events[1].At
	s.Events = []Event{{Action: "remind", At: due, Accepted: true}, {Action: "open", At: due, Offer: offer}}
	if _, err := Replay(s); err == nil {
		t.Fatal("no opt-in")
	}
	s.OptIn = true
	rows, err = Replay(s)
	if err != nil || rows[2].Decision != "ordinary_quote" || rows[2].Price.Total != 4200 {
		t.Fatal(rows, err)
	}
	s.Events[0].Accepted = false
	if _, err := Replay(s); err == nil {
		t.Fatal("opened suppressed reminder")
	}
}

func TestRejectSubstitution(t *testing.T) {
	for _, alter := range []func(*Offer){
		func(o *Offer) { o.Quantity++ }, func(o *Offer) { o.SKU = "other" },
		func(o *Offer) { o.Market = "CA" }, func(o *Offer) { o.Currency = "CAD" },
		func(o *Offer) { o.Regular = 0 }, func(o *Offer) { o.Shipping = -1 },
	} {
		s := sample()
		alter(&s.Events[1].Offer)
		if _, err := Replay(s); err == nil {
			t.Fatal("invalid offer accepted")
		}
	}
}

func TestNoticeInvalidation(t *testing.T) {
	s := sample()
	failed := s.Events[0]
	failed.Accepted = false
	s.Events = []Event{s.Events[0], failed, s.Events[1]}
	rows, err := Replay(s)
	if err != nil || rows[3].Decision != "notice_blocked" {
		t.Fatal(rows, err)
	}
}

func TestNativeTaxAndRounding(t *testing.T) {
	o := sample().First
	o.Quantity = 2
	o.TaxE4 = 72500
	o.Shipping = 300
	p, err := o.quote(1000)
	if err != nil || p != (Price{Unit: 3599, Tax: 522, Shipping: 300, Total: 8020}) {
		t.Fatal(p, err)
	}
}
