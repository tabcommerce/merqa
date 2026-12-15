// One shape for every surface's failure. The package imports no surface: each error class is read by the
// fields it carries (Admin ApiError, the app Problem classes, customer-account ApiError, a raw API body,
// a fetch TypeError).

/** A field problem the server named, its path as the server wrote it (`body.title`, `shipping_address.postcode`). */
export type FieldDetail = { path: string; message: string }

export type Normalized = {
  /** HTTP status; 0 when no answer came (network) or the failure happened in the browser. */
  status: number
  /** The API's error code; '' when there is none. */
  code: string
  /** The request method when known ('GET', 'PATCH'…); '' otherwise. */
  method: string
  /** No answer came: the connection dropped, the browser is offline, or a proxy cut the request. */
  network: boolean
  /** The page cancelled the request (navigation, store switch): nothing to show. */
  aborted: boolean
  fields: FieldDetail[]
  /** The server's own message: English, for logs and support only. */
  serverMessage: string
  /** WooCommerce's or the plugin's own refusal, without a leading code ("merqa_bad_request: "). */
  wooMessage?: string
  requestId?: string
  /** Seconds the server asked to wait (429 retry_after). */
  retryAfter?: number
  /** The plan a 402 names ('' when none does); undefined when the answer is not about a plan. */
  planName?: string
  /** A message the surface already wrote in the interface language for a code it knows. */
  localized?: string
  /** The server's structured details (`details[].details`), for pages that read numbers from them. */
  extra: Record<string, unknown>[]
}

// fetch rejects with a TypeError worded by the browser: "Failed to fetch" (Chromium), "Load failed"
// (WebKit), "NetworkError when attempting to fetch resource." (Firefox), "network error".
const NETWORK_TEXT = /failed to fetch|load failed|networkerror|network error|network request failed/i

/** A request that got no answer: the connection dropped or the browser is offline. */
export function isNetworkError(error: unknown): boolean {
  if (error instanceof TypeError) return NETWORK_TEXT.test(error.message)
  return isRecord(error) && error.network === true
}

/** The page cancelled the request itself. */
export function isAbort(error: unknown): boolean {
  return isRecord(error) && (error.name === 'AbortError' || error.aborted === true)
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null
}

const str = (value: unknown) => (typeof value === 'string' ? value : '')

/** Removes a leading machine code from a Woo or plugin message ("merqa_bad_request: variation_id must…"). */
export function stripCode(message: string): string {
  return message.replace(/^\s*[a-z][a-z0-9_]*:\s+/, '').trim()
}

function fieldsFrom(value: unknown): FieldDetail[] {
  if (!Array.isArray(value)) return []
  const out: FieldDetail[] = []
  for (const item of value) {
    if (!isRecord(item)) continue
    const path = str(item.field) || str(item.path) || str(item.location)
    const message = str(item.message)
    if (path || message) out.push({ path, message })
  }
  return out
}

function extraFrom(value: unknown): Record<string, unknown>[] {
  if (!Array.isArray(value)) return []
  return value.filter(isRecord).map((d) => (isRecord(d.details) ? d.details : {}))
}

function retryAfterFrom(error: Record<string, unknown>, extra: Record<string, unknown>[]): number | undefined {
  const candidates = [error.retryAfter, error.retry_after, ...extra.map((d) => d.retry_after)]
  for (const c of candidates) {
    const n = Number(c)
    if (c !== undefined && c !== null && Number.isFinite(n) && n > 0) return Math.ceil(n)
  }
  return undefined
}

/**
 * Normalizes a raw API answer: `{ error: { code, message, details|fields, request_id } }` or the error
 * object itself. Used by surfaces that read the body instead of throwing a class.
 */
export function normalizeBody(status: number, body: unknown, method = ''): Normalized {
  const err = isRecord(body) && isRecord(body.error) ? body.error : isRecord(body) ? body : {}
  return normalizeError({ status, method, ...err, details: err.details, fields: err.fields })
}

/** Any thrown value as a Normalized failure. */
export function normalizeError(error: unknown): Normalized {
  const base: Normalized = { status: 0, code: '', method: '', network: false, aborted: false, fields: [], serverMessage: '', extra: [] }
  if (error === null || error === undefined) return base
  if (isAbort(error)) return { ...base, aborted: true, code: 'aborted' }
  if (error instanceof TypeError && NETWORK_TEXT.test(error.message)) return { ...base, network: true, serverMessage: error.message }
  if (!isRecord(error)) return { ...base, serverMessage: String(error) }

  const status = typeof error.status === 'number' && Number.isFinite(error.status) ? error.status : 0
  const code = str(error.code)
  const extra = extraFrom(error.details)
  const fields = [...fieldsFrom(error.details), ...fieldsFrom(error.fields)].filter((f) => f.path || f.message)
  const serverMessage = str(error.serverMessage) || str(error.message)
  const planName = typeof error.planName === 'string' ? error.planName : typeof error.plan_name === 'string' ? error.plan_name : undefined
  const n: Normalized = {
    ...base,
    status,
    code,
    method: str(error.method).toUpperCase(),
    network: error.network === true,
    fields,
    serverMessage,
    requestId: str(error.requestId) || str(error.request_id) || undefined,
    retryAfter: retryAfterFrom(error, extra),
    planName,
    localized: str(error.localized) || undefined,
    extra,
  }
  if (code === 'woo_rejected' || /^(woocommerce|merqa|woo)_/.test(code)) {
    // The API wraps Woo's refusal (services/api/internal/http/wooerr): its own message says only that Woo refused,
    // and Woo's words travel in the first detail without a field.
    const woo = [str(error.wooMessage), fields.find((f) => !f.path && f.message)?.message ?? '', serverMessage]
      .map(stripCode).find((text) => text && !isWrapper(text))
    if (woo) n.wooMessage = woo
  } else if (str(error.wooMessage)) {
    const woo = stripCode(str(error.wooMessage))
    if (woo && !isWrapper(woo)) n.wooMessage = woo
  }
  return n
}

/** The API's own words around a Woo refusal: they say nothing Woo said, so they are never quoted as Woo's. */
const WRAPPERS = new Set(['woocommerce refused the request.', 'woocommerce could not complete the request.'])
const isWrapper = (text: string) => WRAPPERS.has(text.trim().toLowerCase())

/** Woo's own code for a refusal the API wrapped (`details[].details.woo_code`), when it is not the API's code. */
function wooCode(n: Normalized): string {
  const found = n.extra.map((d) => str(d.woo_code)).find(Boolean) ?? ''
  return found && found !== n.code ? found : ''
}

/** The support line for Admin and Ops: the server's message and the request id, never shown to shoppers. */
export function supportDetails(n: Normalized): string {
  const parts: string[] = []
  if (n.network) parts.push('network')
  else if (n.status) parts.push(String(n.status))
  const upstream = n.code === 'woo_rejected' ? wooCode(n) : ''
  if (n.code) parts.push(upstream ? `${n.code} (${upstream})` : n.code)
  const head = parts.join(' ')
  let message = n.serverMessage.trim()
  // A wrapped Woo refusal: support reads what Woo said, not that Woo refused.
  if (n.code === 'woo_rejected') {
    const detail = n.fields.find((f) => !f.path && f.message)?.message.trim() ?? ''
    if (detail && detail !== message) message = !message || isWrapper(message) ? detail : `${message} ${detail}`
  }
  const lines = [head && message ? `${head}: ${message}` : head || message]
  if (n.requestId) lines.push(`request ${n.requestId}`)
  return lines.filter(Boolean).join(' · ')
}
