// @vitest-environment jsdom
// The country and state choice as the shopper uses it: with a mouse and keyboard, and on a touch screen. Layout (side,
// width, scrolling) needs a real browser and is not proved here.
import { readFileSync, readdirSync } from 'node:fs'
import { h, render } from 'preact'
import { act } from 'preact/test-utils'
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'

import { translator } from '../strings'
import { closeWord, searchWord } from './words'

const t = translator({ pickup_search: 'Search' }, 'en')
const COUNTRIES = [['AU', 'Australia'], ['AT', 'Austria'], ['CA', 'Canada'], ['CY', 'Cyprus'], ['DE', 'Germany'], ['JP', 'Japan'], ['NL', 'Netherlands'], ['GB', 'United Kingdom'], ['US', 'United States']].map(([value, label]) => ({ value: value!, label: label! }))
let touch = false
let host: HTMLElement
let changed: ReturnType<typeof vi.fn>
let submitted: ReturnType<typeof vi.fn>
let Combobox: typeof import('./Combobox').Combobox

beforeAll(() => {
  // jsdom has no modal dialogs: enough of one to open, close and say so.
  HTMLDialogElement.prototype.showModal = function () { this.open = true }
  HTMLDialogElement.prototype.close = function () { if (this.open) { this.open = false; this.dispatchEvent(new Event('close')) } }
})

beforeEach(async () => {
  changed = vi.fn()
  submitted = vi.fn((e: Event) => e.preventDefault())
  host = document.body.appendChild(document.createElement('form'))
  host.addEventListener('submit', submitted as unknown as EventListener)
})
afterEach(() => { act(() => render(null, host)); host.remove() })

const draw = (props: Record<string, unknown> = {}) => act(() => render(h(Combobox, { id: 'c', label: 'Country', options: COUNTRIES, value: 'DE', onChange: changed as (v: string) => void, t, ...props }), host))
const start = async (isTouch: boolean, props = {}) => {
  touch = isTouch
  window.matchMedia = ((media: string) => ({ media, matches: touch, addEventListener() {}, removeEventListener() {} })) as unknown as typeof window.matchMedia
  vi.resetModules()
  ;({ Combobox } = await import('./Combobox'))
  draw(props)
}
const $ = <E extends HTMLElement = HTMLElement>(s: string) => host.querySelector<E>(s)!
const field = () => $<HTMLInputElement>('#c')
const search = () => $<HTMLInputElement>('dialog input')
const rows = () => [...host.querySelectorAll('[role=option]')].map((e) => e.textContent)
const active = () => $('.is-active')?.textContent
const sheetOpen = () => $<HTMLDialogElement>('dialog').open
const type = (el: HTMLInputElement, text: string, inputType = 'insertText') => act(() => { el.value = text; el.dispatchEvent(new InputEvent('input', { bubbles: true, inputType, data: text })) })
const key = (el: Element, name: string, extra: KeyboardEventInit = {}) => {
  const event = new KeyboardEvent('keydown', { key: name, bubbles: true, cancelable: true, ...extra })
  act(() => { el.dispatchEvent(event) })
  return event
}
const click = (el: Element) => act(() => { (el as HTMLElement).click() })

describe('with a mouse and keyboard', () => {
  beforeEach(() => start(false))

  it('opens on the current choice and keeps it apart from the highlighted row', () => {
    act(() => field().focus())
    click(field())
    expect(field().getAttribute('aria-expanded')).toBe('true')
    expect(active()).toBe('Germany')
    key(field(), 'ArrowDown')
    expect(active()).toBe('Japan')
    expect($('[aria-selected=true]').textContent).toBe('Germany')
    expect($('#' + field().getAttribute('aria-activedescendant')).textContent).toBe('Japan')
  })

  it('takes the United States for "us" and Enter, without submitting the form', () => {
    act(() => field().focus())
    type(field(), 'us')
    expect(rows()).toEqual(['United States', 'Australia', 'Austria', 'Cyprus'])
    expect(key(field(), 'Enter').defaultPrevented).toBe(true)
    expect(changed.mock.calls).toEqual([['US']])
    expect(submitted).not.toHaveBeenCalled()
  })

  it.each([{ isComposing: true }, { keyCode: 229 }])('leaves an input method its own keys (%o)', (extra) => {
    act(() => field().focus())
    type(field(), 'ja', 'insertCompositionText')
    for (const name of ['Enter', 'ArrowDown', 'Escape']) expect(key(field(), name, extra).defaultPrevented).toBe(false)
    expect(changed).not.toHaveBeenCalled()
    expect(rows()).toEqual(['Japan'])
    key(field(), 'Enter')
    expect(changed).toHaveBeenCalledWith('JP')
  })

  it('says when nothing matches, and Enter then does nothing', () => {
    act(() => field().focus())
    type(field(), 'zzz')
    expect($('[role=status]').textContent).toBe('No matches')
    expect(key(field(), 'Enter').defaultPrevented).toBe(true)
    expect(changed).not.toHaveBeenCalled()
    act(() => field().blur())
    expect(field().value).toBe('Germany')
  })

  it('Escape gives the choice back', () => {
    act(() => field().focus())
    type(field(), 'can')
    key(field(), 'Escape')
    expect(field().value).toBe('Germany')
    expect(field().getAttribute('aria-expanded')).toBe('false')
  })

  it('keeps what is being typed while the page redraws around it', () => {
    act(() => field().focus())
    type(field(), 'can')
    draw({ options: COUNTRIES.map((o) => ({ ...o })) })
    expect(field().value).toBe('can')
    expect(rows()).toEqual(['Canada'])
  })

  it('closes when the field is disabled, and shows an error on the field', () => {
    act(() => field().focus())
    click(field())
    draw({ disabled: true, error: 'Choose one' })
    expect(field().getAttribute('aria-expanded')).toBe('false')
    expect(field().getAttribute('aria-invalid')).toBe('true')
    expect($('#' + field().getAttribute('aria-describedby')).textContent).toBe('Choose one')
  })
})

