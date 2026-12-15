import test from 'node:test'
import assert from 'node:assert/strict'
import vm from 'node:vm'
import { readFileSync } from 'node:fs'

const source = readFileSync(new URL('./theme/assets/consent.js', import.meta.url), 'utf8')

// The platform runtime as the contract defines it: get, set, open, shown and merqa:consent-change.
function runtime(initial = { mode: 'required', decided: false, analytics: false, marketing: false }) {
  const calls = { set: [], shown: 0, open: 0 }
  let state = { ...initial }
  const listeners = {}
  const document = {
    documentElement: { style: { setProperty(name, value) { document.space = value } } },
    keep: [],
    standins: [],
    querySelectorAll: (s) => s === '[data-consent-keep], [data-add-to-cart]' ? document.keep : s === '[data-consent-standin]' ? document.standins : [],
    addEventListener: (type, fn) => (listeners[type] ||= []).push(fn),
    dispatchEvent: (event) => (listeners[event.type] || []).forEach(fn => fn(event)),
    getElementById: (id) => id === 'main' ? main : null,
    querySelector: () => null,
    activeElement: null,
  }
  const main = { focus() { document.activeElement = main } }
  const window = {
    innerHeight: 800,
    wide: false,
    events: [],
    matchMedia: () => ({ matches: window.wide }),
    dispatchEvent: (event) => window.events.push(event.type),
    scroll: null,
    addEventListener: (type, fn) => { if (type === 'scroll') window.scroll = fn },
    removeEventListener: (type) => { if (type === 'scroll') window.scroll = null },
    MerqaConsent: {
      get: () => ({ ...state }),
      set(choice) {
        calls.set.push({ ...choice })
        const gpc = state.mode === 'required' && window.__merqaGPC === true
        state = { ...state, decided: true, analytics: choice.analytics && !gpc, marketing: choice.marketing && !gpc }
        document.dispatchEvent({ type: 'merqa:consent-change' })
      },
      open() { calls.open++; document.dispatchEvent({ type: 'merqa:consent-open' }) },
      shown() { calls.shown++ },
    },
  }
  return { window, document, calls, change: (next) => { state = { ...state, ...next }; document.dispatchEvent({ type: 'merqa:consent-change' }) } }
}

// The snippet's markup as the theme renders it (snippets/consent.liquid), reduced to what the script uses.
function markup(document, { banner: withBanner = true } = {}) {
  const element = (props = {}) => ({ hidden: false, disabled: false, dataset: {}, ...props, closest(selector) { return selector === 'button' && this.tag === 'button' ? this : null }, focus() { document.activeElement = this } })
  const button = (dataset, text) => element({ tag: 'button', dataset, textContent: text })
  const banner = element({ hidden: true, contains: (node) => [bannerAccept, bannerReject, manage, banner].includes(node), getBoundingClientRect: () => ({ top: 640, bottom: 784, left: 16, right: 464 }) })
  const bannerAccept = button({ consentChoice: 'accept' }, 'Accept all'), bannerReject = button({ consentChoice: 'reject' }, 'Reject all'), manage = button({ consentManage: '' }, 'Manage choices')
  const analytics = element({ type: 'checkbox', checked: false, dataset: { consentPurpose: 'analytics' } })
  const marketing = element({ type: 'checkbox', checked: false, dataset: { consentPurpose: 'marketing' } })
  const dialogAccept = button({ consentChoice: 'accept' }, 'Accept all'), dialogReject = button({ consentChoice: 'reject' }, 'Reject all'), save = button({ consentChoice: 'save' }, 'Save choices'), close = button({ consentClose: '' }, '')
  const gpc = element({ hidden: true })
  const dialog = element({ open: false, showModal() { this.open = true }, close() { this.open = false } })
  const live = { textContent: '' }
  let onClick
  const root = {
    dataset: { saved: 'Your privacy choices are saved.' },
    querySelector: (s) => ({ '[data-consent-banner]': withBanner ? banner : null, dialog, '[data-consent-gpc]': gpc, '[data-consent-dialog] [data-consent-choice="accept"]': dialogAccept })[s] ?? null,
    querySelectorAll: (s) => s === '[data-consent-purpose]' ? [analytics, marketing] : [],
    addEventListener: (type, fn) => { if (type === 'click') onClick = fn },
  }
  document.querySelector = (s) => s === 'merqa-consent' ? root : s === '[data-live="polite"]' ? live : null
  const click = (node) => onClick({ target: node })
  return { root, banner, dialog, analytics, marketing, gpc, live, click, bannerAccept, bannerReject, manage, dialogAccept, dialogReject, save, close }
}

