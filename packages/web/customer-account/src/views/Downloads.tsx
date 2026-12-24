import { Banner, Button, Card, FormLayout, Input } from '@project-w/storefront-ui'
import { useEffect, useRef, useState } from 'react'
import { type PurchaseFile, fileDetails, saveFile } from '../../../downloads'
import { useApp } from '../context'
import { CodeField, ChallengeSlot } from '../code'
import { errorText } from '../api'
import { useTitle } from '../ui'

export function DownloadsView({ order }: { order?: string }) {
  const { api, t, config, account } = useApp()
  const [files, setFiles] = useState<PurchaseFile[] | null>(null)
  const [email, setEmail] = useState('')
  const [code, setCode] = useState('')
  const [sent, setSent] = useState(0)
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  const retries = useRef(new Map<string, string>())
  useEffect(() => {
    if (!account.signed_in) return
    let current = true
    api.downloads({}).then(rows => { if (current) setFiles(rows) }, e => { if (current) setError(errorText(e, t)) })
    return () => { current = false }
  }, [account, api, t])
  async function submit(value?: string) {
    if (busy) return 0
    setBusy('verify')
    setError('')
    try {
      if (value) setFiles(await api.downloads({ email, code: value }))
      else {
        const { resend_after } = await api.downloadCode(email)
        setSent(resend_after)
        return resend_after
      }
    } catch (e) { setError(errorText(e, t)) }
    finally { setBusy('') }
    return 0
  }
  async function start(file: PurchaseFile) {
    if (busy) return
    setBusy(file.id)
    setError('')
    const attempt = retries.current.get(file.id) ?? crypto.randomUUID()
    retries.current.set(file.id, attempt)
    try {
      await saveFile(file, attempt, config)
      retries.current.delete(file.id)
      setFiles(rows => rows?.map(f => f.id !== file.id ? f : { ...f, used: f.used + 1,
        status: f.max_downloads && f.used + 1 >= f.max_downloads ? 'exhausted' : f.status }) ?? null)
    } catch {
      setError(t('download_failed'))
      if (account.signed_in) setFiles(await api.downloads({}).catch(() => files))
    } finally { setBusy('') }
  }
  const rows = files?.filter(f => !order || f.number === order)
  return <Card title={t('downloads')}>
    <div className="merqa-ac-stack merqa-ac-stack--tight" aria-live="polite">
      {error && <Banner tone="critical">{error}</Banner>}
      {!account.signed_in && !files && <form onSubmit={e => { e.preventDefault(); void submit(sent ? code : undefined) }}>
        <FormLayout>
          {sent ? <>
            <p>{t('downloads_sent', { email })}</p>
            <CodeField value={code} onChange={setCode} onComplete={v => void submit(v)} disabled={!!busy} resendAfter={sent} onResend={() => submit()}
              extra={<Button variant="plain" onClick={() => { setSent(0); setCode(''); setError('') }}>{t('signin.change_email')}</Button>} />
          </> : <Input label={t('signin.email')} type="email" autoComplete="email" value={email} onChange={setEmail} required helpText={t('download_email')} />}
          <div className="merqa-ac-actions merqa-ac-actions--start">
            <Button type="submit" variant="primary" loading={!!busy}>{t(sent ? 'signin.continue' : 'find_downloads')}</Button>
          </div>
        </FormLayout>
        <ChallengeSlot />
      </form>}
      {account.signed_in && !files && !error && t('downloads_loading')}
      {rows?.length === 0 && t('downloads_empty')}
      {rows?.map(f => <div key={f.id} className="merqa-ac-download">
        <div><strong>{f.title}</strong> · #{f.number}<p>{f.name}</p><small>{fileDetails(f, t, config.locale)}</small></div>
        {f.status === 'ready' ? <Button aria-label={t('get_file') + ' ' + f.name + ' #' + f.number} disabled={!!busy} loading={busy === f.id} onClick={() => void start(f)}>{t('get_file')}</Button> : <p>{t('download_' + f.status)}</p>}
      </div>)}
      {error && !account.signed_in && files && <div className="merqa-ac-actions merqa-ac-actions--start"><Button onClick={() => { setFiles(null); setSent(0); setCode(''); setError('') }}>{t('find_downloads')}</Button></div>}
    </div>
  </Card>
}
export function DownloadsPage() {
  const { t } = useApp()
  useTitle(t('downloads'))
  return <div className="merqa-ac-stack"><DownloadsView /></div>
}
