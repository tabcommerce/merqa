// The words for a failure (x1 §3 "Copy templates"): Title "<Subject> not <verbed>", body = why (if known) +
// what to do, buttons from a fixed list. Server text is never the title or body: it goes into `details`
// (Admin/Ops "Details for support"), and only a WooCommerce refusal is quoted as a second line.
import { inSentence, t } from '@project-w/i18n'

import { classify, isWrite, type ClassifyContext, type ErrorClass } from './classify'
import { mapFields, type FieldMapping } from './fields'
import { normalizeError, supportDetails, type Normalized } from './normalize'

export type Verb = 'load' | 'save' | 'create' | 'add' | 'delete' | 'remove' | 'send' | 'publish' | 'import' | 'update' | 'connect' | 'refresh'

export type DescribeContext = ClassifyContext & FieldMapping & {
  /** What failed, as a translated noun ("Product", "Shipping rates"). */
  subject?: string
  verb?: Verb
  /** The plan a 402 names when the error itself does not carry it (the Admin reads it from details). */
  planName?: string
}

export type ErrorActionKind = 'retry' | 'check' | 'getLatest' | 'connection' | 'plugin' | 'plans' | 'signIn'

/** A button the error offers; the surface wires it (Try again resends, Get latest keeps the draft…). */
export type ErrorAction = { kind: ErrorActionKind; label: string }

export type Tone = 'critical' | 'warning' | 'info'

export type Described = {
  cls: ErrorClass
  tone: Tone
  title: string
  body: string
  /** WooCommerce's own reason, shown in quotes under the body. */
  quote?: string
  actions: ErrorAction[]
  /** Form key → message, from the server's field details. */
  fieldErrors: Record<string, string>
  /** Field details that match no field on the form, already worded. */
  unmatched: string[]
  /** "Details for support": status, code, server message, request id. Admin and Ops only. */
  details: string
  /** One standalone sentence for places that show a single line (a toast, a cell, a dialog's text). */
  sentence: string
  /** The class title came from the class, not from the caller's subject and verb (unconfirmed, conflict…). */
  fixedTitle: boolean
  write: boolean
  normalized: Normalized
}

const READ_VERBS = new Set<Verb>(['load', 'refresh'])

/** "Product not saved", "Products couldn’t load"; without a subject "Not saved", "Couldn’t load". */
export function verbTitle(verb: Verb | undefined, subject?: string): string {
  const s = subject?.trim()
  if (s) {
    switch (verb) {
      case 'load': return t('{subject} couldn’t load', { subject: s })
      case 'refresh': return t('{subject} couldn’t refresh', { subject: s })
      case 'save': return t('{subject} not saved', { subject: s })
      case 'create': return t('{subject} not created', { subject: s })
      case 'add': return t('{subject} not added', { subject: s })
      case 'delete': return t('{subject} not deleted', { subject: s })
      case 'remove': return t('{subject} not removed', { subject: s })
      case 'send': return t('{subject} not sent', { subject: s })
      case 'publish': return t('{subject} not published', { subject: s })
      case 'import': return t('{subject} not imported', { subject: s })
      case 'update': return t('{subject} not updated', { subject: s })
      case 'connect': return t('{subject} not connected', { subject: s })
      default: return ''
    }
  }
  switch (verb) {
    case 'load': return t('Couldn’t load')
    case 'refresh': return t('Couldn’t refresh')
    case 'save': return t('Not saved')
    case 'create': return t('Not created')
    case 'add': return t('Not added')
    case 'delete': return t('Not deleted')
    case 'remove': return t('Not removed')
    case 'send': return t('Not sent')
    case 'publish': return t('Not published')
    case 'import': return t('Not imported')
    case 'update': return t('Not updated')
    case 'connect': return t('Not connected')
    default: return ''
  }
}


