// The pickup point picker under a selected pickup option (pickup-points.md; plan 2026-11-29-pickup-point-picker):
// the chosen point with Change, or a search by postcode and town and the points nearest first, each with its carrier,
// type, street, distance and today's hours (the week on demand), a post number where the carrier asks for one, and
// the store's refusals in the shopper's words. A list, no map: nothing loads from a third party.
import { useSignal } from '@preact/signals'

import * as P from '../pickup'
import type { PickupPoint, Rate } from '../types'
import { Icon } from '../ui/icons'
import { pickerId, type Picker, type Store } from './store'

const FIRST = 5

export function Pickup({ store, pkg, rate }: { store: Store; pkg: string; rate: Rate }) {
  const { t } = store
  const id = pickerId(pkg)
  const state = store.picker(pkg)
  const chosen = rate.pickup!.point
  const error = store.errors.value[id]
  // The panel's top takes the focus after a refusal or a missing point: what happened is said right there, above the list.
  return (
    <div class="merqa-co-pickup" role="group" aria-label={rate.name}>
      <div id={id} class="merqa-co-pickup__top" tabIndex={-1}>
        {error ? <p id={id + '-error'} class="merqa-co-pickup__notice"><Icon name="alert" small /><span>{error}</span></p> : null}
        {state.notice && (!chosen || state.open) ? <p class="merqa-co-pickup__notice" role="alert"><Icon name="alert" small /><span>{state.notice}</span></p> : null}
      </div>
      {chosen && !state.open ? <Chosen store={store} pkg={pkg} point={chosen} /> : <Choose store={store} pkg={pkg} state={state} />}
    </div>
  )
}

function Chosen({ store, pkg, point }: { store: Store; pkg: string; point: PickupPoint }) {
  const { t } = store
  const id = pickerId(pkg)
  const who = store.values.value.shipping_address
  const collector = [who.first_name, who.last_name].map((v) => String(v || '').trim()).filter(Boolean).join(' ')
  return (
    <div class="merqa-co-pickup__chosen">
      <Icon name="pin" class="merqa-co-pickup__pin" />
      <div id={id + '-chosen'} class="merqa-co-point__body" tabIndex={-1}>
        <span class="merqa-co-point__name">{point.name}</span>
        <span class="merqa-co-point__meta">{point.carrier_name} · {P.typeText(t, point.type)}</span>
        <span class="merqa-co-point__meta">{P.pointLine(point)}</span>
        {point.post_number_value ? <span class="merqa-co-point__meta">{numberLabel(store, point)}: {point.post_number_value}</span> : null}
        {collector ? <span class="merqa-co-point__meta">{t('pickup_collected_by')}: {collector}</span> : null}
      </div>
      <button type="button" class="merqa-co-link-button" disabled={store.busy.value} onClick={() => store.changePoint(pkg)}>{t('pickup_change')}</button>
    </div>
  )
}

const numberLabel = (store: Store, p: PickupPoint) => store.t(p.carrier === 'dhl' ? 'pickup_post_number' : 'pickup_customer_number')