function load(state, { wide = false, keep = [], standins = [] } = {}) {
  const r = runtime(state)
  r.window.wide = wide
  r.document.keep = keep
  r.document.standins = standins
  // snippets/consent.liquid renders the banner only in a market that asks.
  const page = markup(r.document, { banner: r.window.MerqaConsent.get().mode === 'required' })
  vm.runInNewContext(source, { window: r.window, document: r.document, navigator: {}, ResizeObserver: undefined, Event: class { constructor(type) { this.type = type } }, requestAnimationFrame: (fn) => fn() })
  return { ...r, page }
}

test('banner accepts or rejects in one click through MerqaConsent', () => {
  for (const [button, choice] of [['bannerAccept', { analytics: true, marketing: true }], ['bannerReject', { analytics: false, marketing: false }]]) {
    const { page, calls, document } = load()
    assert.equal(page.banner.hidden, false, 'an undecided visitor in a required market sees the banner')
    assert.equal(calls.shown, 1, 'the showing is counted once')
    assert.equal(document.activeElement, page.banner, 'focus goes to the banner once')
    assert.equal(document.space, '160px', 'the page keeps room for the banner at its end')
    page.click(page[button])
    assert.deepEqual(calls.set, [choice], 'one click records the whole choice')
    assert.equal(page.banner.hidden, true)
    assert.equal(document.space, '0px')
    assert.equal(document.activeElement?.focus !== undefined && document.activeElement !== page.banner, true, 'focus leaves the hidden banner for the page')
    assert.equal(page.live.textContent, 'Your privacy choices are saved.')
    assert.equal(calls.shown, 1)
  }
  // A visitor who already chose, or a choice made in another tab, never sees it.
  const decided = load({ mode: 'required', decided: true, analytics: false, marketing: false })
  assert.equal(decided.page.banner.hidden, true)
  assert.equal(decided.calls.shown, 0)
  const other = load()
  other.change({ decided: true })
  assert.equal(other.page.banner.hidden, true)
  // A market that does not ask never shows the banner.
  const legacy = load({ mode: 'legacy', decided: false, analytics: true, marketing: true })
  assert.equal(legacy.calls.shown, 0)
  assert.equal(legacy.document.space, undefined, 'and keeps no room for one')
})

// A market that does not ask (storefront-consent.md "Two kinds of market"): tracking is on until the shopper opts
// out from the footer's privacy settings; the dialog shows what is on and one click turns it off.
test('in a market that does not ask the privacy settings show tracking on and opt out', () => {
  const { page, calls, window, change } = load({ mode: 'legacy', decided: false, analytics: true, marketing: true })
  window.MerqaConsentPanel.open()
  assert.equal(page.dialog.open, true)
  assert.equal(calls.shown, 1)
  assert.deepEqual([page.analytics.checked, page.marketing.checked], [true, true], 'the switches show what is on now')
  assert.deepEqual([page.analytics.disabled, page.marketing.disabled, page.gpc.hidden], [false, false, true])
  page.click(page.dialogReject)
  assert.deepEqual(calls.set, [{ analytics: false, marketing: false }], 'Reject all opts out of both')
  assert.equal(page.dialog.open, false)
  assert.equal(page.live.textContent, 'Your privacy choices are saved.')
  // The stored opt-out is what the dialog shows next; marketing alone can be switched back on.
  window.MerqaConsentPanel.open()
  assert.deepEqual([page.analytics.checked, page.marketing.checked], [false, false])
  page.marketing.checked = true
  page.click(page.save)
  assert.deepEqual(calls.set.at(-1), { analytics: false, marketing: true })
  // Global Privacy Control there opts out of marketing by default but locks nothing: the shopper may still choose.
  const gpc = load({ mode: 'legacy', decided: false, analytics: true, marketing: false })
  gpc.window.__merqaGPC = true
  gpc.window.MerqaConsentPanel.open()
  assert.deepEqual([gpc.page.analytics.checked, gpc.page.marketing.checked], [true, false])
  assert.deepEqual([gpc.page.marketing.disabled, gpc.page.dialogAccept.disabled, gpc.page.gpc.hidden], [false, false, true])
  // An opt-out made in another tab is what the dialog shows when opened again.
  change({ decided: true, analytics: false, marketing: false })
  window.MerqaConsentPanel.open()
  assert.deepEqual([page.analytics.checked, page.marketing.checked], [false, false])
})

