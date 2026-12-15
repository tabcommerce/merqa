package metaconversions

import "testing"

// CASE-CONV-NO-DELIVERY: a receipt that is not a complete, consenting purchase context ends its
// delivery as skipped on the first attempt, and Meta is never called.
func TestIneligibleReceiptsAreNeverDelivered(t *testing.T) {
	const receipt = "UPDATE commerce.order_operation_receipts SET "
	for name, change := range map[string]string{
		"consent refused":           receipt + `response=jsonb_set(response,'{marketing_consent}','false')`,
		"consent not a boolean":     receipt + `response=jsonb_set(response,'{marketing_consent}','"true"')`,
		"consent missing":           receipt + `response=response-'marketing_consent'`,
		"user agent missing":        receipt + `response=response #- '{user_data,client_user_agent}'`,
		"user agent empty":          receipt + `response=jsonb_set(response,'{user_data,client_user_agent}','""')`,
		"user agent oversized":      receipt + `response=jsonb_set(response,'{user_data,client_user_agent}',to_jsonb(repeat('a',513)))`,
		"no matching field":         receipt + `response=response #- '{user_data,client_ip_address}'`,
		"only invalid match fields": receipt + `response=jsonb_set(response,'{user_data}','{"client_user_agent":"shopper-ua","client_ip_address":"nowhere","em":"ada@example.test","fbp":"fb.2.1.1","fbc":"x"}')`,
		"context missing":           receipt + `response='{}'`,
		// Storefront's receipt of an order that is not paid yet: its event does not exist, and a forged one delivers nothing.
		"receipt still pending": receipt + `status='pending'`,
		"another action's key":  receipt + `action='checkout.settle'`,
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			f.start(t)
			f.exec(t, change)
			f.deliver(t, "skipped", "context_unavailable")
			// A second run finds a finished delivery: nothing is retried.
			f.deliver(t, "skipped", "context_unavailable")
			if len(f.g.Calls) > 0 {
				t.Fatalf("an ineligible receipt reached Meta: %v", f.g.Calls)
			}
		})
	}
}
