import { useEffect, useRef } from 'preact/hooks'
import { useSignal } from '@preact/signals'
import { type PurchaseFile, fileDetails, isAttachment, saveFile, type OrderFile, saveAttachment } from '../../../downloads'
import type { Store } from './store'

type Row = PurchaseFile | OrderFile
/** A payment is being confirmed: the page asks again. An order still to be paid, or closed, changes only by the shopper or the store. */
export const confirming = (rows: Row[]) => rows.some(f => f.status === 'pending')
// The order's own state is said in the words of the status box; the file's in its own.
const NOTES: Record<string, string> = { unpaid: 'pending_title', failed: 'failed_title', cancelled: 'cancelled_title', refunded: 'refunded_title' }
/** The words for a file that cannot be downloaded; a status this page does not know yet reads as unavailable. */
export const downloadNote = (status: string) =>
  NOTES[status] || 'download_' + (['pending', 'expired', 'exhausted', 'revoked'].includes(status) ? status : 'unavailable')

export function Downloads({ store, attachments = false }: { store: Store; attachments?: boolean }) {
  const { config, t } = store
  const items = useSignal<Row[]>([])
  const error = useSignal(false)
  const active = useSignal('')
  const attempts = useRef<Record<string, string>>({}).current
  useEffect(() => {
    let live = true
    let timer = 0
    let polls = 0
    async function check() {
      const rows = await store.files(attachments)
      if (!live) return
      if (!rows || (!attachments && !rows.length)) { error.value = true; return }
      error.value = false
      items.value = rows
      if (confirming(rows)) {
        if (polls++ < 12) timer = window.setTimeout(check, 2500)
      } else if (polls) store.retry()
    }
    void check()
    return () => { live = false; clearTimeout(timer) }
  }, [store, store.order.value, attachments])

  async function start(file: Row) {
    active.value = file.id
    error.value = false
    try {
      if (isAttachment(file)) return await saveAttachment(config, store.access(), file)
      const attempt = attempts[file.id] ??= crypto.randomUUID()
      await saveFile(file, attempt, config)
      delete attempts[file.id]
      store.retry()
    } catch { if (attachments) items.value = []; error.value = true }
    finally { active.value = '' }
  }
  if (attachments && !items.value.length && !error.value) return null
  return <section class="merqa-co-ty-box" aria-live="polite">
    <div class="merqa-co-ty-box__part">
      <h2 class="merqa-co-ty-box__title">{t(attachments ? 'attachments' : 'downloads')}</h2>
      {items.value.map(f => <div class="merqa-co-file" key={f.id}>
        <div>
          <strong>{f.name}</strong>
          <small>{fileDetails(f, t, config.locale)}</small>
        </div>
        {isAttachment(f) || f.status === 'ready'
          ? <button type="button" aria-label={t('get_file') + ' ' + f.name + ' ' + (f.line_title || '')} disabled={!!active.value} onClick={() => void start(f)}>
              {active.value === f.id ? t('downloading') : t('get_file')}
            </button> : <p>{t(downloadNote(f.status))}</p>}
      </div>)}
      {error.value && <p role="alert">{t('download_failed')}</p>}
      {(error.value || confirming(items.value)) && <button type="button" class="merqa-co-link-button" onClick={store.retry}>{t('retry')}</button>}
      {!attachments && <p><a href={store.prefix + '/account/orders?view=downloads'}>{t('find_downloads')}</a></p>}
    </div>
  </section>
}
