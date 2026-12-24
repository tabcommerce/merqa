import { AuthPage, Banner, Button, FormLayout, Input } from '@project-w/storefront-ui'
import { ChevronLeft } from 'lucide-react'
import { useEffect, useState } from 'react'

import { ApiError, errorText } from '../api'
import { ChallengeSlot, CodeField } from '../code'
import { useApp } from '../context'
import { href, parse, safeReturn } from '../routes'
import { useTitle } from '../ui'

/**
 * AuthView is signing in with a code (customer-account-pages.md "Sign-in
 * codes"): an email, then the 6-digit code sent to it. A first sign-in creates
 * the account, so there is no separate registration and no password.
 */
// createsAccounts: a first sign-in with a new address creates the account; otherwise only existing accounts get a code.
export function AuthView({ notice, createsAccounts = false }: { notice?: string; createsAccounts?: boolean }) {
  const { config, t, api, account, setAccount, navigate, location } = useApp()
  const [email, setEmail] = useState('')
  const [sentTo, setSentTo] = useState<string | null>(null)
  const [resendAfter, setResendAfter] = useState(0)
  const [code, setCode] = useState('')
  const [error, setError] = useState<{ text: string; field?: 'email' | 'code' } | null>(null)
  const [busy, setBusy] = useState(false)
  const query = new URLSearchParams(location.search)
  useTitle(sentTo ? t('signin.code_title') : t('signin.title'))
  // Signing in is a page of its own, as on Shopify: the store's logo on the card, no header above it.
  useEffect(() => {
    document.body.classList.add('merqa-ac-body--auth')
    return () => document.body.classList.remove('merqa-ac-body--auth')
  }, [])

  // After signing in: back to where the shopper was sent from (?return_to=), else the page they asked for.
  const arrive = () => {
    const target = safeReturn(query.get('return_to'))
    if (target && parse(new URL(target, window.location.origin).pathname, '', config.prefix).name === 'unknown') {
      window.location.assign(target)
      return
    }
    if (target) navigate(target, { replace: true })
    else if (query.size && parse(location.pathname, location.search, config.prefix).name !== 'subscriptions') navigate(location.pathname, { replace: true })
  }

  const send = async () => {
    const to = email.trim()
    if (!to) {
      setError({ text: t('signin.email_missing'), field: 'email' })
      return
    }
    setBusy(true)
    setError(null)
    try {
      const sent = await api.sendCode(to)
      setSentTo(to)
      setResendAfter(sent.resend_after)
      setCode('')
    } catch (err) {
      setError({ text: errorText(err, t), field: err instanceof ApiError && err.code === 'invalid_email' ? 'email' : undefined })
    } finally {
      setBusy(false)
    }
  }
  const verify = async (value: string) => {
    if (!sentTo || busy) return
    if (value.length !== 6) {
      setError({ text: t('signin.code_missing'), field: 'code' })
      return
    }
    setBusy(true)
    setError(null)
    try {
      const next = await api.signIn(sentTo, value)
      arrive()
      setAccount(next)
    } catch (err) {
      setCode('')
      setError({ text: errorText(err, t), field: err instanceof ApiError && err.code === 'invalid_code' ? 'code' : undefined })
      setBusy(false)
    }
  }
  const resend = async () => {
    setError(null)
    try {
      return (await api.sendCode(sentTo!)).resend_after
    } catch (err) {
      setError({ text: errorText(err, t) })
      return 0
    }
  }
  const changeEmail = () => {
    setSentTo(null)
    setCode('')
    setError(null)
  }

  const logo = config.logo
    ? <a href={config.home_url} className="merqa-ac-auth__logo"><img src={config.logo.src} width={config.logo.width} alt={config.shop_name} /></a>
    : <a href={config.home_url} className="merqa-ac-auth__shop">{config.shop_name}</a>

  return (
    <AuthPage
      className="merqa-ac-auth"
      logo={logo}
      title={sentTo ? t('signin.code_title') : t('signin.title')}
      description={sentTo ? <SentTo email={sentTo} /> : t('signin.text')}
      primaryAction={sentTo
        ? { content: t('signin.submit'), onAction: () => void verify(code), loading: busy }
        : { content: t('signin.continue'), onAction: () => void send(), loading: busy }}
      footer={
        <div className="merqa-ac-auth__footer">
          {!sentTo && createsAccounts && config.registration_notice_html ? (
            <p className="merqa-ac-auth__hint" dangerouslySetInnerHTML={{ __html: config.registration_notice_html }} />
          ) : null}
          {!sentTo && account.has_downloads && <p><a href={href({ name: 'downloads' }, config.prefix)}>{t('find_downloads')}</a></p>}
          <p className="merqa-ac-auth__back">
            <a href={config.home_url}><ChevronLeft size={14} aria-hidden="true" /><span>{t('signin.back_to_store')}</span></a>
          </p>
        </div>
      }
    >
      <form onSubmit={(e) => { e.preventDefault(); void (sentTo ? verify(code) : send()) }}>
        <FormLayout>
          {notice && !error ? <Banner tone="warning">{notice}</Banner> : null}
          {error && !error.field ? <Banner tone="critical">{error.text}</Banner> : null}
          {sentTo ? (
            <CodeField value={code} onChange={(v) => { setCode(v); if (error?.field === 'code') setError(null) }} onComplete={(v) => void verify(v)}
              error={error?.field === 'code' ? error.text : undefined} disabled={busy} resendAfter={resendAfter} onResend={resend}
              extra={<Button variant="plain" onClick={changeEmail}>{t('signin.change_email')}</Button>} />
          ) : (
            // What to enter is said under the field it is about, before the button, not after it.
            <Input label={t('signin.email')} placeholder={t('signin.email_placeholder')} type="email" autoComplete="email" required autoFocus value={email}
              helpText={t(createsAccounts ? 'signin.auto_hint' : 'signin.existing_hint')}
              onChange={(v) => { setEmail(v); if (error?.field === 'email') setError(null) }} error={error?.field === 'email' ? error.text : undefined} />
          )}
        </FormLayout>
        <ChallengeSlot />
      </form>
    </AuthPage>
  )
}

/** The "sent to" line with the address kept whole and set apart. */
export function SentTo({ email }: { email: string }) {
  const { t } = useApp()
  const [before, after = ''] = t('signin.code_text', { email: '\u0000' }).split('\u0000')
  return <>{before}<span className="merqa-ac-auth__email">{email}</span>{after}</>
}
