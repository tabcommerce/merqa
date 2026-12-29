import { Banner, Button, Card, FormLayout, Input, Modal, SearchSelect, useToast } from '@project-w/storefront-ui'
import { useEffect, useMemo, useRef, useState, type Dispatch, type SetStateAction } from 'react'

import { addressLines, changeCountry, isEmpty, sameAddress, statesFor, toPayload } from '../address'
import { type Address, type Addresses, type Country, ApiError, type FormErrors, errorText, formErrors } from '../api'
import { fieldValue } from '../format'
import { ChallengeSlot, CodeField } from '../code'
import { SentTo } from './Auth'
import { useApp } from '../context'
import { href } from '../routes'
import { AddressesSkeleton } from '../skeletons'
import { LoadError, useLoad, useTitle } from '../ui'
import { Companies } from './Companies'

type Kind = 'billing' | 'shipping'
type Dialog = 'name' | 'email' | Kind | null

/**
 * Profile: the customer's name, email (confirmed with a code sent to the new
 * address) and Woo's two addresses, each changed in a dialog; then the
 * fields the store shows the customer. /account/addresses/<type> opens that address's dialog.
 */
export function ProfileView({ editing }: { editing: Kind | null }) {
  const { config, t, api, account, navigate } = useApp()
  const addresses = useLoad(() => api.addresses(), [])
  const fields = useLoad(() => api.fields(), [])
  const [data, setData] = useState<Addresses | null>(null)
  const [dialog, setDialog] = useState<Dialog>(editing)
  const toast = useToast()
  useTitle(t('account.profile_nav'))
  useEffect(() => setDialog(editing), [editing])
  const close = () => {
    setDialog(null)
    if (editing) navigate(href({ name: 'addresses', editing: null }, config.prefix), { replace: true })
  }
  const done = (message: string) => {
    close()
    toast.show({ content: message })
  }
  const c = account.customer!
  const current = data ?? addresses.data
  const name = [c.first_name, c.last_name].filter(Boolean).join(' ')
  const edit = (label: string, target: Dialog) => (
    <Button variant="plain" onClick={() => setDialog(target)} aria-label={label}>{t('addresses.edit')}</Button>
  )
  return (
    <div className="merqa-ac-stack merqa-ac-stack--narrow">
      <h1 className="merqa-ac-title">{t('account.profile_nav')}</h1>
      <Card>
        <div className="merqa-ac-rows">
          <div className="merqa-ac-row">
            <div className="merqa-ac-row__body">
              <span className="merqa-ac-row__label">{t('profile.name')}</span>
              <span className="merqa-ac-row__value">{name || c.display_name || <span className="merqa-ac-meta">{t('profile.no_name')}</span>}</span>
            </div>
            {edit(t('profile.edit_name'), 'name')}
          </div>
          <div className="merqa-ac-row">
            <div className="merqa-ac-row__body">
              <span className="merqa-ac-row__label">{t('profile.email')}</span>
              <span className="merqa-ac-row__value">{c.email}</span>
            </div>
            {edit(t('profile.email_change'), 'email')}
          </div>
        </div>
      </Card>
      <Card title={t('addresses.title')}>
        {addresses.loading && !current ? (
          <AddressesSkeleton />
        ) : addresses.error || !current ? (
          <LoadError error={addresses.error} onRetry={addresses.reload} />
        ) : (
          <div className="merqa-ac-rows">
            {(['shipping', 'billing'] as const).map((kind) => (
              <div key={kind} className="merqa-ac-row">
                <div className="merqa-ac-row__body">
                  <span className="merqa-ac-row__label">{kind === 'billing' ? t('addresses.billing') : t('addresses.shipping')}</span>
                  {isEmpty(current[kind]) ? (
                    <span className="merqa-ac-meta">{t('addresses.empty')}</span>
                  ) : kind === 'billing' && sameAddress(current.billing, current.shipping) ? (
                    <span className="merqa-ac-row__value">{t('addresses.same_as_shipping')}</span>
                  ) : (
                    <address className="merqa-ac-address merqa-ac-row__value">
                      {addressLines(current[kind], current.countries[kind]).map((l, i) => <span key={i}>{l}</span>)}
                    </address>
                  )}
                </div>
                {edit(kind === 'billing' ? t('addresses.billing') : t('addresses.shipping'), kind)}
              </div>
            ))}
          </div>
        )}
      </Card>
      {account.company_locations?.length ? <Companies locations={account.company_locations} countries={current?.countries.shipping ?? []} /> : null}
      {fields.data?.length ? (
        <Card title={t('profile.fields')}>
          <dl className="merqa-ac-rows">
            {fields.data.map((f) => (
              <div key={f.namespace + '.' + f.key} className="merqa-ac-row">
                <dt className="merqa-ac-row__label">{f.name}</dt>
                <dd className="merqa-ac-row__value">{fieldValue(f, config.locale)}</dd>
              </div>
            ))}
          </dl>
        </Card>
      ) : null}
      {dialog === 'name' ? <NameDialog onClose={close} onSaved={() => done(t('profile.updated'))} /> : null}
      {dialog === 'email' ? <EmailDialog onClose={close} onSaved={() => done(t('profile.email_updated'))} /> : null}
      {(dialog === 'billing' || dialog === 'shipping') && current ? (
        <AddressDialog kind={dialog} data={current} onClose={close} onSaved={(next) => { setData(next); done(t('addresses.updated')) }} />
      ) : null}
    </div>
  )
}

