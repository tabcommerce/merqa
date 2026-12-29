// What kind of failure an error is, without any wording (shopper surfaces use this with their own string
// tables). Lookup order: exact code → code family → HTTP status → class default.
import type { Normalized } from './normalize'

/**
 * The error classes of ux-standard.md §二.1:
 * E1 field · E2 refused / permission · E3 failed / rate_limited · E4 unconfirmed · E5 conflict ·
 * E6 blocked / plan · E7 missing. `session` is a signed-out answer; `aborted` shows nothing.
 * E8 (background) is how a page places an error, not a class of the error itself.
 */
export type ErrorClass =
  | 'field'
  | 'refused'
  | 'permission'
  | 'failed'
  | 'rate_limited'
  | 'unconfirmed'
  | 'conflict'
  | 'blocked'
  | 'plan'
  | 'missing'
  | 'session'
  | 'aborted'

export type ClassifyContext = {
  /** The failed request changed something. Defaults to the method when the error knows it. */
  write?: boolean
  /** A write that is safe to send again as it is (it carries an idempotency key): a lost answer is a plain failure. */
  idempotent?: boolean
}

export type Classified = { cls: ErrorClass; source: 'code' | 'family' | 'status' | 'default' }

type Rule = ErrorClass | ((status: number, n: Normalized) => ErrorClass)

const fieldOr = (other: ErrorClass): Rule => (_status, n) => (n.fields.some((f) => f.path) ? 'field' : other)

/**
 * Exact codes the families below do not word right. Server codes come from
 * packages/contracts/errors/codes.json; app codes (plan_required, session, role…) from the app APIs.
 */
