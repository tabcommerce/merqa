import { Button, Card, FormLayout, Input } from '@project-w/storefront-ui'
import { useRef, useState } from 'react'

import { type PurchaseFile, fileDetails, saveFile } from '../../../downloads'
import { errorText, type Order } from '../api'
import { ChallengeSlot, CodeField } from '../code'
import { useApp } from '../context'
import { newKey } from '../format'
import { fileNote, fileState, orderFiles, stage } from '../order-state'
import { DownloadsSkeleton } from '../skeletons'
import { Alert, LoadError, useLoad, useTitle } from '../ui'

/** Purchased files, each with its download or why it has none. onStale: an attempt failed, so what is left may have changed. */
function Files({ files, order, onStale }: { files: PurchaseFile[]; order?: boolean; onStale?: () => void }) {
  const { t, config } = useApp()
  const [busy, setBusy] = useState('')
  const [failed, setFailed] = useState(false)
  // Downloads used on this page, by file and the count they were added to: the next answer carries them itself.
  const [used, setUsed] = useState<Record<string, number>>({})
  // An interrupted download goes on under its key, so it is counted once.
  const attempts = useRef(new Map<string, string>()).current
  async function start(f: PurchaseFile) {
    if (busy) return
    setBusy(f.id)
    setFailed(false)
    const attempt = attempts.get(f.id) ?? newKey()
    attempts.set(f.id, attempt)
    try {
      await saveFile(f, attempt, config)
      attempts.delete(f.id)
      setUsed((u) => ({ ...u, [f.id]: f.used + 1 }))
    } catch {
      setFailed(true)
      onStale?.()
    } finally { setBusy('') }
  }
  if (!files.length) return <p className="merqa-ac-downloads__empty">{t('downloads_empty')}</p>
  return <div className="merqa-ac-stack merqa-ac-stack--tight">
    {failed ? <Alert>{t('download_failed')}</Alert> : null}
    <ul className="merqa-ac-downloads">
      {files.map((row) => {
        const count = Math.max(row.used, used[row.id] ?? 0)
        const f: PurchaseFile = { ...row, used: count, status: row.status === 'ready' && row.max_downloads && count >= row.max_downloads ? 'exhausted' : row.status }
        return <li key={f.id} className="merqa-ac-download">
          <div>
            <strong>{f.title || f.name}</strong>
            <p className="merqa-ac-meta">{[order ? '' : '#' + f.number, f.title ? f.name : '', fileDetails(f, t, config.locale)].filter(Boolean).join(' · ')}</p>
          </div>
          {f.status === 'ready'
            ? <Button aria-label={`${t('get_file')} ${f.name} #${f.number}`} disabled={!!busy} loading={busy === f.id} onClick={() => void start(f)}>{t('get_file')}</Button>
            : <p className="merqa-ac-download__note">{t(fileNote(f.status))}</p>}
        </li>
      })}
    </ul>
  </div>
}

/** The files bought with one order, or what stands in their way. id: the order's address. */
export function OrderDownloads({ id, order }: { id: string; order: Order }) {
  const { t } = useApp()
  const state = fileState(order, stage(order))
  return <Card title={t('downloads')}>
    {state === 'ready' || state === 'disputed' ? <ReadyFiles id={id} number={order.number} /> : <p className="merqa-ac-downloads__empty">{t('files.' + state)}</p>}
  </Card>
}

function ReadyFiles({ id, number }: { id: string; number: string }) {
  const { api } = useApp()
  const load = useLoad(() => api.downloads({ order: id }), [api, id])
  if (load.data) return <Files order files={orderFiles(load.data, number)} onStale={load.reload} />
  return load.error ? <LoadError error={load.error} onRetry={load.reload} /> : <DownloadsSkeleton />
}

/** Every file the customer bought; a guest finds theirs with a code sent to the address they bought with. */
export function DownloadsPage() {
  const { t, account } = useApp()
  useTitle(t('downloads'))
  return <div className="merqa-ac-stack merqa-ac-stack--narrow">
    <h1 className="merqa-ac-title">{t('downloads')}</h1>
    <Card>{account.signed_in ? <OwnFiles /> : <FindFiles />}</Card>
  </div>
}

function OwnFiles() {
  const { api } = useApp()
  const load = useLoad(() => api.downloads({}), [api])
  if (load.data) return <Files files={load.data} onStale={load.reload} />
  return load.error ? <LoadError error={load.error} onRetry={load.reload} /> : <DownloadsSkeleton />
}

function FindFiles() {
  const { api, t } = useApp()
  const [files, setFiles] = useState<PurchaseFile[] | null>(null)
  const [email, setEmail] = useState('')
  const [code, setCode] = useState('')
  const [sent, setSent] = useState(0)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const reset = () => { setFiles(null); setSent(0); setCode(''); setError('') }
  const attempt = async <R,>(run: () => Promise<R>): Promise<R | null> => {
    setError('')
    try { return await run() } catch (e) { setError(errorText(e, t)); return null }
  }
  const send = async () => {
    const answer = await attempt(() => api.downloadCode(email.trim()))
    if (answer) setSent(answer.resend_after || 1)
    return answer?.resend_after ?? 0
  }
  const submit = async (value: string) => {
    if (busy) return
    if (!email.trim()) return setError(t('signin.email_missing'))
    if (sent && value.length !== 6) return setError(t('signin.code_missing'))
    setBusy(true)
    if (!sent) await send()
    else {
      const rows = await attempt(() => api.downloads({ email: email.trim(), code: value }))
      if (rows) setFiles(rows)
      else setCode('')
    }
    setBusy(false)
  }
  // A code opens the list once: after a failed download the way on is a new one.
  if (files) return <div className="merqa-ac-stack merqa-ac-stack--tight">
    <Files files={files} />
    <div className="merqa-ac-actions merqa-ac-actions--start"><Button variant="plain" onClick={reset}>{t('find_downloads')}</Button></div>
  </div>
  return <form noValidate onSubmit={(e) => { e.preventDefault(); void submit(code) }}>
    <FormLayout>
      {error ? <Alert>{error}</Alert> : null}
      {sent ? <>
        <p>{t('downloads_sent', { email: email.trim() })}</p>
        <CodeField value={code} onChange={setCode} onComplete={(v) => void submit(v)} disabled={busy} resendAfter={sent} onResend={send}
          extra={<Button variant="plain" onClick={reset}>{t('signin.change_email')}</Button>} />
      </> : <Input label={t('signin.email')} type="email" autoComplete="email" value={email} onChange={setEmail} required helpText={t('download_email')} />}
      <div className="merqa-ac-actions merqa-ac-actions--start">
        <Button type="submit" variant="primary" loading={busy}>{t(sent ? 'signin.continue' : 'find_downloads')}</Button>
      </div>
    </FormLayout>
    <ChallengeSlot />
  </form>
}