const NAME_FIELDS = new Set(['first_name', 'last_name', 'display_name'])
const ADDRESS_FIELDS: (keyof Address)[] = ['country', 'first_name', 'last_name', 'company', 'address_1', 'address_2', 'city', 'state', 'postcode', 'phone', 'email']

function useProfileSave() {
  const { t, api, account, setAccount } = useApp()
  const [errors, setErrors] = useState<FormErrors | null>(null)
  const [busy, setBusy] = useState(false)
  const c = account.customer!
  const save = async (change: { first_name?: string; last_name?: string; display_name?: string }) => {
    if (busy) return false
    setBusy(true)
    setErrors(null)
    try {
      setAccount(await api.saveProfile({ first_name: c.first_name, last_name: c.last_name, display_name: c.display_name, ...change }))
      return true
    } catch (e) {
      setErrors(formErrors(e, t, NAME_FIELDS))
      return false
    } finally {
      setBusy(false)
    }
  }
  return { save, errors, busy }
}

function useDiscardConfirm(dirty: boolean, busy: boolean, onClose: () => void) {
  const { t } = useApp()
  const [confirming, setConfirming] = useState(false)
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => { if (confirming) ref.current?.focus() }, [confirming])
  const requestClose = () => {
    if (busy) return
    if (dirty && !confirming) { setConfirming(true); return }
    onClose()
  }
  const modalActions = confirming
    ? {
        onClose: () => setConfirming(false),
        primaryAction: { content: t('profile.discard_confirm'), destructive: true, onAction: onClose },
        secondaryActions: [{ content: t('profile.keep_editing'), onAction: () => setConfirming(false) }],
      }
    : undefined
  const notice = confirming ? (
    <div ref={ref} tabIndex={-1}><Banner tone="warning">{t('profile.discard_title')}</Banner></div>
  ) : null
  return { confirming, requestClose, modalActions, notice }
}

function NameDialog({ onClose, onSaved }: { onClose: () => void; onSaved: () => void }) {
  const { t, account } = useApp()
  const c = account.customer!
  const [form, setForm] = useState({ first_name: c.first_name, last_name: c.last_name, display_name: c.display_name })
  const { save, errors, busy } = useProfileSave()
  const errRef = useRef<HTMLDivElement>(null)
  useEffect(() => { if (errors?.banner) errRef.current?.focus() }, [errors?.banner])
  const dirty = form.first_name !== c.first_name || form.last_name !== c.last_name || form.display_name !== c.display_name
  const discard = useDiscardConfirm(dirty, busy, onClose)
  const set = (k: keyof typeof form) => (v: string) => setForm((f) => ({ ...f, [k]: v }))
  const submit = async () => { if (!busy && !discard.confirming && await save(form)) onSaved() }
  return (
    <Modal open title={t('profile.edit_name')} onClose={discard.requestClose}
      primaryAction={{ content: t('profile.save'), onAction: submit, loading: busy }}
      secondaryActions={[{ content: t('addresses.cancel'), onAction: discard.requestClose, disabled: busy }]}
      {...discard.modalActions}>
      <Modal.Section>
        {discard.notice ?? (
          <form onSubmit={(e) => { e.preventDefault(); void submit() }}>
            <FormLayout>
              {errors?.banner ? <div ref={errRef} tabIndex={-1}><Banner tone="critical">{errors.banner}</Banner></div> : null}
              <FormLayout.Group columns={2}>
                <Input label={t('profile.first_name')} autoComplete="given-name" value={form.first_name} onChange={set('first_name')} error={errors?.fields.first_name} />
                <Input label={t('profile.last_name')} autoComplete="family-name" value={form.last_name} onChange={set('last_name')} error={errors?.fields.last_name} />
              </FormLayout.Group>
              <Input label={t('profile.display_name')} helpText={t('profile.display_name_hint')} value={form.display_name} onChange={set('display_name')} error={errors?.fields.display_name} />
            </FormLayout>
          </form>
        )}
      </Modal.Section>
    </Modal>
  )
}

