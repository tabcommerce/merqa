// A searchable choice, drawn for the device in hand.
// With a mouse it is an ARIA combobox: type to filter, arrows and Enter to choose, Escape to go back, the list opening
// on the side of the field that has room. On a touch screen the field opens a sheet from the bottom edge instead: a
// fixed title, close button and search over a list that scrolls by itself, with the keyboard up only once the shopper
// taps the search. Either way the field stays a text input with autocomplete, so browser autofill works: a filled name
// or code resolves to its option. Only an option is ever the value; leaving the field with an unknown entry restores
// the last choice.
import { useEffect, useLayoutEffect, useRef, useState } from 'preact/hooks'

import { filterOptions, optionMatch } from '../model'
import type { T } from '../strings'
import type { Option } from '../types'
import { Icon } from './icons'
import { useQuery } from './query'
import { closeWord, searchWord } from './words'

type Props = {
  id: string
  label: string
  options: Option[]
  value: string
  onChange(value: string): void
  t: T
  autocomplete?: string
  required?: boolean
  disabled?: boolean
  error?: string
  size?: string
}

const touchQuery = typeof window !== 'undefined' ? window.matchMedia('(hover: none) and (pointer: coarse)') : null
/** A shorter list is read faster than it is searched. */
const SEARCH_FROM = 9
/** The desktop list: its tallest, its narrowest, the space it keeps from the window's edge, and a row. */
const TALL = 328, WIDE = 260, EDGE = 14, ROW = 40

/** A key that belongs to an input method (choosing Chinese, Japanese or Korean candidates), not to the list. Safari reports it only as 229. */
const composing = (event: KeyboardEvent) => event.isComposing || event.keyCode === 229

/** Lucide's x and search, kept here: icons.tsx is also in the receipt, which has no sheet. */
const SheetIcon = ({ d }: { d: string }) => (
  <svg viewBox="0 0 24 24" class="merqa-co-icon" aria-hidden="true" focusable="false" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d={d} /></svg>
)