export const CODE_CLASSES: Record<string, Rule> = {
  // Generic huma codes (statusCodeName) and the Admin client's own.
  bad_request: fieldOr('refused'),
  unprocessable_entity: fieldOr('refused'),
  invalid: fieldOr('refused'),
  invalid_request: fieldOr('refused'),
  invalid_fields: 'field',
  validation_failed: 'field',
  unauthorized: 'session',
  unauthenticated: 'session',
  session: 'session',
  ops_unauthorized: 'session',
  invalid_credentials: 'refused',
  invalid_credential: 'refused',
  device_unauthorized: 'refused',
  invalid_bridge_request: 'refused',
  forbidden: 'permission',
  not_found: 'missing',
  conflict: 'conflict',
  gone: 'refused',
  internal_server_error: 'failed',
  bad_gateway: 'failed',
  service_unavailable: 'failed',
  gateway_timeout: 'unconfirmed',
  too_many_requests: 'rate_limited',
  api_unreachable: 'failed',
  http_error: 'failed',
  request_failed: 'failed',
  network: 'failed',

  // Woo / plugin.
  woo_unreachable: 'unconfirmed',
  bridge_unreachable: 'unconfirmed',
  bridge_too_old: 'blocked',
  store_unreachable: 'unconfirmed',
  store_error: 'failed',
  request_timeout: 'unconfirmed',
  woo_rejected: fieldOr('refused'),
  woo_not_connected: 'blocked',
  discount_writes_unavailable: 'blocked',
  not_connected: 'blocked',
  bridge_endpoint_unavailable: 'blocked',
  bridge_connect_unavailable: 'failed',
  connect_unavailable: 'failed',
  store_required: 'blocked',
  capability_unavailable: 'blocked',
  theme_data_capability: 'blocked',
  connection_not_confirmed: 'blocked',
  connect_not_ready: 'blocked',
  domain_not_ready: 'blocked',
  inplace_domain_connected: 'refused',
  origin_connected: 'refused',

  // Unknown outcome: the same change is still running or its answer was lost.
  in_progress: 'unconfirmed',
  connect_in_progress: 'unconfirmed',
  authorization_pending: 'unconfirmed',
  theme_schedule_pending: 'refused',
  store_exit_pending: 'refused',
  idempotency_conflict: 'refused',
  order_email_acknowledgement_required: 'refused',
  native_fallback_confirmation_required: 'refused',
  deploy_confirmation_required: 'refused',

  // Changed elsewhere.
  edit_conflict: 'conflict',
  version_conflict: 'conflict',
  password_changed: 'session',

  // Setup missing.
  billing_not_connected: 'blocked',
  email_provider_required: 'blocked',
  provider_required: 'blocked',
  not_configured: 'blocked',
  api_key_required: 'blocked',
  feeds_not_configured: 'blocked',
  site_verification_missing: 'blocked',
  installation_required: 'blocked',
  installation_unavailable: 'blocked',
  not_installed: 'blocked',
  reconnect: 'blocked',
  paused: 'blocked',
  app_credential_required: 'blocked',
  pickup_extension_required: 'blocked',
  billing_reconciliation_required: 'blocked',
  shipments_unavailable: 'blocked',
  storefront_unavailable: 'blocked',
  test_gateway_on: 'refused',

  // Shipping labels (G5): the store's own Shippo or Sendcloud account answered, or didn't.
  carrier_unavailable: 'failed',
  invalid_provider_response: 'failed',
  credential_rejected: 'blocked',
  shipment_rejected: 'refused',
  customs_rejected: 'refused',
  no_rates: 'refused',
  rate_expired: 'refused',
  rate_mismatch: 'refused',
  label_conflict: 'refused',
  label_unavailable: 'refused',
  provider_without_points: 'refused',

  // Plan.
  feature_required: 'plan',
  limit_reached: 'plan',
  seat_limit: 'plan',
  domain_limit: 'plan',
  subscription_required: 'plan',
  plan_required: 'plan',
  plan_feature_not_allowed: 'plan',
  store_limit: 'plan',
  store_quota: 'plan',
  market_discounts_unavailable: 'plan',
  theme_market_overrides_unavailable: 'plan',
  billing_plan_unavailable: 'refused',

  // Permission.
  permission_denied: 'permission',
  permission_required: 'permission',
  owner_required: 'permission',
  insufficient_scope: 'permission',
  store_forbidden: 'permission',
  team_forbidden: 'permission',
  connect_forbidden: 'permission',
  access_mismatch: 'permission',
  role: 'permission',
  registration_closed: 'refused',
  // Hosted sign-up's security check (account-recovery.md "Admin implementation guide"). A page that sent no proof
  // is out of date; a proof refused after the Admin's one fresh retry, or a check that couldn't run, can be tried again.
  signup_proof_required: 'refused',
  signup_proof_invalid: 'failed',
  signup_proof_offline: 'failed',
  signup_proof_incomplete: 'failed',
  setup_token_invalid: 'refused',
  setup_token_unconfigured: 'blocked',
  operation_not_open: 'refused',

  // Refused: retrying won't help.
  last_owner: 'refused',
  store_exit_blocked: 'refused',
  store_exited: 'refused',
  theme_is_live: 'refused',
  primary_domain: 'refused',
  domain_serves_market: 'refused',
  apps_installed: 'refused',
  credential_active: 'refused',
  customer_unsubscribed: 'refused',
  not_eligible: 'refused',
  not_published: 'refused',
  not_retryable: 'refused',
  ops_refused: 'refused',
  theme_library_full: 'refused',
  theme_catalog_changed: 'refused',
  theme_not_updatable: 'refused',
  theme_publication_pinned: 'refused',
  theme_revision_incomplete: 'refused',
  theme_up_to_date: 'refused',
  theme_upload_incomplete: 'refused',
  export_incomplete: 'refused',
  team_self: 'refused',
  automatic_code_assigned: 'refused',
  bcc_not_allowed: 'refused',
  recipient_suppressed: 'refused',
  fulfillment_held: 'blocked',
  merqa_inventory_locked: 'blocked',
  not_a_draft: 'conflict',
  not_payable: 'refused',
  not_refundable: 'refused',
  order_mail_unsupported: 'blocked',
  order_mail_failed: 'failed',
  order_mail_unconfirmed: 'unconfirmed',
  order_operation_unsupported: 'blocked',
  order_paid: 'conflict',
  order_shipped: 'conflict',
  refund_unconfirmed: 'unconfirmed',
  refund_by_receipt: 'refused',
  rest_invalid_param: 'field',
  return_already_received: 'conflict',
  shipment_linked: 'refused',
  shipment_reversed: 'conflict',
  shipping_locked: 'refused',
  condition_required: 'field',
  name_required: 'field',
  tag_too_long: 'field',
  too_many_ids: 'refused',
  too_many_photos: 'refused',
  type_change_not_supported: 'refused',
  unknown_feature: 'refused',
  unsupported_image: 'field',
  unsupported_locale: 'refused',
  variants_partly_saved: 'refused',
  object_not_previewable: 'refused',
  product_not_editable: 'refused',
  stock_quantity_not_editable: 'refused',
  store_from_credential: 'refused',
  store_confirmation_mismatch: 'field',
  manifest_refused: 'refused',
  stripe_method_choice: 'field',
  mollie_method_choice: 'field',
  role_limit: 'refused',
  site_verification_limit: 'refused',
  site_verification_duplicate: 'refused',
  link_expired: 'refused',
  locked: 'rate_limited',
  measured_recently: 'rate_limited',
  slow_down: 'rate_limited',
  invitation_limit: 'rate_limited',
  abuse_report_limit: 'rate_limited',
  integration_limit: 'refused',
  billing_busy: 'rate_limited',
  billing_change_unavailable: 'refused',
  inventory_locked: 'rate_limited',
  media_quota_reached: 'refused',
  font_quota: 'refused',
  account_code_invalid: 'field',
  invalid_theme_data: 'refused',
  invalid_upload: 'refused',
  notification_no_order: 'missing',
  recovery_link_unverified: 'blocked',
  domains_unconfigured: 'blocked',
  billing_unconfigured: 'blocked',
  google_invalid_input: 'refused',
  feeds_invalid_id_choice: 'field',
  feeds_unknown_destination: 'refused',
  feeds_unknown_market: 'refused',
  feeds_store_unreachable: 'failed',
  market_field_unavailable: 'refused',
  klaviyo_key_scope: 'field',
  media_probe_cleanup_failed: 'refused',
  media_probe_private_readable: 'refused',
  media_probe_public_unreadable: 'refused',
  media_probe_write_failed: 'refused',
  media_mode_unavailable: 'refused',
  invitation_unavailable: 'refused',
  pickup_unavailable: 'refused',
  markets_unavailable: 'blocked',
  functions_unavailable: 'blocked',
  pickup_points_unavailable: 'blocked',
  app_data_unavailable: 'blocked',
  authorization_unavailable: 'failed',
  application_scope: fieldOr('refused'),

  // External apps (external-apps.md §4.2, §12): the consent page words these itself (routes/external-apps/consent.ts).
  app_metadata_unreachable: 'failed',
  redirect_uri_not_registered: 'refused',
  namespace_taken: 'refused',
  app_handle_changed: 'refused',
  app_data_purging: 'refused',
  external_app_uninstalled: 'refused',
  external_app_scopes: 'refused',

  // Storefront, cart and checkout (shopper surfaces map these to their own string tables).
  busy: 'rate_limited',
  preview_budget: 'failed',
  cross_origin_request: 'permission',
  app_data_not_left: 'missing',
  app_not_available: 'missing',
  missing_field: fieldOr('refused'),
  unknown_field: fieldOr('refused'),
  unknown_line: fieldOr('refused'),
  location_inactive: fieldOr('refused'),
  not_unfulfilled: 'refused',
  already_installed: 'refused',
  app_data_left: 'refused',
  app_not_installed: 'blocked',
  app_removal_pending: 'refused',
  not_installing: 'refused',
  below_holds: 'refused',
  insufficient_stock: 'refused',
  stock_unassigned: 'refused',
  collection_full: 'refused',
  epoch_exhausted: 'refused',
  event_not_in_log: 'refused',
  feeds_storefront_protected: 'blocked',
  last_operator: 'refused',
  mollie_hold: 'refused',
  not_acceptable: 'refused',
  not_accepting: 'refused',
  unsupported_media_type: 'refused',
  pickup_central_only: 'failed',
  pickup_order_unpayable: 'refused',
  pickup_point_tax_area: 'refused',
  no_order: 'missing',
  market_shipping_unavailable: 'refused',
  out_of_stock: 'refused',
  preview_read_only: 'refused',
  rate_limited: 'rate_limited',
  payment_rate_limited: 'rate_limited',
  store_gone: 'refused',
  store_paused: 'refused',
  checkout_in_progress: 'unconfirmed',
  checkout_unconfirmed: 'unconfirmed',
  order_not_payable: 'conflict',
  total_changed: 'conflict',
  cart_changed: 'conflict',
  cart_restoring: 'conflict',
  cart_expired: 'refused',
  cart_empty: 'refused',
  checkout_unavailable: 'failed',
  challenge_required: 'refused',
  payment_challenge_required: 'refused',
  payment_admission_unavailable: 'failed',
  invalid_shipping_rate: 'field',
  no_payment: 'refused',
  order_access: 'permission',
  payment_failed: 'refused',
  payment_code_declined: 'refused',
  payment_settings_changed: 'conflict',
  acknowledgement_required: 'refused',
  pickup_point_required: 'field',
  sign_in_required: 'session',
  too_many_attempts: 'rate_limited',
  theme_schedule_time: 'field',
}

