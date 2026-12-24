# Merchant team

> **Transitional contract.** The [standalone baseline](README.md#standalone-baseline) governs data ownership, deployment and dependencies.

Team membership, invitations and role management are paid EE features. Core `memberships` continues to represent owners only. EE keeps employees in `team_members` and invitations in `team_invitations`, exposes optional member-resolution/store-list hooks, and installs authorization before every Huma route is registered. OSS neither registers these hooks/routes nor ships the team UI. Shared schema metadata alone grants no employee access. Billing is SaaS-only and is specified separately.

## Roles and grants

| Role | Default capabilities |
|---|---|
| Owner | All store capabilities, including team, billing, connections, publish/withdraw and sensitive settings. Cannot be assigned or demoted by team APIs. Another active owner may suspend, reactivate or remove an owner, but never the last active owner (see Suspension). |
| Staff | Products/inventory, orders, customers, discounts, files and content read/write; analytics read. |
| Marketer | Products read; discounts, content/files and translations read/write; markets read; analytics read. No orders/customer personal data. |
| Designer | Products read; content/files, visual themes and translations read/write; markets read. No orders/customer personal data. |
| Developer | Products read; content/files, themes including code, markets and custom-data definitions read/write. No orders/customer personal data. |

Translators read markets because the translation workbench (Admin › Markets › Translations) starts from the market languages; `markets.read` covers market settings, catalogs and market prices, none of which they can change, and the Admin still opens the Markets and Catalogs screens only with `markets.write`. Theme text is written into the theme, so translating it additionally needs `themes.write` (designer, not marketer).

Besides these four built-in roles a store defines its own roles (see Custom roles).

`orders.refund` and `products.delete` are explicit additional grants, disabled by default for every employee with a built-in role. Refund can only be added to a role with orders access; product deletion only to a role with product write access. `products.delete` covers every delete that removes catalog records: trashing a product, deleting a category (Woo deletes categories for good) and the `delete` list of `PATCH /products/{id}/variations` (the handler checks it, 403 `permission_required`, since the operation also edits). Developer device tokens get no more than the Admin: a revision preview needs `themes.write` and the market list `markets.read`. Owner permission is never inherited from an employee input. Unknown roles, grants and API operations fail closed. All operation IDs have explicit classifications; resource-dependent content/metafield operations also check the resource kind. Native customer/order metafields require customer/order access, even when the employee can manage definitions.

Owner-only: credentials/OAuth configuration and callbacks that change connections, store name/connection/storefront password, inventory restriction setting, activity log, team and billing. Employees may read public shop display metadata. Theme editing does not grant the storefront password or connection management. Every employee request resolves current membership/grants; changing or removing a member affects their next request, without requiring sign-out. Already-authorized in-flight external work is not revoked retrospectively.

Installed apps (`apps.md`, `app-shell.md`): installing, authorizing and uninstalling an app, and seeing, exporting or deleting the data an uninstalled app left in the store (`app-data.md` "Data left after an uninstall"), are owner-only (`integrations.manage`). Every member may ask which installed apps are theirs to open, pin them in their own menu and open them; which apps those are, and what the member may do inside each, is the member's share of the app's scopes by the table in `app-shell.md` (an employee holds `products.read` in the base set, so an app that reads the catalog is open to every employee; an app that only works with discounts is open to those with a discounts permission). A suspended or removed member gets no app and no session from their next request.

Admin retrieves `/api/v1/team/access` under the selected store, gates routes before mounting data queries, filters navigation, and checks restricted actions. Direct API requests enforce the same policy independently. Store-scoped query caches and access data cannot cross stores. OSS has no Team & permissions or Billing setting, including direct bookmarked sections.

## Custom roles (2026-11-16)

A store's owner defines up to 20 custom roles and assigns them to employees and invitations like a built-in role. Owner stays the only role with team, billing, connection, integration-credential and store-settings access: those permissions (`team.manage`, `billing.manage`, `integrations.manage`, `settings.manage`) are not selectable, so no custom role can reach them.

**Permission catalogue** (server-owned, `services/api/internal/ee/modules/team/policy.go`; Admin renders what the API returns):

- Every employee, built-in or custom, always has the base set: `products.read`, `content.read`, `files.read`, `themes.read`, `definitions.read`, `resources.read`, `shop.read`, `team.access`.
- The Read only preset selects every selectable read permission, including `markets.read`. File changes require explicit `files.write`, included in the four built-in roles.
- A custom role adds any subset of the selectable permissions:

| Permission | Requires | Also includes |
|---|---|---|
| `products.write` | | |
| `products.delete` | `products.write` | |
| `orders.read` | | |
| `orders.write` | `orders.read` | |
| `orders.refund` | `orders.write` | |
| `customers.read` | | |
| `customers.write` | `customers.read` | |
| `discounts.read` | | |
| `discounts.write` | `discounts.read` (included automatically) | `discounts.read` |
| `content.write` | | |
| `themes.write` | | |
| `themes.code` | `themes.write` | |
| `files.write` | | |
| `markets.read` | | |
| `markets.write` | | `markets.read` |
| `translations.write` | | `markets.read` (the translation workbench starts from the market languages) |
| `definitions.write` | | |
| `analytics.read` | | |

The API expands a selection containing `discounts.write` to include `discounts.read`, including when listing previously saved roles. The role editor shows both selections. Unknown and owner-only permissions and other missing requirements return 422 `invalid_permissions`. The built-in roles are exactly expressible as selections (Staff = products.write, orders.read/write, customers.read/write, discounts.write, content.write, analytics.read; and so on), and the roles listing returns them in those terms so a custom role can start from one. In a custom role `orders.refund` and `products.delete` are part of the role; a member with a custom role carries no additional grants.

**Storage**: `team_roles` (store-scoped; name 1–60 characters, unique per store ignoring case and never "Owner" or a built-in role name; description up to 200; selected permissions; revision from a never-reused sequence). `team_members.role_id` and `team_invitations.role_id` reference it with a store-scoped foreign key; `role` is then `custom`. A member row is custom exactly when it has a `role_id`.

**Semantics**

- Access is resolved per request from the role's current permissions, so editing a role changes what each of its members may do on their next request, without sign-out. A stored permission that is no longer in the catalogue fails closed: the member has no access until the role is saved again.
- Create, update and delete run under the store-row lock, require an active owner, and write audit in the same transaction: `team.role_created`, `team.role_updated` (before/after name and permissions), `team.role_deleted`. Update and delete carry `expected_revision`; a stale or missing role answers 409 `team_changed`.
- A role assigned to any member (suspended included) or to a pending invitation cannot be deleted: 409 `role_in_use`. Reassign or remove those first. Accepted, revoked and expired invitations do not block deletion; they lose their role reference.
- Inviting or updating a member with `role: custom` needs the `role_id` of a role of this store; an unknown ID (another store's, or one deleted meanwhile) answers 409 `team_changed`. Acceptance re-reads the role under the lock.
- Name collisions answer 409 `role_name_taken`; a reserved or empty name 422 `invalid_role`; the 21st role 422 `role_limit`.
- Seat limits, suspension and the last-owner rules are unchanged; a custom role is an employee role. Developer device grants intersect the role's permissions like any employee's. The store list reports such a membership's role as `custom`.

## Invitations and member lifecycle

- Owner may invite a normalized email with one employee role and valid optional grants. A cryptographically random 32-byte token is returned only once; only SHA-256 is stored. Expiry is seven days. Reissuing an invitation revokes the old pending token. Existing members/owners are not silently changed by an invitation.
- Invitation links use `/join-team#token=...`; the client removes the fragment before submitting it in a POST body. No query-string token, log token or external redirect target. The owner copies and shares the link; this feature does not send mail through an unconfigured mail provider.
- Acceptance requires a signed-in account whose normalized email matches the invitation. Store identity comes from the token's database row, never from a submitted store ID. Transactionally lock and consume the invitation, insert membership and record audit metadata. Concurrent acceptance grants once. Replay by the accepted account is idempotent only while the corresponding membership still exists; it never restores removed membership.
- Revoked/expired/unknown tokens do not grant access. The invited user can request a new invitation from the owner. Revocation and acceptance serialize on the invitation/store lock. A different account cannot consume or inspect the invitation's private details.
- Owner changes role/grants of employees, or removes any other member, using an expected membership revision. Revisions are never reused after removal and re-invitation, so a stale form cannot edit a new membership. A stale update returns 409; reloading is explicit. Owner rows remain in the separate core table: role/grant updates cannot target them, while suspend, reactivate and remove can (below). Transactional audit records IDs, old/new role and grant names, never invitation tokens.
- No employee operation may add an owner, alter a different store, create a permanent invitation, assign arbitrary grants or bypass an expired/revoked invite.

## Suspension (2026-11-07)

Shopify-style deactivation, for owners and employees alike. A suspended member keeps their row, role and grants but has no access to this store: every access check reads only active rows (session resolution, employee resolution, developer device grants, integration-token and Google owner checks), and the store leaves their store list. Access is resolved per request, so the next request after suspension is refused with 403, as for a removed member; their sessions stay valid for other stores. Reactivation restores the same role and grants. Integration tokens and applications are store credentials and are not revoked when the person who created them is suspended or removed; developer device grants are personal and stop with the membership.

Owner rows (`memberships`) carry a revision from their own never-reused sequence, like `team_members`. Suspend, reactivate and remove run under the store-row lock, require an active owner as actor, and check in this order:

1. The target is a member of this store, else 409 `team_changed`.
2. Suspending or removing an active owner when no other active owner remains: 409 `last_owner` ("A store needs at least one active owner"). Suspended owners can always be removed.
3. The target is the actor: 422 `team_self` ("You can't suspend or remove yourself"). Leaving a store is a separate, not yet built flow.
4. `expected_revision` matches and the state changes (suspend needs an active member, reactivate a suspended one), else 409 `team_changed`. Success bumps the revision.

Audit actions: `team.suspended`, `team.reactivated`, `team.removed` (resource = user ID, changes = role). Updating an employee's permissions keeps their suspension. A suspended member cannot be re-invited (they are still a member); reactivate or remove them instead. Changing role between owner and employee (ownership transfer) is not offered by these APIs.

## API shape

Account-level: `POST /api/v1/team/accept` (`token`) → store ID (requires session, no selected-store header).

Store-level (session and instance membership): `GET /api/v1/team/access` → role, permissions; owner-only `GET /api/v1/team` → owners/employees and pending invitations; `POST /api/v1/team/invitations` → invitation ID, token, expiry; `DELETE /api/v1/team/invitations/{invite_id}`; `PATCH /api/v1/team/members/{user_id}` (`role`, `grants`, `expected_revision`; employees only); `POST /api/v1/team/members/{user_id}/suspend` and `/reactivate` (`expected_revision`); `DELETE /api/v1/team/members/{user_id}` (`expected_revision`; owners and employees). Roster members carry `status` (`active` | `suspended`) and `revision` (owners included). Owner-only role management: `GET /api/v1/team/roles` → `permissions` (the selectable catalogue: `key`, `requires`) and `roles` (built-in and custom: `id` for custom roles, `key` — the built-in key or `custom` —, `name`, `description`, `builtin`, selected `permissions`, `revision`, and how many `members` and pending `invitations` use it); `POST /api/v1/team/roles` (`name`, `description`, `permissions`) → role; `PUT /api/v1/team/roles/{role_id}` (same plus `expected_revision`) → role; `DELETE /api/v1/team/roles/{role_id}` (`expected_revision`). Assignments (`POST /team/invitations`, `PATCH /team/members/{user_id}`) accept `role: custom` with `role_id` (required exactly then; `grants` must be empty). Roster members and invitations carry `role_id` and `role_name` (the custom role's name, else empty); `GET /team/access` carries `role_name` likewise.

IDs are scoped by verified store. Responses are private/no-store. Admin OpenAPI is generated from Go.

Platform tables contain only platform access metadata. Woo products/orders/customers remain in Woo. This contract does not authorize sending real invitations or modifying real users while testing; tests own disposable local accounts and stores.

Analytics reports require `analytics.read`. Collection settings require `settings.manage`. Skip settings requests and management actions without that permission.

Developer device grants are a separate capability intersection. Browser approval
requires current membership and every requested capability. `theme.read` requires
`themes.read`. Both `theme.preview` and `theme.publish` require `themes.write`.
`theme.write` requires `themes.code`. A device needs explicit publish consent.
Account-level attempt inspection and device
revocation still require a browser session. Dedicated bearer handlers resolve
current membership directly; they never populate generic Admin identity.

Custom roles may add `support.read` for inbox search, conversation history and private downloads. `support.reply` requires `support.read` and grants replies, takeover, release and resolution. Existing employee roles receive neither automatically.