describe('on a touch screen', () => {
  beforeEach(() => start(true))

  it('opens a titled sheet on the list, with no keyboard and no selected text', () => {
    act(() => field().focus())
    click(field())
    expect(sheetOpen()).toBe(true)
    expect($('#' + $('dialog').getAttribute('aria-labelledby')).textContent).toBe('Country')
    expect(document.activeElement).toBe($('dialog [role=listbox]'))
    expect(field().inputMode).toBe('none')
    expect(field().selectionStart).toBe(field().selectionEnd)
    expect($('[aria-selected=true]').textContent).toBe('Germany')
  })

  it('closes by its button, beside the panel and by the browser, keeping the choice and returning focus', () => {
    const ways = [() => click($('.merqa-co-sheet__close')), () => click($('dialog')), () => act(() => $<HTMLDialogElement>('dialog').close())]
    for (const close of ways) {
      act(() => field().focus())
      click(field())
      expect(sheetOpen()).toBe(true)
      close()
      expect(sheetOpen()).toBe(false)
      expect(field().getAttribute('aria-expanded')).toBe('false')
    }
    click(field())
    click($('.merqa-co-sheet__close'))
    expect(document.activeElement).toBe(field())
    expect(changed).not.toHaveBeenCalled()
  })

  it('searches and chooses, and starts afresh the next time', () => {
    click(field())
    type(search(), 'cana')
    click($('[role=option]'))
    expect(changed.mock.calls).toEqual([['CA']])
    draw({ value: 'CA' })
    expect(field().value).toBe('Canada')
    click(field())
    expect(search().value).toBe('')
    expect(rows()).toHaveLength(COUNTRIES.length)
  })

  it('Enter in the search takes the best match and never submits', () => {
    click(field())
    type(search(), 'us')
    expect(key(search(), 'Enter', { isComposing: true }).defaultPrevented).toBe(false)
    expect(changed).not.toHaveBeenCalled()
    expect(key(search(), 'Enter').defaultPrevented).toBe(true)
    expect(changed).toHaveBeenCalledWith('US')
    expect(submitted).not.toHaveBeenCalled()
  })

  it('takes a real keyboard: arrows on the list, letters to the search', () => {
    click(field())
    key($('dialog [role=listbox]'), 'ArrowDown')
    expect(active()).toBe('Japan')
    key($('dialog [role=listbox]'), 'u')
    expect(document.activeElement).toBe(search())
  })

  it('leaves the search out of a short list', () => {
    draw({ options: COUNTRIES.slice(0, 5) })
    click(field())
    expect(search()).toBeNull()
    expect(rows()).toHaveLength(5)
  })

  it('never filters a short list by an invisible query from a physical keyboard', () => {
    draw({ options: COUNTRIES.slice(0, 5) })
    act(() => field().focus())
    type(field(), 'z')
    expect(sheetOpen()).toBe(true)
    expect(search()).toBeNull()
    expect(rows()).toHaveLength(5)
    expect(document.activeElement).toBe($('dialog [role=listbox]'))
  })
})

describe.each([['a mouse', false], ['touch', true]])('browser autofill with %s', (_, isTouch) => {
  const fill = (text: string) => act(() => { field().value = text; field().dispatchEvent(new Event('input', { bubbles: true })) })

  it('keeps the full country name when autofill repeats the current code', async () => {
    await start(isTouch)
    fill('DE')
    expect(field().value).toBe('Germany')
    expect(changed).not.toHaveBeenCalled()
  })

  it('takes a filled name or code without opening anything, and refuses what is no option', async () => {
    await start(isTouch)
    expect(field().autocomplete).toBe('')
    draw({ autocomplete: 'shipping country' })
    expect(field().getAttribute('autocomplete')).toBe('shipping country')
    expect(field().readOnly).toBe(false)
    fill('CA')
    fill('japan')
    expect(changed.mock.calls).toEqual([['CA'], ['JP']])
    fill('Atlantis')
    expect(field().value).toBe('Germany')
    expect(field().getAttribute('aria-expanded')).toBe('false')
  })
})

describe('words', () => {
  it('names Close and Search in every language of the default theme', () => {
    const dir = new URL('../../../../go/starter/theme/locales/', 'file://' + __filename)
    const files = readdirSync(dir).filter((f) => f.endsWith('.json') && !f.includes('schema'))
    expect(files).toHaveLength(16)
    for (const file of files) {
      const locale = file.replace(/(\.default)?\.json$/, '')
      const words = translator(JSON.parse(readFileSync(new URL(file, dir), 'utf8')).checkout, locale)
      if (locale === 'en') continue
      expect(closeWord(words, locale), locale).not.toBe('Close')
      expect(searchWord(words), locale).not.toBe('Search')
    }
  })
  it('lets a theme override Close, and reads English elsewhere', () => {
    expect(closeWord(translator({ close: 'Done' }), 'de')).toBe('Done')
    expect(closeWord(translator({}), 'sw-KE')).toBe('Close')
    expect(closeWord(translator({}), 'pt-BR')).toBe('Fechar')
    expect(searchWord(translator({}))).toBe('Search')
  })
})