type Family = { pattern: RegExp; rule: Rule }

/** Code families by suffix (x1 §4 "Lookup order" 2). */
export const FAMILIES: Family[] = [
  { pattern: /(^|_)not_found$/, rule: 'missing' },
  { pattern: /_(changed|stale)$/, rule: 'conflict' },
  { pattern: /_conflict$/, rule: 'conflict' },
  { pattern: /_(taken|exists)$/, rule: 'field' },
  { pattern: /_in_use$/, rule: 'refused' },
  { pattern: /_(throttled|busy|quota|too_soon)$/, rule: 'rate_limited' },
  { pattern: /_in_progress$/, rule: 'rate_limited' },
  { pattern: /_limit$/, rule: (status) => (status === 429 ? 'rate_limited' : status === 402 ? 'plan' : 'refused') },
  { pattern: /(^|_)(unconfigured|not_configured)$/, rule: 'blocked' },
  { pattern: /_unavailable$/, rule: (status) => (status >= 500 ? 'failed' : status === 402 ? 'plan' : 'refused') },
  { pattern: /_(refused)$/, rule: 'refused' },
  { pattern: /_failed$/, rule: 'failed' },
  { pattern: /_(expired|closed)$/, rule: 'refused' },
  { pattern: /_too_large$/, rule: 'refused' },
  { pattern: /^invalid_|_invalid$/, rule: fieldOr('refused') },
  { pattern: /_required$/, rule: (status, n) => (status === 403 ? 'permission' : n.fields.some((f) => f.path) ? 'field' : 'refused') },
  { pattern: /^scan_origin_/, rule: 'failed' },
  { pattern: /_mismatch$/, rule: fieldOr('refused') },
  { pattern: /_(bad_cursor|bad_filter)$/, rule: 'refused' },
  { pattern: /_stale_cursor$/, rule: 'conflict' },
  { pattern: /_index_not_ready$/, rule: 'failed' },
  { pattern: /_budget_exceeded$/, rule: (status) => (status >= 500 ? 'failed' : 'refused') },
  { pattern: /_forbidden$/, rule: 'permission' },
  { pattern: /_limited$/, rule: 'rate_limited' },
  { pattern: /^merqa_custom_data_/, rule: (status, n) => (status === 409 ? 'conflict' : status === 422 ? (n.fields.some((f) => f.path) ? 'field' : 'refused') : 'failed') },
]