// The corner card never sits on a page's primary action (storefront-consent.md "Not a wall"): on wide screens it takes
// the other corner when it would cover one; the page is told the banner's height so the buy bar can stand in.
test('the corner card keeps off a page primary action', () => {
  const rect = (left, right, top, bottom) => ({ getBoundingClientRect: () => ({ left, right, top, bottom, width: right - left }) })
  const covered = load(undefined, { wide: true, keep: [rect(100, 500, 700, 746)] })
  assert.equal(covered.page.banner.dataset.side, 'end', 'a covered action sends the card to the other corner')
  assert.deepEqual(covered.window.events, ['merqa:consent-space'])
  const clear = load(undefined, { wide: true, keep: [rect(700, 1100, 700, 746), rect(100, 500, 300, 346)] })
  assert.equal(clear.page.banner.dataset.side, undefined, 'an action elsewhere leaves the card where it is')
  // An action not laid out (zero width) does not count; phones keep the full-width banner.
  assert.equal(load(undefined, { wide: true, keep: [rect(100, 100, 700, 746)] }).page.banner.dataset.side, undefined)
  assert.equal(load(undefined, { keep: [rect(100, 500, 700, 746)] }).page.banner.dataset.side, undefined)
  covered.page.click(covered.page.bannerReject)
  assert.deepEqual(covered.window.events, ['merqa:consent-space', 'merqa:consent-space'], 'the page is told the banner closed')
})

// On a phone a page's stand-in bar (the cart's) shows above the banner while the banner covers the action it stands
// in for, follows the shopper's scrolling, and goes when the banner closes.
test('a stand-in bar shows while the banner covers its action', () => {
  const standin = (top) => {
    let rect = { top, bottom: top + 46, width: 300 }
    const target = { getBoundingClientRect: () => rect }
    const classes = new Set(), attrs = { inert: '' }
    const bar = { parentElement: { querySelector: (s) => s === '[data-consent-keep]' ? target : null }, classList: { toggle: (k, on) => on ? classes.add(k) : classes.delete(k) },
      toggleAttribute: (k, on) => { if (on) attrs[k] = ''; else delete attrs[k] }, setAttribute: (k, v) => { attrs[k] = v }, shown: () => classes.has('is-visible') && !('inert' in attrs) && attrs['aria-hidden'] === 'false',
      move: (to) => { rect = { top: to, bottom: to + 46, width: 300 } } }
    return bar
  }
  // The banner's top is at 640 of 800: an action at 700 is under it, one at 300 is not, one at 900 is below the screen.
  const covered = standin(700), above = standin(300), below = standin(900)
  const page = load(undefined, { standins: [covered, above, below] })
  assert.deepEqual([covered.shown(), above.shown(), below.shown()], [true, false, false])
  covered.move(500); page.window.scroll()
  assert.equal(covered.shown(), false, 'scrolled into view above the banner')
  covered.move(700); page.window.scroll()
  assert.equal(covered.shown(), true)
  page.page.click(page.page.bannerAccept)
  assert.equal(covered.shown(), false, 'gone with the banner')
  assert.equal(page.window.scroll, null, 'no scroll listener once answered')
  // Wide screens have no stand-in: the corner card moves instead.
  const wide = standin(700)
  load(undefined, { wide: true, standins: [wide] })
  assert.equal(wide.shown(), false)
})