function Choose({ store, pkg, state }: { store: Store; pkg: string; state: Picker }) {
  const { t } = store
  const id = pickerId(pkg)
  const busy = store.busy.value
  const label = (key: string, fallback: string) => store.addressFields('shipping_address').find((f) => f.key === key)?.label || t(fallback)
  const search = () => void store.searchPoints(pkg)
  const enter = (e: KeyboardEvent) => { if (e.key === 'Enter') { e.preventDefault(); search() } }
  const notFound = state.phase === 'refused' && state.refusal === 'not_found'
  const input = (key: 'postcode' | 'city', text: string, extra: Record<string, unknown>) => (
    <div class="merqa-co-field">
      <input id={id + '-' + key} class="merqa-co-input" dir="auto" value={state[key]} placeholder={text} disabled={busy} {...extra}
        onInput={(e) => store.setPicker(pkg, { [key]: e.currentTarget.value })} onKeyDown={enter} />
      <label for={id + '-' + key}>{text}</label>
    </div>
  )
  return (
    <>
      <p class="merqa-co-hint merqa-co-pickup__note">{t('pickup_note')}</p>
      <div class="merqa-co-pickup__search" role="search">
        {input('postcode', label('postcode', 'pickup_postcode'), { autocomplete: 'off', maxLength: 12, 'aria-invalid': notFound ? 'true' : undefined, 'aria-describedby': id + '-postcode-error' })}
        {input('city', label('city', 'pickup_city'), { autocomplete: 'off', maxLength: 80 })}
        <button type="button" class="merqa-co-coupon-button" disabled={busy || state.phase === 'loading'} onClick={search}>{t('pickup_search')}</button>
      </div>
      <p id={id + '-postcode-error'} class="merqa-co-error" hidden={!notFound}>{notFound ? t('pickup_not_found') : ''}</p>
      <Results store={store} pkg={pkg} state={state} retry={search} />
    </>
  )
}

function Results({ store, pkg, state, retry }: { store: Store; pkg: string; state: Picker; retry: () => void }) {
  const { t } = store
  const id = pickerId(pkg)
  if (state.phase === 'idle') return null
  if (state.phase === 'loading') {
    // The list's own shape: a row per point, a bar per line, so nothing moves when the points arrive.
    return (
      <div class="merqa-co-points" aria-hidden="true">
        {[0, 1, 2].map((i) => (
          <div key={i} class="merqa-co-point"><div class="merqa-co-point__row">
            <span class="merqa-co-tile__mark" />
            <span class="merqa-co-point__body">
              <span class="merqa-co-point__name"><span class="merqa-co-sk merqa-co-skt merqa-co-skw-60" /></span>
              <span class="merqa-co-point__meta"><span class="merqa-co-sk merqa-co-skt merqa-co-skw-40" /></span>
              <span class="merqa-co-point__meta"><span class="merqa-co-sk merqa-co-skt merqa-co-skw-80" /></span>
              <span class="merqa-co-point__today"><span class="merqa-co-sk merqa-co-skt merqa-co-skw-50" /></span>
            </span>
            <span class="merqa-co-point__distance"><span class="merqa-co-sk merqa-co-skt merqa-co-skw-link" /></span>
          </div></div>
        ))}
      </div>
    )
  }
  if (state.phase === 'refused') {
    if (state.refusal === 'not_found') return null
    const again = state.refusal === 'limited' || state.refusal === 'unavailable'
    return (
      <div class="merqa-co-placeholder merqa-co-pickup__refused">
        <Icon name="alert" />
        <span>{P.refusalText(t, state.refusal!)}{again ? ' ' : ''}{again ? <button type="button" class="merqa-co-link-button" disabled={store.busy.value} onClick={retry}>{t('retry')}</button> : null}</span>
      </div>
    )
  }
  const found = state.found!
  const place = [found.postcode, found.city].filter(Boolean).join(' ')
  if (!found.points.length) return <p class="merqa-co-placeholder"><Icon name="pin" /><span>{t('pickup_none', { place })}</span></p>
  const shown = state.more ? found.points : found.points.slice(0, FIRST)
  return (
    <>
      <p id={id + '-near'} class="merqa-co-pickup__near">{t('pickup_near', { place })}</p>
      <div class="merqa-co-points" role="radiogroup" aria-label={t('pickup_points')} aria-describedby={id + '-near'}>
        {shown.map((p, i) => <Point key={p.id} store={store} pkg={pkg} state={state} point={p} index={i} />)}
      </div>
      {shown.length < found.points.length ? (
        <button type="button" class="merqa-co-ghost merqa-co-pickup__more" onClick={() => {
          store.setPicker(pkg, { more: true })
          requestAnimationFrame(() => document.querySelector<HTMLInputElement>('#' + id + '-p' + FIRST + ' input')?.focus())
        }}><Icon name="chevron" small /><span>{t('pickup_more')}</span></button>
      ) : null}
    </>
  )
}