/** Bodies for refusals and setup gaps the server names exactly (in the merchant's words). */
function codeBody(code: string): string {
  switch (code) {
    case 'discount_writes_unavailable': return t('Discount editing is currently unavailable.')
    case 'last_owner': return t('A store needs at least one owner.')
    case 'theme_is_live': return t('This theme is live. Publish another theme first.')
    case 'theme_library_full': return t('Your theme library is full. Delete a theme first.')
    case 'theme_catalog_changed': return t('The official themes changed. Check the list, then try again.')
    case 'theme_catalog_unavailable': return t('The official themes can’t be reached right now. Try again in a few minutes.')
    case 'theme_download_failed': return t('The theme couldn’t be downloaded. Try again.')
    case 'theme_engine_upgrade_required': return t('This theme needs a newer version of Merqa. Update Merqa first.')
    case 'primary_domain': return t('This is your primary domain. Choose another primary domain first.')
    case 'domain_serves_market': return t('A market is served on this domain. Remove it from the market in Markets first.')
    case 'apps_installed': return t('Uninstall the apps in this store first.')
    case 'store_exit_blocked': return t('Something in this store still needs your attention before it can close.')
    case 'store_exited': return t('This store has been closed.')
    case 'media_probe_cleanup_failed': return t('The key needs permission to delete objects.')
    case 'media_probe_private_readable': return t('Allow public reads only for the store’s media files, not the whole bucket.')
    case 'media_probe_public_unreadable': return t('Check that the public URL serves the bucket’s root to anyone.')
    case 'media_probe_write_failed': return t('Check the endpoint, region, bucket and addressing, and that the key may write and delete.')
    case 'media_quota_reached': return t('Your media storage is full. Delete files you no longer use.')
    case 'font_quota': return t('You’ve reached the number of fonts you can upload.')
    case 'upload_too_large': return t('This file is too large.')
    case 'export_too_large': return t('This export is too large. Narrow the selection.')
    case 'refund_invalid': return t('Check the refund amount and the items.')
    case 'link_expired': return t('This link has expired. Start again.')
    case 'customer_unsubscribed': return t('This customer unsubscribed from emails.')
    case 'test_gateway_on': return t('Turn off test mode first.')
    case 'product_not_editable': return t('This product type can’t be edited here.')
    case 'stock_quantity_not_editable': return t('Turn on stock tracking for this product first.')
    case 'too_many_photos': return t('Remove some photos first.')
    case 'variants_partly_saved': return t('Some variants were saved and some were not. Get the latest version and check them.')
    case 'billing_not_connected': return t('Set up billing first.')
    case 'email_provider_required':
    case 'provider_required': return t('Connect an email provider first.')
    case 'site_verification_missing': return t('Verify your site first.')
    case 'registration_closed': return t('New sign-ups are closed right now.')
    case 'signup_proof_required': return t('This page is out of date. Reload it, then sign up again.')
    case 'signup_proof_invalid': return t('The security check didn’t go through. Try again.')
    case 'signup_proof_unavailable': return t('Security checks are unavailable right now. Try again in a few minutes.')
    case 'signup_proof_offline': return t('Couldn’t reach Merqa. Check your internet connection, then try again.')
    case 'signup_proof_incomplete': return t('The security check couldn’t finish in this browser. Reload the page, then try again.')
    case 'inventory_locked': return t('Stock is being changed by another action. Try again in a moment.')
    case 'role_limit': return t('You’ve reached the number of roles you can add.')
    case 'team_self': return t('You can’t change your own access.')
    case 'not_published': return t('Publish it first.')
    case 'automatic_code_assigned': return t('This code belongs to an automatic discount.')
    case 'invalid_site_url': return t('Check the site address. It starts with https://.')
    case 'invalid_domain': return t('Check the domain name.')
    case 'carrier_unavailable':
    case 'invalid_provider_response': return t('The shipping provider didn’t answer. Try again in a moment.')
    case 'credential_rejected': return t('The shipping provider no longer accepts the saved key. Connect it again in Settings › Shipping and delivery.')
    case 'shipment_rejected': return t('The shipping provider didn’t accept this shipment. Check the addresses and the parcel.')
    case 'customs_rejected': return t('The shipping provider didn’t accept the customs details. Check the items’ origin and customs codes.')
    case 'no_rates': return t('No rates for this parcel. Check its size and weight.')
    case 'rate_expired':
    case 'rate_mismatch':
    case 'label_conflict': return t('The rates changed. Get rates again, then choose one.')
    case 'label_unavailable': return t('This label is no longer available.')
    case 'provider_without_points': return t('Choose a provider that delivers to pickup points.')
    default: return ''
  }
}

/** A field message for "already used" refusals, in place of the server's or Woo's English. */
function takenMessage(code: string): string {
  switch (code) {
    case 'sku_taken': return t('This SKU is already used by another product.')
    case 'handle_taken':
    case 'slug_taken': return t('This handle is already used.')
    case 'email_taken': return t('This email address is already used.')
    case 'name_taken':
    case 'role_name_taken': return t('This name is already used.')
    case 'code_taken':
    case 'discount_exists': return t('This code is already used.')
    default: return /_(taken|exists)$/.test(code) ? t('This is already used.') : ''
  }
}

