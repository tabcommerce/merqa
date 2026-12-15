# Public HTTP probes

Public HTTPS on port 443, verified TLS, no environment proxy, bounded header/body callers and request timeouts. Every actual dial resolves all DNS answers, rejects private/reserved ranges, then dials a validated IP with original hostname TLS verification. Connections are not pooled across probes. Redirects are at most three hops and revalidated; signed callers use `New(false)` and never forward credentials through redirects. Callers own response body caps and application validation. Tests inject resolver/dial plumbing only; production has no private-network escape flag.