/**
 * EmailDialog changes the account email: the new address first, then the code
 * sent to it; the email changes only once that code is entered.
 */
function EmailDialog({ onClose, onSaved }: { onClose: () => void; onSaved: () => void }) {
  const { t, api, setAccount } = useApp()
  const [email, setEmail] = useState('')
  const [sentTo, setSentTo] = useState<string | null>(null)
  const [resendAfter, setResendAfter] = useState(0)
  const [code, setCode] = useState('')
  const [error, setError] = useState<{ text: string; field?: 'email' | 'code' } | null>(null)
  const [busy, setBusy] = useState(false)
  const errRef = useRef<HTMLDivElement>(null)
  useEffect(() => { if (error && !error.field) errRef.current?.focus() }, [error])
  const dirty = Boolean(sentTo || email.trim() || code.trim())
  const discard = useDiscardConfirm(dirty, busy, onClose)
  const fail = (err: unknown) => {
    const code = err instanceof ApiError ? err.code : ''
    setError({ text: errorText(err, t), field: code === 'invalid_email' ? 'email' : code === 'invalid_code' ? 'code' : undefined })
  }
  const send = async () => {
    if (busy || !email.trim() || discard.confirming) return
    setBusy(true)
    setError(null)
    try {
      const sent = await api.sendEmailCode(email.trim())
      setSentTo(email.trim())
      setResendAfter(sent.resend_after)
    } catch (err) {
      fail(err)
    } finally {
      setBusy(false)
    }
  }
  const confirm = async (value: string) => {
    if (!sentTo || value.length !== 6 || busy || discard.confirming) return
    setBusy(true)
    setError(null)
    try {
      setAccount(await api.changeEmail(sentTo, value))
      onSaved()
    } catch (err) {
      setCode('')
      fail(err)
      setBusy(false)
    }
  }
  const resend = async () => {
    try {
      return (await api.sendEmailCode(sentTo!)).resend_after
    } catch (err) {
      fail(err)
      return 0
    }
  }
  return (
    <Modal open title={t('profile.email_change')} onClose={discard.requestClose}
      primaryAction={sentTo
        ? { content: t('profile.email_confirm'), onAction: () => void confirm(code), loading: busy, disabled: code.length !== 6 }
        : { content: t('profile.email_send'), onAction: () => void send(), loading: busy, disabled: !email.trim() }}
      secondaryActions={[{ content: t('addresses.cancel'), onAction: discard.requestClose, disabled: busy }]}
      {...discard.modalActions}>
      <Modal.Section>
        {discard.notice ?? (
          <form onSubmit={(e) => { e.preventDefault(); void (sentTo ? confirm(code) : send()) }}>
            <FormLayout>
              {error && !error.field ? <div ref={errRef} tabIndex={-1}><Banner tone="critical">{error.text}</Banner></div> : null}
              {sentTo ? (
                <>
                  <p className="merqa-ac-meta"><SentTo email={sentTo} /></p>
                  <CodeField value={code} onChange={setCode} onComplete={(v) => void confirm(v)} error={error?.field === 'code' ? error.text : undefined}
                    disabled={busy} resendAfter={resendAfter} onResend={resend} />
                </>
              ) : (
                <Input label={t('profile.email_new')} placeholder={t('signin.email_placeholder')} type="email" autoComplete="email" autoFocus value={email} onChange={setEmail}
                  helpText={t('profile.email_help')} error={error?.field === 'email' ? error.text : undefined} />
              )}
            </FormLayout>
            <ChallengeSlot />
          </form>
        )}
      </Modal.Section>
    </Modal>
  )
}