test('choice dialog saves separate analytics and marketing choices and follows GPC', () => {
  const { page, calls, window } = load()
  page.click(page.manage)
  assert.equal(page.dialog.open, true, 'Manage choices opens the dialog')
  assert.equal(calls.shown, 1, 'moving from the banner to its dialog is the same showing')
  assert.deepEqual([page.analytics.checked, page.marketing.checked], [false, false], 'nothing is pre-selected')
  page.analytics.checked = true
  page.click(page.save)
  assert.deepEqual(calls.set, [{ analytics: true, marketing: false }])
  assert.equal(page.dialog.open, false)
  assert.equal(page.banner.hidden, true)

  // Later, from the footer: the dialog shows the saved choice and counts a new showing.
  window.MerqaConsentPanel.open()
  assert.equal(page.dialog.open, true)
  assert.equal(calls.shown, 2)
  assert.deepEqual([page.analytics.checked, page.marketing.checked], [true, false])
  page.click(page.close)
  assert.equal(page.dialog.open, false)
  assert.equal(calls.set.length, 1, 'closing changes nothing')
  window.MerqaConsentPanel.open(); page.click(page.dialogReject)
  assert.deepEqual(calls.set.at(-1), { analytics: false, marketing: false })
  window.MerqaConsentPanel.open(); page.click(page.dialogAccept)
  assert.deepEqual(calls.set.at(-1), { analytics: true, marketing: true })

  // Global Privacy Control: both stay off and cannot be switched on.
  const gpc = load({ mode: 'required', decided: true, analytics: false, marketing: false })
  gpc.window.__merqaGPC = true
  gpc.window.MerqaConsentPanel.open()
  assert.equal(gpc.page.gpc.hidden, false)
  assert.deepEqual([gpc.page.analytics.disabled, gpc.page.marketing.disabled, gpc.page.dialogAccept.disabled], [true, true, true])
  assert.deepEqual([gpc.page.analytics.checked, gpc.page.marketing.checked], [false, false])
})

test('the loader imports the banner only when needed', async () => {
  const ui = readFileSync(new URL('./theme/assets/ui.js', import.meta.url), 'utf8').replace(/^export /gm, '').replace(/\bimport\(/g, '__import(')
  const run = (state, consentMarkup = true) => {
    const imports = [], document = new EventTarget(), calls = { open: 0, panel: 0 }
    Object.assign(document, {
      documentElement: { classList: { add() {} } }, body: { hasAttribute: () => false, dataset: {} },
      getElementById: (id) => id === 'merqa-config' ? { textContent: JSON.stringify({ assets: { consent: '/assets/consent.js' } }) } : null,
      querySelector: (s) => s === 'merqa-consent' && consentMarkup ? {} : null, querySelectorAll: () => [],
    })
    const window = { MerqaConsent: state && { get: () => state, open() { calls.open++; document.dispatchEvent(new CustomEvent('merqa:consent-open')) } } }
    vm.runInNewContext(ui, { window, document, HTMLElement: class {}, customElements: { define() {} }, CustomEvent, WeakMap,
      __import: (url) => { imports.push(url); window.MerqaConsentPanel = { open() { calls.panel++ } }; return Promise.resolve({}) } })
    return { imports, document, calls }
  }
  assert.deepEqual(run({ mode: 'required', decided: false }).imports, ['/assets/consent.js'], 'an undecided visitor gets the banner')
  const decided = run({ mode: 'required', decided: true })
  assert.deepEqual(decided.imports, [], 'a returning visitor loads nothing until asked')
  const control = { closest: (s) => s === '[data-consent-open]' ? control : null }
  const click = new Event('click'); Object.defineProperty(click, 'target', { value: control }); decided.document.dispatchEvent(click)
  await new Promise(r => setImmediate(r))
  assert.equal(decided.calls.open, 1, 'the footer control asks the runtime to open the choices')
  assert.deepEqual(decided.imports, ['/assets/consent.js'])
  assert.equal(decided.calls.panel, 1, 'and the dialog opens once loaded')
  assert.deepEqual(run({ mode: 'required', decided: false }, false).imports, [], 'a market without the markup loads nothing')
  assert.deepEqual(run(undefined).imports, [], 'without the runtime (editor preview) nothing loads')
  // A market that does not ask: nothing loads until the shopper opens the privacy settings.
  const quiet = run({ mode: 'legacy', decided: false, analytics: true, marketing: true })
  assert.deepEqual(quiet.imports, [])
  const open = new Event('click'); Object.defineProperty(open, 'target', { value: control }); quiet.document.dispatchEvent(open)
  await new Promise(r => setImmediate(r))
  assert.deepEqual([quiet.imports, quiet.calls.panel], [['/assets/consent.js'], 1])
})
