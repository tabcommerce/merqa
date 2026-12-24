# Merchant support wake-ups

The merchant authorizes a client with `support.read`. A wake-up means the client
should read its pending inbox. It gives no authority to read messages or send
replies. The merchant runs the client and supplies any model. Merqa never sends
customer text, files, identities, conversation IDs or access tokens in a wake-up.

External applications must use a callback host listed in their installed
manifest's `merqa.webhook_hosts`. For a [standard MCP client](admin-mcp.md#oauth-for-mcp),
the approved host comes from its client ID URL. The store rechecks the host
before delivery.
One callback per integration token and delivery kind is active. Registering a
different callback for that kind replaces the old one. Removing a subscription
is idempotent and scoped to its token. Callback URLs and credentials are sealed
together. They are never returned by the subscription API or included in logs.
Use a public HTTPS endpoint on port 443. Connections validate DNS answers and
pin public addresses. Redirects, embedded credentials and proxies are disabled.

## Event

Both delivery kinds receive an HTTP POST with JSON such as

```json
{
  "eventId": "f76aaebf-c95d-49c9-b876-87aa835642da",
  "name": "support.pending",
  "timestamp": "2026-12-24T05:32:45Z",
  "data": {"queue": "support.pending"},
  "cursor": null
}
```

The timestamp marks creation of the queue signal. A worker coalesces pending
changes into one signal per callback. It checks the current grant and the bot
queue before sending. A human takeover or reply removes that conversation from
the queue. An already dispatched request may still arrive. Always fetch the
latest version before replying. Acknowledge delivery quickly and drain the
queue independently. On startup, after disconnects and periodically, check
the pending inbox even if no event arrived. No event replay is offered.

* [MCP Events](https://developers.openai.com/plugins/build/mcp-events) uses
  `support.pending` with empty arguments. The signing secret is `whsec_`
  followed by base64 encoding of 24–64 bytes. Before activation a signed
  verification POST contains `type: "verification"` and a random `challenge`.
  Echo the challenge as JSON with 2xx status. Successful verification for
  identical credentials is cached for five minutes. The default and maximum
  subscription duration is seven days, bounded by the grant lifetime.
  Renew before `refreshBefore` with the same URL and secret. After access
  token rotation, subscribe with the new token to extend the deadline. Signature headers are
  `X-MCP-Subscription-Id`, `webhook-id`, `webhook-timestamp` (Unix seconds)
  and `webhook-signature` (the prefix `v1,` and base64 HMAC-SHA256 of
  `id.timestamp.body` using the decoded key and exact POST bytes).
  Event receipt requires 2xx.
* [Grok Bot routine triggers](https://docs.grok.com/grok-bot/routine-triggers)
  receive `Authorization: Bearer <routine key>`. Supply the raw key. The
  subscription lasts until token expiry. Register again after rotation.
  Only HTTP 200 acknowledges the trigger. Acknowledgment does not confirm
  execution or a reply.

An event retains its ID and body across retries. A failed attempt backs off
exponentially, with a 15-minute cap and at most ten attempts per signal. A lease lets another worker recover after a crash.
HTTP 410 removes the subscription and 413 drops the event. Delivery can repeat.
A new message during a send schedules another check. Subscriptions never hold
per-message histories or a second copy of the inbox.