function AddressDialog({ kind, data, onClose, onSaved }: { kind: Kind; data: Addresses; onClose: () => void; onSaved: (a: Addresses) => void }) {
  const { t, api } = useApp()
  const countries = data.countries[kind]
  const [draft, setDraft] = useState<Address>(data[kind])
  const [errors, setErrors] = useState<FormErrors | null>(null)
  const [busy, setBusy] = useState(false)
  const errRef = useRef<HTMLDivElement>(null)
  useEffect(() => { if (errors?.banner) errRef.current?.focus() }, [errors?.banner])
  const knownFields = useMemo(
    () => new Set(kind === 'billing' ? ADDRESS_FIELDS : ADDRESS_FIELDS.filter((k) => k !== 'email')),
    [kind],
  )
  const dirty = ADDRESS_FIELDS.some((k) => (k === 'email' && kind !== 'billing' ? false : (draft[k] ?? '') !== (data[kind][k] ?? '')))
  const discard = useDiscardConfirm(dirty, busy, onClose)
  const submit = async () => {
    if (busy || discard.confirming) return
    setBusy(true)
    setErrors(null)
    try {
      onSaved(await api.saveAddress(kind, toPayload(draft, kind)))
    } catch (e) {
      setErrors(formErrors(e, t, knownFields))
    } finally {
      setBusy(false)
    }
  }
  return (
    <Modal open title={kind === 'billing' ? t('addresses.billing') : t('addresses.shipping')} onClose={discard.requestClose}
      primaryAction={{ content: t('addresses.save'), onAction: submit, loading: busy }}
      secondaryActions={[{ content: t('addresses.cancel'), onAction: discard.requestClose, disabled: busy }]}
      {...discard.modalActions}>
      <Modal.Section>
        {discard.notice ?? (
          <form onSubmit={(e) => { e.preventDefault(); void submit() }}>
            <FormLayout>
              {errors?.banner ? <div ref={errRef} tabIndex={-1}><Banner tone="critical">{errors.banner}</Banner></div> : null}
              <AddressFields kind={kind} countries={countries} draft={draft} setDraft={setDraft} errors={errors} />
            </FormLayout>
          </form>
        )}
      </Modal.Section>
    </Modal>
  )
}

export function AddressFields({ kind, countries, draft, setDraft, errors }: {
  kind: Kind; countries: Country[]; draft: Address; setDraft: Dispatch<SetStateAction<Address>>; errors?: FormErrors | null
}) {
  const { t } = useApp()
  const set = (name: keyof Address) => (value: string) => setDraft((d) => ({ ...d, [name]: value }))
  const states = statesFor(countries, draft.country)
  // Woo's own labels for the country (State, Province, County…; ZIP Code, Postcode…), else the theme's.
  const country = countries.find((c) => c.code === draft.country)
  const stateLabel = country?.state_label || t('addresses.province')
  const postcodeLabel = country?.postcode_label || t('addresses.zip')
  const err = (name: string) => errors?.fields[name]
  return (
    <>
      <SearchSelect
        label={t('addresses.country')}
        placeholder={t('addresses.select_country')}
        searchPlaceholder={t('addresses.search_countries')}
        emptyText={t('addresses.no_countries')}
        options={countries.map((c) => ({ label: c.name, value: c.code }))}
        value={draft.country ?? ''}
        onChange={(code) => setDraft((d) => changeCountry(d, code, countries))}
        error={err('country')}
      />
      <FormLayout.Group columns={2}>
        <Input label={t('addresses.first_name')} autoComplete={`${kind} given-name`} value={draft.first_name ?? ''} onChange={set('first_name')} error={err('first_name')} />
        <Input label={t('addresses.last_name')} autoComplete={`${kind} family-name`} value={draft.last_name ?? ''} onChange={set('last_name')} error={err('last_name')} />
      </FormLayout.Group>
      <Input label={t('addresses.company')} autoComplete={`${kind} organization`} value={draft.company ?? ''} onChange={set('company')} error={err('company')} />
      <Input label={t('addresses.address1')} autoComplete={`${kind} address-line1`} value={draft.address_1 ?? ''} onChange={set('address_1')} error={err('address_1')} />
      <Input label={t('addresses.address2')} autoComplete={`${kind} address-line2`} value={draft.address_2 ?? ''} onChange={set('address_2')} error={err('address_2')} />
      <FormLayout.Group columns={3}>
        <Input label={t('addresses.city')} autoComplete={`${kind} address-level2`} value={draft.city ?? ''} onChange={set('city')} error={err('city')} />
        {states.length ? (
          <SearchSelect label={stateLabel} placeholder={t('addresses.select_province')} searchPlaceholder={t('addresses.search')} emptyText={t('addresses.no_matches')}
            options={states.map((s) => ({ label: s.name, value: s.code }))} value={draft.state ?? ''} onChange={set('state')} error={err('state')} />
        ) : (
          <Input label={stateLabel} autoComplete={`${kind} address-level1`} value={draft.state ?? ''} onChange={set('state')} error={err('state')} />
        )}
        <Input label={postcodeLabel} autoComplete={`${kind} postal-code`} value={draft.postcode ?? ''} onChange={set('postcode')} error={err('postcode')} />
      </FormLayout.Group>
      <Input label={t('addresses.phone')} type="tel" autoComplete={`${kind} tel`} value={draft.phone ?? ''} onChange={set('phone')} error={err('phone')} />
      {kind === 'billing' ? <Input label={t('addresses.email')} type="email" autoComplete="email" value={draft.email ?? ''} onChange={set('email')} error={err('email')} /> : null}
    </>
  )
}
