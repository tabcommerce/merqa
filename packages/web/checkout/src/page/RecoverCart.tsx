import { useState } from 'preact/hooks'

import { pageApi } from '../api'
import { shownMessage } from '../model'
import { Icon } from '../ui/icons'

type RecoveryConfig = {
  recovery_id?: string
  market: string
  locale_code: string
  prefix: string
  preview?: unknown
  strings: Record<string, string>
}

export type Restored = { kind: 'restored' } | { kind: 'expired' } | { kind: 'refused'; message?: string } | { kind: 'failed'; submitted: boolean }

/**
 * Restores a recovery link's cart. The restored cart opens in the platform checkout, which draws the pickup picker, so
 * both calls go through the checkout page's API and say so (pickup-points.md "Clients"). The recipient's cart cookie is
 * set first, so a lost answer to the single-use mutation cannot strand the basket in a new, unknown session.
 */
export async function restoreCart(config: Pick<RecoveryConfig, 'market' | 'locale_code' | 'preview' | 'recovery_id'>, token: string, api = pageApi(config)): Promise<Restored> {
  const ok = (status: number) => status >= 200 && status < 300
  const cart = await api('GET', 'cart')
  if (!ok(cart.status)) return { kind: 'failed', submitted: false }
  const res = await api('POST', 'cart/recover', { id: Number(config.recovery_id), token })
  if (ok(res.status)) return { kind: 'restored' }
  if (res.status === 410) return { kind: 'expired' }
  if (res.status === 0 || res.status >= 500) return { kind: 'failed', submitted: true }
  return { kind: 'refused', message: shownMessage(res.status, res.body) }
}

export function RecoverCart({ config, token }: { config: RecoveryConfig; token: string }) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [expired, setExpired] = useState(!token)
  const [uncertain, setUncertain] = useState(false)
  const t = (key: string, fallback: string) => config.strings['recovery_' + key] || fallback
  async function recover() {
    if (!token || busy || config.preview || expired || uncertain) return
    setBusy(true)
    setError('')
    const out = await restoreCart(config, token)
    setBusy(false)
    switch (out.kind) {
      case 'restored': return location.replace(config.prefix + '/checkout')
      case 'expired': return setExpired(true)
      case 'refused': return setError(out.message || t('failed', 'Your cart could not be restored.'))
    }
    setUncertain(out.submitted)
    setError(out.submitted ? t('check_cart', 'Check your cart before trying this link again.') : t('failed', 'Your cart could not be loaded. Please try again.'))
  }
  return (
    <div class="merqa-co-grid merqa-co-grid--single merqa-receipt">
      <div class="merqa-co-main">
        <section class="merqa-co-card merqa-co-verify merqa-co-state-card">
          <span class="merqa-co-state-icon"><Icon name={expired ? 'alert' : 'bag'} /></span>
          <h1 class="merqa-co-title">
            {expired
              ? t('expired', 'This recovery link is invalid or expired')
              : t('title', 'Restore your cart')}
          </h1>
          {!expired && (
            <p class="merqa-co-state-muted">
              {t('description', 'Restore the items from your previous checkout at their current prices.')}
            </p>
          )}
          {error && (
            <div class="merqa-co-banner" role="alert">
              <Icon name="alert" class="merqa-co-banner__icon" />
              <div class="merqa-co-banner__text"><span>{error}</span></div>
            </div>
          )}
          <div class="merqa-co-state-actions">
            {!expired && !uncertain && (
              <button
                type="button"
                class="merqa-co-submit"
                disabled={busy || Boolean(config.preview)}
                aria-busy={busy ? 'true' : 'false'}
                onClick={() => void recover()}
              >
                <span>{t('action', 'Restore and continue to checkout')}</span>
              </button>
            )}
            <a class={expired || uncertain ? 'merqa-co-button-link' : 'merqa-co-ty-secondary'} href={config.prefix + '/cart'}>{t('view_cart', 'View current cart')}</a>
          </div>
        </section>
      </div>
    </div>
  )
}
