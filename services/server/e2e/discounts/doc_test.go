// Package discounts holds the D8 end-to-end discount acceptance (plan
// 2026-12-10-s4-d8-discount-acceptance): usage limits under concurrency, code replay, release on
// cancel, the 100,000-code batch resuming after a kill, cart, order and simulate agreeing to the
// cent, and partial refunds attributing discounts back.
//
// Each scenario is written once against a driver port and runs twice: against an in-memory fake
// (with deliberate faults) to prove the scenario rejects the bug class it guards, and against the
// real store. The real drivers (store_test.go) start the Admin API, Storefront and Jobs runtimes
// on a pgtest database clone and speak HTTP to their handlers, the same way
// services/server/internal/bootstrap/native_webhook_test.go does; fixtures without an HTTP entry
// (settings, catalogue, tax rates) are written with SQL.
package discounts