export function Combobox({ id, label, options, value, onChange, t, autocomplete, required, disabled, error, size }: Props) {
  const labelFor = (v: string) => options.find((o) => o.value === v)?.label ?? ''
  const [text, setText] = useState(labelFor(value))
  const [open, setOpen] = useState(false)
  const [query, setQuery] = useState('')
  const [active, setActive] = useState(-1)
  const [place, setPlace] = useState({ up: false, end: false, max: TALL })
  const sheet = useQuery(touchQuery).value
  const input = useRef<HTMLInputElement>(null)
  const pop = useRef<HTMLDivElement>(null)
  const dialog = useRef<HTMLDialogElement>(null)
  const search = useRef<HTMLInputElement>(null)
  const list = useRef<HTMLUListElement>(null)
  const listId = id + '-list'
  const shown = filterOptions(options, query)

  // A new value from outside (a redrawn address, a saved session) shows its name. At once, and only when it is new: a late or repeated one would overwrite what the shopper is typing.
  const chosen = labelFor(value)
  useLayoutEffect(() => { if (document.activeElement !== input.current || !open) setText(chosen) }, [value, chosen])
  // A list must not outlive its field's turn: placing the order disables it, plugging in a mouse changes its kind.
  useEffect(() => { if (open) hide() }, [disabled, sheet])

  // The sheet is modal: the browser keeps focus and touches inside it. Opening focuses the list, never the search, so no keyboard comes up unasked.
  useLayoutEffect(() => {
    const box = dialog.current
    if (!box) return
    if (open && !box.open) {
      box.showModal()
      ;(query ? search : list).current?.focus({ preventScroll: true })
    } else if (!open && box.open) {
      search.current?.blur() // the on-screen keyboard goes with the sheet, before the field takes focus
      box.close()
      input.current?.focus({ preventScroll: true })
    }
  }, [open])

  // The sheet covers what the on-screen keyboard leaves visible.
  useEffect(() => {
    const view = window.visualViewport
    if (!open || !sheet || !view) return
    const fit = () => {
      const zoomed = view.scale > 1.01
      dialog.current?.style.setProperty('--co-view-top', zoomed ? '0px' : view.offsetTop + 'px')
      dialog.current?.style.setProperty('--co-view-height', zoomed ? '100%' : view.height + 'px')
    }
    fit()
    view.addEventListener('resize', fit)
    view.addEventListener('scroll', fit)
    return () => { view.removeEventListener('resize', fit); view.removeEventListener('scroll', fit) }
  }, [open, sheet])

  // The desktop list opens below when it fits there, else on the roomier side, and lines up with the form's far edge when a narrow field would push it out.
  // It is measured for the whole list, so filtering never makes it jump sides.
  useLayoutEffect(() => {
    if (!open || sheet) return
    const fit = () => {
      const field = input.current!.getBoundingClientRect()
      const form = (pop.current!.closest('.merqa-co-fields') ?? document.documentElement).getBoundingClientRect()
      const below = window.innerHeight - field.bottom - EDGE, above = field.top - EDGE
      const up = below < Math.min(TALL, options.length * ROW + 10) && above > below
      const width = Math.max(field.width, WIDE)
      const end = getComputedStyle(input.current!).direction === 'rtl' ? field.right - width < form.left - 1 : field.left + width > form.right + 1
      const max = Math.min(TALL, Math.max(ROW * 2, up ? above : below))
      setPlace((p) => (p.up === up && p.end === end && p.max === max ? p : { up, end, max }))
    }
    fit()
    window.addEventListener('resize', fit)
    window.addEventListener('scroll', fit, { passive: true })
    return () => { window.removeEventListener('resize', fit); window.removeEventListener('scroll', fit) }
  }, [open, sheet, options.length])

  // Opening centres the current choice; after that the highlighted row stays in view. Only the list scrolls, never the page.
  const opened = useRef(false)
  useLayoutEffect(() => {
    const box = list.current, node = box?.querySelector<HTMLElement>(`[data-index="${active}"]`)
    const first = open && !opened.current
    opened.current = open
    if (!open || !box) return
    if (!node) { box.scrollTop = 0; return }
    const top = node.offsetTop, bottom = top + node.offsetHeight
    if (first) box.scrollTop = top - (box.clientHeight - node.offsetHeight) / 2
    else if (top < box.scrollTop) box.scrollTop = top - 6
    else if (bottom > box.scrollTop + box.clientHeight) box.scrollTop = bottom - box.clientHeight + 6
  }, [active, open, query, place])

  const show = (q: string) => {
    if (disabled) return
    setQuery(q)
    setOpen(true)
    // A search starts at its best match, an open list at the current choice.
    setActive(q.trim() ? 0 : options.findIndex((o) => o.value === value))
  }
  const hide = () => { setOpen(false); setActive(-1) }
  /** Autofill can replace the displayed name with the same code without triggering a re-render. */
  const restore = (choice = value) => {
    const name = labelFor(choice)
    setText(name)
    if (input.current && input.current.value !== name) input.current.value = name
  }
  const commit = (next: string) => {
    restore(next)
    hide()
    if (next !== value) onChange(next)
  }

  /** The open list's keys, from the field, the sheet's search or the sheet's list. */
  const listKeys = (event: KeyboardEvent) => {
    if (composing(event)) return
    const inList = event.currentTarget === list.current
    const last = shown.length - 1
    const to = event.key === 'ArrowDown' ? Math.min(last, active + 1) : event.key === 'ArrowUp' ? Math.max(0, active - 1)
      : inList && event.key === 'Home' ? 0 : inList && event.key === 'End' ? last : null
    if (to !== null) {
      event.preventDefault()
      setActive(to)
    } else if (event.key === 'Enter' || (inList && event.key === ' ')) {
      event.preventDefault() // never the form's own submit
      const option = shown[active]
      if (option) commit(option.value)
    } else if (inList && event.key.length === 1 && !event.ctrlKey && !event.metaKey && !event.altKey) {
      search.current?.focus() // a real keyboard: the letter lands in the search
    }
  }

  const rows = (
    <>
      <ul ref={list} id={listId} class="merqa-co-combo__list" role="listbox" aria-label={label} hidden={!shown.length} tabIndex={sheet ? 0 : -1}
        aria-activedescendant={sheet && shown[active] ? `${listId}-${active}` : undefined} onKeyDown={sheet ? listKeys : undefined}>
        {open && shown.map((o, i) => (
          <li key={o.value} id={`${listId}-${i}`} role="option" data-index={i} aria-selected={o.value === value ? 'true' : 'false'}
            class={'merqa-co-combo__option' + (i === active ? ' is-active' : '')}
            onMouseDown={(event) => event.preventDefault()} onMouseMove={() => { if (active !== i) setActive(i) }} onClick={() => commit(o.value)}>
            <bdi>{o.label}</bdi><Icon name="check" small />
          </li>
        ))}
      </ul>
      <p class="merqa-co-combo__empty" role="status" onMouseDown={(event) => event.preventDefault()}>{open && !shown.length ? t('no_matches') : ''}</p>
    </>
  )

  return (
    <div class={'merqa-co-field merqa-co-combo' + (open ? ' is-open' : '') + (size || '')}>
      <input ref={input} id={id} class="merqa-co-input merqa-co-combo__input" type="text" role="combobox" aria-expanded={open ? 'true' : 'false'}
        aria-autocomplete={sheet ? 'none' : 'list'} aria-haspopup={sheet ? 'dialog' : 'listbox'} inputMode={sheet ? 'none' : undefined}
        aria-controls={sheet ? id + '-sheet' : listId} aria-activedescendant={!sheet && open && shown[active] ? `${listId}-${active}` : undefined} aria-describedby={id + '-error'}
        aria-invalid={error ? 'true' : undefined} spellcheck={false} autocapitalize="off" autocomplete={autocomplete} required={required} disabled={disabled}
        placeholder={label} value={text}
        onInput={(event) => {
          const typed = event.currentTarget.value
          // Autofill (no typing): take the filled name or code at once, and nothing else.
          const kind = (event as InputEvent).inputType
          if (!kind || kind === 'insertReplacementText') {
            const match = optionMatch(options, typed)
            if (match) return commit(match)
            if (document.activeElement !== input.current) return restore()
          }
          // A real keyboard on a touch screen: what it types goes to the sheet's search.
          if (sheet) { restore(); return show(search.current ? (event as InputEvent).data ?? '' : '') }
          setText(typed)
          show(typed)
        }}
        onFocus={(event) => { if (!sheet) event.currentTarget.select() }}
        onClick={(event) => { if (!open) { if (!sheet) event.currentTarget.select(); show('') } }}
        onKeyDown={(event) => {
          if (composing(event)) return
          if (!open) {
            if (event.key === 'ArrowDown' || event.key === 'ArrowUp' || (sheet && (event.key === 'Enter' || event.key === ' '))) { event.preventDefault(); show('') }
          } else if (event.key === 'Escape') {
            event.preventDefault()
            restore()
            hide()
          } else listKeys(event)
        }}
        onBlur={(event) => {
          if (sheet) return
          // Scrolling the list (its scrollbar takes focus) is not leaving the field.
          const to = event.relatedTarget as Node | null
          if (to && pop.current?.contains(to)) { input.current?.focus(); return }
          if (text === labelFor(value)) return hide()
          // A typed name, or the only match left, is the choice; anything else restores the last one.
          const typed = optionMatch(options, text)
          const only = filterOptions(options, text)
          commit(typed || (text.trim() && only.length === 1 ? only[0]!.value : value))
        }}
      />
      <label for={id}>{label}</label>
      <button type="button" class="merqa-co-combo__toggle" tabIndex={-1} aria-hidden="true" disabled={disabled}
        onMouseDown={(event) => event.preventDefault()}
        onClick={() => { if (open) { restore(); hide() } else { input.current?.focus(); show('') } }}>
        <Icon name="chevron" />
      </button>
      {sheet ? (
        // Nothing inside is the form's: the search has no name, and its keys and events stay here. A tap beside the panel lands on the dialog itself.
        <dialog ref={dialog} id={id + '-sheet'} class="merqa-co-sheet" aria-labelledby={id + '-title'} onClose={hide}
          onClick={(event) => { if (event.target === event.currentTarget) hide() }}>
          <div class={'merqa-co-sheet__panel' + (options.length < SEARCH_FROM ? ' merqa-co-sheet__panel--short' : '')}>
            <div class="merqa-co-sheet__head">
              <h2 id={id + '-title'} class="merqa-co-card__title">{label}</h2>
              <button type="button" class="merqa-co-sheet__close" aria-label={closeWord(t, document.documentElement.lang)} onClick={hide}><SheetIcon d="M18 6 6 18M6 6l12 12" /></button>
            </div>
            {options.length < SEARCH_FROM ? null : (
              <div class="merqa-co-sheet__search">
                <SheetIcon d="m21 21-4.3-4.3M19 11a8 8 0 1 1-16 0 8 8 0 0 1 16 0" />
                <input ref={search} class="merqa-co-input" type="text" role="combobox" aria-expanded="true" aria-autocomplete="list" aria-controls={listId}
                  aria-activedescendant={shown[active] ? `${listId}-${active}` : undefined} aria-label={searchWord(t)} placeholder={searchWord(t)}
                  autocomplete="off" autocapitalize="off" spellcheck={false} enterkeyhint="done" value={query}
                  onInput={(event) => show(event.currentTarget.value)} onKeyDown={listKeys} />
              </div>
            )}
            {rows}
          </div>
        </dialog>
      ) : (
        <div ref={pop} class={'merqa-co-combo__pop' + (place.up ? ' is-up' : '') + (place.end ? ' is-end' : '')} hidden={!open} style={{ maxHeight: place.max + 'px' }}>{rows}</div>
      )}
      <p id={id + '-error'} class="merqa-co-error" hidden={!error}>{error}</p>
    </div>
  )
}
