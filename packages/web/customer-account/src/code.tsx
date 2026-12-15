import { Button, OtpInput } from '@project-w/storefront-ui'
import { useEffect, useState } from 'react'
import type * as React from 'react'

import { useApp } from './context'

/** useCountdown counts down whole seconds from `from` (restarted by `restart`). */
export function useCountdown(from: number): [number, (seconds: number) => void] {
  const [left, setLeft] = useState(from)
  useEffect(() => {
    if (left <= 0) return
    const timer = window.setTimeout(() => setLeft((n) => n - 1), 1000)
    return () => window.clearTimeout(timer)
  }, [left])
  return [left, setLeft]
}

/**
 * CodeField is the 6-digit code an email brought, entered in the kit's OtpInput
 * (it submits by itself once complete), with "Send a new code" after the
 * wait the store asked for.
 */
export function CodeField({ value, onChange, onComplete, error, disabled, resendAfter, onResend, extra }: {
  value: string
  onChange: (code: string) => void
  onComplete: (code: string) => void
  error?: string
  disabled?: boolean
  resendAfter: number
  onResend: () => Promise<number>
  /** A link after "Send a new code" (sign-in: use a different email). */
  extra?: React.ReactNode
}) {
  const { t } = useApp()
  const [left, restart] = useCountdown(resendAfter)
  const [sending, setSending] = useState(false)
  const resend = async () => {
    setSending(true)
    try {
      restart(await onResend())
    } finally {
      setSending(false)
    }
  }
  return (
    <div className="merqa-ac-code">
      <OtpInput label={t('signin.code')} autoFocus value={value} onChange={onChange} onComplete={onComplete}
        error={error} disabled={disabled} name="one-time-code" />
      <div className="merqa-ac-code__links">
        {left > 0 ? (
          <span className="merqa-ac-meta" aria-live="polite">{t('signin.resend_in', { seconds: left })}</span>
        ) : (
          <Button variant="plain" onClick={() => void resend()} loading={sending}>{t('signin.resend')}</Button>
        )}
        {extra}
      </div>
    </div>
  )
}

/**
 * ChallengeSlot is where the edge's security check (Turnstile) appears when it
 * needs the shopper, inside the form that asked for it rather than atop the page.
 * The edge script fills it; React only provides the empty element.
 */
export function ChallengeSlot() {
  return <div className="merqa-ac-challenge" data-merqa-challenge="" />
}
