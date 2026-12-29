// The key and grant proofs stay out of URLs, browser history and persistent storage.
export type PurchaseFile = {
  line_title?: never; id: string; title: string; name: string; bytes: number; number: string
  revision: number; used: number; max_downloads: number; expires?: string; proof?: string
  // pending: a payment is being confirmed. unpaid, failed, cancelled and refunded: the order's own state, nothing to wait for.
  status: 'ready' | 'pending' | 'unpaid' | 'failed' | 'cancelled' | 'refunded' | 'expired' | 'exhausted' | 'unavailable' | 'revoked'
}
export const downloadWords = {
  attachments: 'Attachments', downloads: 'Downloads', ready: 'Your files are ready', get_file: 'Download',
  find_downloads: 'Find my downloads', download_failed: 'Download interrupted. Try again or request a new link.',
  downloading: 'Downloading…', download_pending: 'Waiting for payment confirmation. There’s no need to pay again.',
  download_expired: 'Access expired. Contact the store to extend it.',
  download_exhausted: 'Download limit reached. Contact the store for help.',
  download_unavailable: 'Download unavailable. Check your order or contact the store.',
  download_revoked: 'Access has been revoked. Contact the store for help.',
  remaining_downloads: '{{ remaining }} downloads left', download_expires: 'Available until {{ date }}',
}
function fileSize(bytes: number) {
  return bytes < 1048576 ? Math.ceil(bytes / 1024) + ' KB' : (bytes / 1048576).toFixed(1) + ' MB'
}
// Both grant and attachment responses carry a revision. Only grants have a delivery status.
export function isAttachment(file: PurchaseFile | OrderFile): file is OrderFile {
  return !file.status
}
export function fileDetails(f: PurchaseFile | OrderFile, t: (k: string, v?: Record<string, string | number>) => string, locale?: string) {
  const size = fileSize(f.bytes)
  if (isAttachment(f)) return [f.line_title, 'v' + f.version, size].filter(Boolean).join(' · ')
  if (f.status !== 'ready') return size
  const details = [size]
  if (f.max_downloads) details.push(t('remaining_downloads', { remaining: Math.max(0, f.max_downloads - f.used) }))
  if (f.expires) details.push(t('download_expires', { date: new Date(f.expires).toLocaleString(locale?.replace('_', '-')) }))
  return details.join(' · ')
}

export type OrderFile = {
  status?: never; id: string; revision: number; version: number; name: string; line_title: string; mime: string; bytes: number
}
type Access = { order: string } | { key: string; email: string }
type Config = { market?: string; locale_code?: string; preview?: unknown }

// Read-only receipt and file endpoints always use the same session and market.
async function receiptRequest(config: Config, path: 'account/attachments' | 'account/attachments/file' | 'downloads', body: unknown) {
  if (config.preview) throw new Error()
  const query = new URLSearchParams({ market: config.market || '', locale: config.locale_code || '' })
  return fetch('/api/storefront/v1/' + path + '?' + query, {
    method: 'POST', redirect: 'error', cache: 'no-store', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  })
}
export async function listAttachments(config: Config, access: Access): Promise<OrderFile[]> {
  const response = await receiptRequest(config, 'account/attachments', access)
  if (!response.ok) throw new Error()
  const { data } = await response.json()
  if (!Array.isArray(data)) throw new Error()
  return data
}
async function download(config: Config, path: 'downloads' | 'account/attachments/file', body: unknown, file: OrderFile | PurchaseFile) {
  const response = await receiptRequest(config, path, body)
  if (!response.ok || !response.headers.get('Content-Type')?.startsWith('application/octet-stream')) throw new Error()
  const blob = await response.blob()
  if (blob.size !== file.bytes) throw new Error()
  const link = document.createElement('a')
  link.href = URL.createObjectURL(blob)
  link.download = file.name
  link.click()
  window.setTimeout(() => URL.revokeObjectURL(link.href), 60000)
}

export function saveAttachment(config: Config, access: Access, f: OrderFile) {
  return download(config, 'account/attachments/file', { ...access, id: f.id, revision: f.revision }, f)
}

export async function saveFile(file: PurchaseFile, attempt: string, config: Config) {
  if (!file.proof) throw new Error()
  return download(config, 'downloads', { grant: file.id, proof: file.proof, attempt }, file)
}