function inUseBody(code: string): string {
  return /_in_use$/.test(code) ? t('It’s in use, so it can’t be changed or deleted.') : ''
}

function rateBody(n: Normalized): string {
  const wait = n.retryAfter
  if (!wait) return t('Wait a minute, then try again.')
  if (wait <= 90) return t.plural('Wait {count} second, then try again.', 'Wait {count} seconds, then try again.', wait)
  return t.plural('Wait {count} minute, then try again.', 'Wait {count} minutes, then try again.', Math.ceil(wait / 60))
}

function currentQuantity(n: Normalized): number | undefined {
  for (const d of n.extra) {
    const q = Number(d.current_quantity)
    if (d.current_quantity !== undefined && d.current_quantity !== null && Number.isFinite(q)) return q
  }
  return undefined
}

const toneOf = (cls: ErrorClass): Tone =>
  cls === 'plan' ? 'info' : cls === 'unconfirmed' || cls === 'conflict' || cls === 'blocked' || cls === 'rate_limited' ? 'warning' : 'critical'

/** Classifies a failure and words it for the Admin, Ops, the theme editor and the platform apps. */
export function describeError(error: unknown, ctx: DescribeContext = {}): Described {
  const n = normalizeError(error)
  const writeCtx: ClassifyContext = { ...ctx, write: ctx.write ?? (ctx.verb ? !READ_VERBS.has(ctx.verb) : undefined) }
  const write = isWrite(n, writeCtx)
  const { cls } = classify(n, writeCtx)
  const { fieldErrors, unmatched } = cls === 'field' || n.fields.length ? mapFields(n.fields, ctx) : { fieldErrors: {}, unmatched: [] }
  const taken = takenMessage(n.code)
  if (taken) for (const key of Object.keys(fieldErrors)) fieldErrors[key] = taken
  const subject = ctx.subject?.trim() || ''
  const titled = verbTitle(ctx.verb, subject)
  const details = supportDetails(n)
  const planName = ctx.planName ?? n.planName
  const out: Described = {
    cls, tone: toneOf(cls), title: titled, body: '', actions: [], fieldErrors, unmatched, details, sentence: '', fixedTitle: false, write, normalized: n,
  }
  const fixed = (title: string) => { out.title = title; out.fixedTitle = true }
  const local = n.localized

  switch (cls) {
    case 'aborted':
      out.title = ''
      out.body = local ?? ''
      out.sentence = out.body
      return out
    case 'field': {
      if (!out.title) out.title = t('Check the highlighted fields')
      out.body = unmatched.length ? unmatched.join(' ') : local ?? (taken && !Object.keys(fieldErrors).length ? taken : titled ? t('Check the highlighted fields.') : t('Fix the highlighted fields, then try again.'))
      out.sentence = unmatched.length ? unmatched.join(' ') : local ?? (taken || t('Check the highlighted fields.'))
      if (n.wooMessage && !Object.keys(fieldErrors).length && !unmatched.length) out.quote = n.wooMessage
      break
    }
    case 'refused': {
      const known = local ?? (codeBody(n.code) || inUseBody(n.code))
      if (!out.title) out.title = t('This can’t be done')
      if (known) out.body = known
      else if (n.wooMessage) out.body = t('Merqa refused the change.')
      else out.body = write ? t('This change was refused, so nothing was changed.') : t('This isn’t available.')
      if (n.wooMessage) out.quote = n.wooMessage
      out.sentence = out.body
      break
    }
    case 'permission':
      if (!out.title) out.title = t('You don’t have access')
      out.body = local ?? (write ? t('You don’t have permission to do this. Ask the store owner for access.') : t('Ask the store owner for access.'))
      out.sentence = local ?? (write ? t('You don’t have permission to do this. Ask the store owner for access.') : t('You don’t have access. Ask the store owner for access.'))
      break
    case 'failed': {
      const woo = n.code === 'woo_unreachable' || n.code === 'bridge_unreachable' || n.code === 'feeds_store_unreachable' || n.code === 'store_unreachable'
      const known = local ?? (codeBody(n.code) || undefined)
      if (!out.title) out.title = n.network ? t('No connection') : woo ? t('Merqa didn’t answer') : t('Merqa had a problem')
      if (n.network) out.body = write ? t('Check your internet connection. Your changes are still here.') : t('Check your internet connection.')
      else if (known) out.body = known
      else if (woo) out.body = write ? t('Merqa didn’t answer. Your changes are still here.') : t('Merqa didn’t answer. Try again in a moment.')
      else out.body = write ? t('Merqa had a problem. Your changes are still here.') : t('Merqa had a problem. Try again in a moment.')
      if (!titled && !n.network && !woo && !known) out.body = write ? t('Your changes are still here. Try again in a moment.') : t('Try again in a moment.')
      out.sentence = n.network ? t('Couldn’t reach Merqa. Check your internet connection.') : known ?? (woo ? t('Merqa didn’t answer. Try again in a moment.') : t('Merqa had a problem. Try again in a moment.'))
      out.actions = [{ kind: 'retry', label: t('Try again') }]
      break
    }
    case 'rate_limited':
      if (!out.title) out.title = t('Too many requests')
      out.body = local ?? (codeBody(n.code) || rateBody(n))
      out.sentence = out.body
      out.actions = [{ kind: 'retry', label: t('Try again') }]
      break
    case 'unconfirmed':
      fixed(t('Not confirmed'))
      out.body = n.network
        ? t('The connection dropped, so this may or may not have saved.')
        : n.code === 'in_progress' || n.code === 'connect_in_progress' || n.code === 'authorization_pending'
          ? t('This change is still being saved. Check again in a moment.')
          : t('Merqa didn’t answer, so this may or may not have saved.')
      out.sentence = out.body
      out.actions = [{ kind: 'check', label: t('Check now') }]
      break
    case 'conflict':
      fixed(t('Changed elsewhere'))
      out.body = local ?? (n.code === 'inventory_changed'
        ? currentQuantity(n) !== undefined
          ? t('The stock changed to {count} after you opened it. Get the latest numbers, then try again.', { count: currentQuantity(n)! })
          : t('The stock changed after you opened it. Get the latest numbers, then try again.')
        // A refused delete kept the record: there are no changes to save again.
        : ctx.verb === 'delete'
          ? subject
            ? t('Someone saved this {subject} after you opened it, so it was not deleted. Check the latest version, then delete it again.', { subject: inSentence(subject) })
            : t('This was changed after you opened it, so it was not deleted. Check the latest version, then delete it again.')
        : subject
          ? t('Someone saved this {subject} after you opened it. Get the latest version, then save your changes again.', { subject: inSentence(subject) })
          : t('This was changed after you opened it. Get the latest version, then save your changes again.'))
      out.sentence = out.body
      out.actions = [{ kind: 'getLatest', label: t('Get latest') }]
      break
    case 'blocked':
      if (!out.title) out.title = t('Setup needed')
      out.body = local ?? (codeBody(n.code) || t('Finish setting this up first.'))
      if (n.code === 'billing_not_connected') out.actions = [{ kind: 'plans', label: t('View plans') }]
      out.sentence = out.body
      break
    case 'plan':
      fixed(planName ? t('Upgrade to {plan}', { plan: planName }) : t('Not included in your plan'))
      out.body = n.code === 'limit_reached' ? t('You’ve reached your plan’s limit.')
        : n.code === 'seat_limit' ? t('Your plan has no more staff seats.')
          : n.code === 'domain_limit' ? t('Your plan has no more custom domains.')
            : n.code === 'store_limit' || n.code === 'store_quota' ? t('You’ve reached the number of stores your plan allows.')
              : n.code === 'subscription_required' ? t('Choose a plan to use this.')
                : planName ? t('This is part of the {plan} plan.', { plan: planName }) : t('Your plan doesn’t include this.')
      out.sentence = planName ? t('Available on the {plan} plan', { plan: planName }) : t('Not included in your plan')
      out.actions = [{ kind: 'plans', label: t('View plans') }]
      break
    case 'missing':
      if (!out.title || write) out.title = subject ? t('This {subject} doesn’t exist', { subject: inSentence(subject) }) : t('Not found')
      out.body = local ?? t('It may have been deleted.')
      out.sentence = local ?? t('This no longer exists. It may have been deleted.')
      break
    case 'session':
      fixed(t('You’re signed out'))
      out.body = local ?? t('Sign in again to continue.')
      out.sentence = out.body
      out.actions = [{ kind: 'signIn', label: t('Sign in') }]
      break
  }
  return out
}

/** One line for a place that shows a single string (a toast, a dialog's text, a table cell). */
export function errorText(error: unknown, ctx: DescribeContext = {}): string {
  return describeError(error, ctx).sentence
}