function Point({ store, pkg, state, point, index }: { store: Store; pkg: string; state: Picker; point: PickupPoint; index: number }) {
  const { t } = store
  const locale = store.config.locale || 'en'
  const id = pickerId(pkg)
  const rid = id + '-p' + index
  const week = useSignal(false)
  const marked = state.marked === point.id
  const closed = state.closed.includes(point.id)
  const hours = point.opening_hours || []
  const now = new Date()
  const today = P.today(t, hours, now, locale)
  const field = P.postNumberField(point)
  const busy = store.busy.value
  const name = field.required ? numberLabel(store, point) : t('optional', { label: numberLabel(store, point) })
  return (
    <div id={rid} class={'merqa-co-point' + (marked ? ' is-marked' : '') + (closed ? ' is-closed' : '')}>
      <label class="merqa-co-point__row">
        <input type="radio" class="merqa-co-tile__input" name={id + '-point'} value={point.id} checked={marked} disabled={closed || busy} onChange={() => store.markPoint(pkg, point.id)} />
        <span class="merqa-co-tile__mark" aria-hidden="true" />
        <span class="merqa-co-point__body">
          <span class="merqa-co-point__name">{point.name}</span>
          <span class="merqa-co-point__meta">{point.carrier_name} · {P.typeText(t, point.type)}</span>
          <span class="merqa-co-point__meta">{P.pointLine(point)}</span>
          {today ? <span class="merqa-co-point__today">{today}</span> : null}
        </span>
        <span class="merqa-co-point__distance">{P.distance(point.distance_m, locale)}</span>
      </label>
      {hours.length ? (
        <button type="button" class="merqa-co-point__toggle" aria-expanded={week.value ? 'true' : 'false'} aria-controls={rid + '-week'} onClick={() => { week.value = !week.value }}>
          <span>{t('pickup_hours')}</span><Icon name="chevron" small />
        </button>
      ) : null}
      {hours.length && week.value ? (
        <table id={rid + '-week'} class="merqa-co-week">
          <tbody>
            {P.week(locale).map((d) => (
              <tr key={d} class={d === (now.getDay() || 7) ? 'is-today' : undefined}><th scope="row">{P.dayName(d, locale)}</th><td>{P.dayHours(t, hours, d, locale)}</td></tr>
            ))}
          </tbody>
        </table>
      ) : null}
      {marked && !closed ? (
        <div class="merqa-co-point__use">
          {field.asked ? (
            <div class="merqa-co-field">
              <input id={id + '-number'} class="merqa-co-input" value={state.number} placeholder={name} autocomplete="off" maxLength={20} inputMode={point.carrier === 'dhl' ? 'numeric' : 'text'}
                required={field.required} disabled={busy} aria-invalid={state.numberError ? 'true' : undefined} aria-describedby={id + '-number-hint ' + id + '-number-error'}
                onInput={(e) => store.setPicker(pkg, { number: e.currentTarget.value, numberError: '' })}
                onKeyDown={(e) => { if (e.key === 'Enter') { e.preventDefault(); void store.choosePoint(pkg) } }} />
              <label for={id + '-number'}>{name}</label>
              <p id={id + '-number-hint'} class="merqa-co-hint merqa-co-point__hint" hidden={!field.hint}>{field.hint ? t('pickup_post_number_hint') : ''}</p>
              <p id={id + '-number-error'} class="merqa-co-error" hidden={!state.numberError}>{state.numberError}</p>
            </div>
          ) : null}
          <button type="button" class="merqa-co-coupon-button merqa-co-pickup__use" disabled={busy || state.selecting} aria-busy={state.selecting ? 'true' : undefined} onClick={() => void store.choosePoint(pkg)}>{t('pickup_use')}</button>
        </div>
      ) : null}
      {marked && state.pointError ? <p class="merqa-co-error merqa-co-point__error" role="alert">{state.pointError}</p> : null}
    </div>
  )
}
