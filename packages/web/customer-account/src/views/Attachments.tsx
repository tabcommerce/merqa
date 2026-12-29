import { Button, Card } from '@project-w/storefront-ui'
import { useState } from 'react'

import { fileDetails, saveAttachment, type OrderFile } from '../../../downloads'
import { useApp } from '../context'
import { Alert, LoadError, useLoad } from '../ui'

/** The files the store shares on an order; nothing at all without one. order: its address. */
export function Attachments({ order }: { order: string }) {
  const { api, config, t } = useApp()
  const load = useLoad(() => api.attachments(order), [api, order])
  const [busy, setBusy] = useState('')
  const [failed, setFailed] = useState(false)
  async function save(f: OrderFile) {
    if (busy) return
    setBusy(f.id)
    setFailed(false)
    try { await saveAttachment(config, { order }, f) }
    catch { setFailed(true) }
    finally { setBusy('') }
  }
  if (!load.error && !load.data?.length) return null
  return <Card title={t('attachments')}>
    <div className="merqa-ac-stack merqa-ac-stack--tight">
      {load.error ? <LoadError error={load.error} onRetry={load.reload} /> : null}
      {/* The list stays: its button is the way to try again. */}
      {failed ? <Alert>{t('download_failed')}</Alert> : null}
      {load.data?.length ? <ul className="merqa-ac-downloads">
        {load.data.map((f) => <li key={f.id} className="merqa-ac-download">
          <div><strong>{f.name}</strong><p className="merqa-ac-meta">{fileDetails(f, t)}</p></div>
          <Button aria-label={[t('get_file'), f.name, f.line_title].filter(Boolean).join(' ')} loading={busy === f.id} disabled={!!busy} onClick={() => void save(f)}>{t('get_file')}</Button>
        </li>)}
      </ul> : null}
    </div>
  </Card>
}
