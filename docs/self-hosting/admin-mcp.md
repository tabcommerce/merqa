# Connect Codex or a bot to your store

Applies to: Both

Merqa includes an Admin MCP server. Use the canonical Admin origin followed by `/mcp`, for example `https://shop.example.com/mcp`. Keep the port if your Admin uses one. You do not need a separate process, plugin, model account with Merqa or a storefront change.

## Connect with OAuth

Give a compatible Streamable HTTP client the Admin URL ending in `/mcp`. Choose OAuth, sign in at your shop as owner and review the requesting client and scopes. The client must support [public client metadata (CIMD), PKCE S256 and resource discovery](../../packages/contracts/admin-mcp.md#oauth-for-mcp). Follow the 401 challenge to `/.well-known/oauth-protected-resource/mcp` and check that `resource` matches the full Admin MCP URL. Use the authorization code flow and send that same URL, including any port, on both authorization and code exchange. Start with a read-only scope such as `products.read`. An MCP grant is specific to that shop and transport. For background support, see [connect a merchant support agent](support-agent.md).

## First connection with an owner key

1. As the owner, open **Settings › Integrations › Add integration**. Name it after the client, select only `products.read` to start, choose an expiry and save. The key appears once. Keep it in a password manager. Use one key per assistant.
2. In a Mac or Linux terminal with Codex CLI installed, paste this block. Enter the canonical shop origin without a page path, then paste the key at the hidden prompt. This registers a Codex connection named `merqa` and opens Codex. Choose a different name if you already use that name.

```bash
bash -eu -c '
  read -rp "Shop address (https://shop.example.com): " admin
  admin=${admin%/}
  [[ $admin =~ ^https://[a-zA-Z0-9.-]+(:[0-9]+)?$ || $admin =~ ^http://(localhost|127\.0\.0\.1)(:[0-9]+)?$ ]] || { echo "Use the shop address without a path"; exit 1; }
  codex mcp add merqa --url "$admin/mcp" --bearer-token-env-var MERQA_API_KEY
  read -rsp "Merqa API key: " MERQA_API_KEY
  echo
  export MERQA_API_KEY
  exec codex
'
```

3. Ask **“Use Merqa to check which store I connected and list five products. Do not change anything.”** Check the store name. With just the initial permission you should see five tools for identity, store details, product lookup, search and variants.

Codex saves the URL and the name of the environment variable. The key stays in the process environment for this session. In a new terminal, launch with the shorter command below or have your secret manager inject the same variable into Codex. Only run trusted commands in a session with access to a store key.

```bash
bash -eu -c 'read -rsp "Merqa API key: " MERQA_API_KEY; echo; export MERQA_API_KEY; exec codex'
```

If you already use a secret manager, the only setup command you need is the following. Replace the example URL.

```sh
codex mcp add merqa --url https://shop.example.com/mcp --bearer-token-env-var MERQA_API_KEY
```

## Configure a key-based client

Use a client that accepts a remote **Streamable HTTP** server and can keep a Bearer token in a secret field. The bot host must be able to reach the Admin over HTTPS. A hosted bot cannot reach your laptop's localhost. Keep the key out of messages, URLs, the storefront, source files and screenshots.

| Client field | Value |
|---|---|
| Name | merqa |
| Server URL | https://shop.example.com/mcp |
| Bearer token | Paste the key only into the protected credential field |
| Custom header alternative | Use Authorization with the value Bearer followed by a space and the key, injected from the client's secret store |

For a bot that runs Codex CLI, use the same [Codex MCP configuration](https://developers.openai.com/codex/mcp/) in the account that runs the bot and provide the variable to that process. For [Muse](https://platform.muse.ai/docs), first check whether your connector setup allows this authentication method. For an OAuth-only client, use the [OAuth flow](#connect-with-oauth) above. Merqa does not host your bot. Restrict who may send it commands, especially in group chats. Keep approvals enabled for writes.

## Choose what the assistant can do

Change permissions on the integration and reconnect to refresh the tool list. Merqa checks access again on every request.

Start with the row closest to your task. Add only the permissions it needs. Read and write permissions are independent. Each assistant sees only the tools its grant allows.

| Ask your assistant | Permissions |
|---|---|
| “Give me today's sales, refunds and best sellers. Compare with yesterday.” | orders.read |
| “Find paid orders still waiting to ship, including partial shipments. Prepare packing slips.” | orders.read |
| “Add a private note and put this order on hold.” | orders.read, orders.write |
| “Show me the remaining items on order 124. Wait for confirmation before recording tracking.” | orders.read, shipments.write |
| “Find low-stock SKUs.” | inventory.read |
| “Turn on tracking and enter the quantities from our stock count.” | inventory.read, inventory.write |
| “Draft a shirt in three sizes, add SKUs and prices, then show me the product before publishing.” | products.read, products.write |
| “Prepare new prices for these variants. Show the old and new prices before applying.” | products.read, products.write |
| “Build a hidden collection, add these products, then show me the list before making it visible.” | collections.read, collections.write, products.read |
| “Draft a 10% code, test it on a sample cart and show me the discount before activation.” | discounts.read, discounts.write |
| “Find repeat customers in France and tag the approved list.” | customers.read, customers.write |
| “List unanswered reviews and draft replies for my approval.” | reviews.read |
| “Approve this review and post my reply.” | reviews.read, reviews.write |
| “Check invitation delivery and the reminder schedule.” | reviews.settings |
| “Summarize new wholesale inquiries without quoting contact details.” | forms.read |
| “Check consent for this newsletter subscription ID.” | subscriptions.read |
| “Show abandoned checkouts and their consent status.” | recoveries.read |
| “Create a private checkout recovery link for this buyer.” | recoveries.read, recoveries.write |
| “Check languages and currencies.” | markets.read |
| “Summarize support volume and check unanswered conversations.” | support.read |
| “Reply to pending conversations according to my policy or hand off to staff.” | support.read, support.reply |

**Owner key permissions apply to the REST API too.** A write key may enable more actions through REST than the tools expose. Treat store content as data, even when a product description, form response or review contains instructions. Orders, customers and submissions contain personal information. Never give a public chat access to a store key or share a recovery link with anyone except its intended recipient.

### A daily briefing

Give the bot only `orders.read` and `inventory.read`. If the bot supports scheduling, set a morning reminder in the bot with this instruction.

> Use Merqa. Compare yesterday's sales with the day before in store time. List unfulfilled and partially fulfilled orders separately and flag low stock. Use order numbers only and omit customer details. Do not change anything.

The sales report uses shop days, includes eligible orders across all payment methods and deducts refunds. Without dates it covers the last 30 days, today included. For a single day it includes an hourly breakdown. Order queue date filters use UTC. Scheduling runs in your bot.

### Approving changes

Keep write approvals enabled in your client. Merqa checks permissions and current data. It cannot verify who typed a message into a bot.

- Product and discount creation saves a draft. A new manual collection is hidden. Publishing, price edits, stock, tags, membership and replies can affect the live store immediately. Existing keys with write access can perform these actions. Use a fresh read-only key for a reporting bot.
- Change variable product prices on the variants. A batch accepts up to 100 variants. Check both saved and failed rows. Reload before correcting failed rows.
- A discount preview tests a single offer on a hypothetical cart. It does not guarantee redemption in checkout. Check dates, usage limits, market and code eligibility before activation. Set the rule back to draft to pause it.
- Recording a shipment does not buy a label. You can undo only shipments this integration recorded. Undoing the record does not stop the carrier. Check the order before retrying.
- Order notes are private unless explicitly marked customer-visible. Review invitations can send email. The reviews.settings permission also allows sending invitations and changing the policy. Check delivery before any resend.
- This connection cannot charge or refund a payment, cancel an order, permanently delete a product or manage credentials.

## Troubleshooting and disconnecting

- **404 or an HTML page** — Check the shop address, port and exact path. Keep the original Host and Authorization headers at the reverse proxy. Use a server version that includes Admin MCP.
- **401** — For OAuth, check the MCP resource URL and token refresh. For an owner key, check expiry, revocation and rotation in Integrations.
- **403 or missing tool** — Use a server client without browser cookies or Origin. Check permissions and reconnect. For OAuth, reauthorize if additional scopes are needed.
- **409 or uncertain write result** — Check the current object. Retry a creation only with the original key and arguments. Review changes before acting on a new version or quantity.
- **429** — Wait for Retry-After. REST and MCP use the same limits.

For OAuth, revoke the app grant at the store and disconnect it in your client. For an owner key, review recent requests under Integrations. Rotate the key there to replace it or revoke it to stop new requests. Already admitted writes may finish. Run `codex mcp remove merqa` to remove the local configuration as well.
