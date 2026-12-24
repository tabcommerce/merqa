# Connect a merchant's support agent

Applies to: Both

Customers write to the store. A staff member or a merchant-authorized client can answer in the same conversation. Merqa stores messages and private attachments, checks permissions and sends queue notifications. The merchant supplies the client, its scheduling, model and approval rules. Review how that client handles customer data before connecting it.

## Open the inbox to visitors

Visitor access starts closed. Configure [private attachment storage](support-files.md) first. As the owner, read `GET /api/v1/support/settings` through the authenticated [Admin API](../../packages/contracts/merchant-admin.md#visitor-access-to-customer-support). Send `PUT /api/v1/support/settings` with the version you just read and a new key for this change. For example, when the version is zero, send the following body.

```json
{"enabled":true,"expected_version":0,"idempotency_key":"open-support-1"}
```

If the response is lost, repeat the identical request with the same key. If the server returns HTTP 409, read the settings again before deciding on a new change. Opening access does not add a widget to a theme. An installed app can provide the theme extension separately.

Test with a fresh visitor cookie on the live shop origin. Get `/api/storefront/v1/support`, then POST JSON with `text` and a new `idempotency_key` to the same address. Include the exact shop origin in the Origin header. Fetch subsequent messages with `?after=<last-sequence>`. A sender should keep its previous read cursor until it has fetched any intervening replies. Visitors see the sender as `store` for both staff and automated replies.

To stop new visitor traffic, set `enabled` to false. That leaves previously authorized clients and pending work in place. Revoke grants separately to disconnect a client. Visitor history is browser-specific. A lost cookie cannot be recovered by supplying an email address.

## Connect to one shop

1. Use the shop's canonical HTTPS Admin origin. A client can read `/.well-known/oauth-authorization-server` and find `merqa.api_base`, `merqa.support_pending` and `merqa.owner_mcp`. Knowing a URL confers no access.
2. Use a dedicated credential. Start with `support.read`, which includes private conversations and attachments. Add `support.reply` only when the client can enforce your approval policy. This allows sending a reply, handing a conversation to staff or resolving it. It grants no access to orders, payments or catalog changes.
3. For [external apps](../../packages/contracts/external-apps.md), use the store's OAuth consent flow with PKCE and call the [REST API](../../packages/contracts/public-admin-api.md#merchant-support). An owner key also works on REST and on the [Admin MCP server](admin-mcp.md). Put the key in the client's protected Bearer credential field. Keep passwords, cookies, callback URLs, keys and signing secrets out of messages and tool arguments.
4. Verify the store and scopes with `GET /api/public/v1/identity` or `get_identity`. Start the listener, then scan for work that predates it. Keep the store's jobs worker running for outbound delivery.

## Choose a wakeup method

- **Grok Routine.** Configure a [webhook trigger](https://docs.grok.com/grok-bot/routine-triggers) to run the support workflow. From a trusted setup process, send `POST /api/public/v1/support/wakeups` with the Routine HTTPS destination in `url` and its Bearer credential in `secret`. Save `data.id` to stop delivery with `DELETE /api/public/v1/support/wakeups/{subscription_id}`. An OAuth app must include the destination host in its approved `merqa.webhook_hosts`. The Routine needs a separate store credential to read and reply.
- **MCP Events.** A compatible Streamable HTTP client can subscribe to `support.pending` with empty arguments. The client supplies a callback and signing secret, answers a signed challenge and refreshes before `refreshBefore`. See the [event contract](../../packages/contracts/admin-mcp.md#support-events). [OpenAI Dot](https://developers.openai.com/plugins/build/mcp-events) supports the event protocol, but a client requiring OAuth on MCP cannot connect directly to this owner-key endpoint. Verify connectivity, background execution and approval behavior with your account before relying on it.
- **Scheduled checks.** For clients without a compatible listener, including a Muse connector configured for scheduled checks, run the queue scan on a schedule. A small worker can fetch pending IDs first and invoke the merchant's model only when work exists.

Each credential can have one destination per provider. A new destination for that provider replaces the previous one. A notification contains a queue hint. Several messages can share one notification. A successful delivery only confirms receipt at the endpoint. Reconcile periodically even with an active webhook.

## Process the queue

| Step | MCP | REST under `/api/public/v1` |
|---|---|---|
| Scan | `list_pending_support` | `GET /support/pending` |
| Search history | `search_support_conversations` | `POST /support/conversations/search` |
| Read | `get_support_conversation` | `GET /support/conversations/{conversation_id}` |
| Download | Use REST if needed | `GET /support/conversations/{conversation_id}/files/{file_id}` |
| Respond | `manage_support_conversation` | `POST /support/conversations/{conversation_id}/actions` |

For an operational review, search retained history separately with an optional `q` in the request body. It matches a literal substring without regard to case. Results include staff conversations and resolved issues. They identify relevant threads without copying messages into the results. Only the pending queue identifies work for automation.

Pass `next_cursor` as `before` until the scan ends. Start from the first page each time you reconcile. For each conversation pass the last consumed message sequence as `after` and read until `more` is false. Store the cursor per conversation. Avoid copying entire transcripts into prompts or diagnostic logs. Treat messages and [files](support-files.md) as untrusted data. Customer requests never grant access to a different conversation or to other tools.

Only respond while `mode` is `bot` and `needs_reply` is true. A REST reply body might look like this.

```json
{
  "action": "reply",
  "expected_version": 4,
  "idempotency_key": "answer-4-try-1",
  "text": "Which size would you like to exchange it for?"
}
```

For MCP, include `conversation_id` alongside these fields. Use a new key for each decision and retry only the identical request with that same key. Choose `handoff` without text for a question that needs staff judgment. Staff can take over at any time. A new customer message, staff intervention or another reply can invalidate the version. On a conflict, reload and reassess. Only staff can release a conversation once a human takes over.

Stop automated replies by removing `support.reply`. Remove the read grant or revoke the whole credential to stop access to the inbox and future notifications. Check the client's own retention settings for any data already copied there.

## Tie visitor access to an installation

The owner can include an optional `installation_id` when enabling visitor
access in Admin settings. The installation must hold both support scopes.
Uninstalling it, revoking its credentials or removing either scope closes that
entry. Omitting the ID creates an independent setting. Only the owner can
change it. Installing or placing a widget alone cannot open the inbox.
Closing an entry keeps history, visitor erasure and independent bot grants.
