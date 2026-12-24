import { Banner, Button, Card } from '@project-w/storefront-ui'
import { useEffect, useState } from 'react'
import { fileDetails, listAttachments, saveAttachment, type OrderFile } from '../../../downloads'
import { useApp } from '../context'

export function Attachments({ order }: { order: string }) {
  const { config, t } = useApp()
  const [files, setFiles] = useState<OrderFile[]>([])
  const [busy, setBusy] = useState('')
  const [error, setError] = useState(false)
  const [revision, refresh] = useState(0)
  useEffect(() => {
    let live = true
    listAttachments(config, { order }).then(rows => { if (live) setFiles(rows) }, () => { if (live) setError(true) })
    return () => { live = false }
  }, [order, config, revision])
  async function download(f: OrderFile) {
    if (busy) return
    setBusy(f.id)
    setError(false)
    try { await saveAttachment(config, { order }, f) }
    catch { setFiles([]); setError(true) }
    finally { setBusy('') }
  }
  if (!files.length && !error) return null
  return <Card title={t('attachments')}>
    <div className="merqa-ac-stack merqa-ac-stack--tight" aria-live="polite">
      {error && <Banner tone="critical" action={{ content: t('account.retry'), onAction: () => { setError(false); refresh(v => v + 1) } }}>{t('download_failed')}</Banner>}
      {files.map(f => <div key={f.id} className="merqa-ac-download">
        <div><strong>{f.name}</strong><p>{fileDetails(f, t)}</p></div>
        <Button aria-label={t('get_file') + ' ' + f.name + ' ' + f.line_title} loading={busy === f.id} disabled={!!busy} onClick={() => void download(f)}>{t('get_file')}</Button>
      </div>)}
    </div>
  </Card>
}