function byStatus(status: number, n: Normalized, write: boolean, idempotent: boolean): ErrorClass {
  if (status === 400 || status === 422) return n.fields.some((f) => f.path) ? 'field' : 'refused'
  if (status === 401) return 'session'
  if (status === 402) return 'plan'
  if (status === 403) return 'permission'
  if (status === 404) return 'missing'
  if (status === 409) return 'conflict'
  if (status === 410 || status === 413 || status === 415) return 'refused'
  if (status === 429) return 'rate_limited'
  if (status === 504 || status === 408) return write && !idempotent ? 'unconfirmed' : 'failed'
  return 'failed'
}

const apply = (rule: Rule, n: Normalized): ErrorClass => (typeof rule === 'function' ? rule(n.status, n) : rule)

/** Whether a failure is a write: the context says so, or the request method changes something. */
export function isWrite(n: Normalized, ctx: ClassifyContext = {}): boolean {
  if (ctx.write !== undefined) return ctx.write
  return n.method !== '' && n.method !== 'GET' && n.method !== 'HEAD'
}

/** The class of a normalized failure, and which lookup step found it. */
export function classify(n: Normalized, ctx: ClassifyContext = {}): Classified {
  const write = isWrite(n, ctx)
  const idempotent = ctx.idempotent === true
  if (n.aborted) return { cls: 'aborted', source: 'code' }
  // No answer: a read can be sent again; a write may or may not have happened.
  if (n.network) return { cls: write && !idempotent ? 'unconfirmed' : 'failed', source: 'status' }
  const exact = n.code ? CODE_CLASSES[n.code] : undefined
  if (exact) return { cls: unconfirmedOnlyForWrites(apply(exact, n), write, idempotent), source: 'code' }
  if (n.code) {
    const family = FAMILIES.find((f) => f.pattern.test(n.code))
    if (family) return { cls: apply(family.rule, n), source: 'family' }
  }
  if (n.status) return { cls: byStatus(n.status, n, write, idempotent), source: 'status' }
  return { cls: 'failed', source: 'default' }
}

// Woo not answering a read is a plain failure: only a write can be left unconfirmed.
function unconfirmedOnlyForWrites(cls: ErrorClass, write: boolean, idempotent: boolean): ErrorClass {
  return cls === 'unconfirmed' && (!write || idempotent) ? 'failed' : cls
}

/** Shorthand: normalize, then classify. */
export function classOf(n: Normalized, ctx?: ClassifyContext): ErrorClass {
  return classify(n, ctx).cls
}
