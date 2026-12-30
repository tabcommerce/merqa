---
name: security-boundary-review
description: Review Merqa permissions, store identity, payment handling, webhooks, uploads, exports, OAuth and origin boundaries before planning and at final review.
---

# Review the boundaries that change

Name the actor, the resource, the authority for the decision and the effect
that must be prevented. Trace the same decision through alternate routes,
workers, retries and restores. Pair each changed rule with an allowed case
and a denied case using synthetic data. Verify that denial leaves no business
effect, including scheduled work.

- **Routing and access.** Follow [the host contract](../../../packages/contracts/admin-host.md).
  The canonical shop serves Admin and storefront by path. Additional shop domains
  serve shoppers only. Check origin, session type, role, scope and resource access
  at the server. Keep authenticated responses out of public caches. Apply the
  same resource rules to API and MCP operations.
- **External apps.** Check the [app contract](../../../packages/contracts/external-apps.md)
  for consent, redirect matching, issuer binding, PKCE, scope and revocation.
  Verify frame origin, source window and nonce for approved embedded entries.
  Keep durable credentials and owner consent under Admin control.
- **Payments and outbound requests.** Bind merchant account and amounts to trusted
  records. Keep provider credentials inside the payment boundary. Validate the
  destination and allowed operation before dispatch. Follow the provider contract
  for authenticating notifications. Reconcile uncertain outcomes outside locks,
  then check the current version before committing an effect once.
- **Uploads and downloads.** Derive object names and access from server-side
  identity. Check size, content, lifetime and ownership. Keep private files
  outside the web root and serve untrusted media under the documented policy.
  Check that expiry and deletion also apply to alternate delivery paths.
- **Migration.** Review database grants, export membership, manifest identity,
  credential resealing and restore into a clean store. Keep import sources
  read-only. Use disposable instances and test keys.

At final review, match each changed boundary to a named test and its result.
Record residual risks without secrets or customer data. Follow
[private reporting guidance](../../../SECURITY.md) for sensitive findings.
