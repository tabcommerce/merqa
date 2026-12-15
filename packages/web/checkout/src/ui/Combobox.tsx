// A searchable choice (ARIA combobox with a listbox), the account center's SearchSelect behaviour:
// type to filter, arrows and Enter to choose, Escape to go back. It stays a text input with
// autocomplete, so browser autofill works: a filled name or code resolves to its option. Only an
// option is ever the value; leaving the field with an unknown entry restores the last choice.
import { useEffect, useRef, useState } from 'preact/hooks'

import { filterOptions, optionMatch } from '../model'
import type { Option } from '../types'
import { Icon } from './icons'

type Props = {
  id: string
  label: string
  options: Option[]
  value: string
  onChange(value: string): void
  autocomplete?: string
  required?: boolean
  disabled?: boolean
  error?: string
  noMatches: string
  size?: string
}

export function Combobox({ id, label, options, value, onChange, autocomplete, required, disabled, error, noMatches, size }: Props) {
  const labelFor = (v: string) => options.find((o) => o.value === v)?.label ?? ''
  const [text, setText] = useState(labelFor(value))
  const [open, setOpen] = useState(false)
  const [query, setQuery] = useState('')
  const [active, setActive] = useState(-1)
  const input = useRef<HTMLInputElement>(null)
  const list = useRef<HTMLUListElement>(null)
  const listId = id + '-list'
  const shown = filterOptions(options, query)

  // A new value from outside (a redrawn address, a saved session) shows its name.
  useEffect(() => { if (document.activeElement !== input.current || !open) setText(labelFor(value)) }, [value, options])

  // Keep the highlighted row in view; only the list scrolls, never the page.
  useEffect(() => {
    const box = list.current, node = box?.querySelector<HTMLElement>(`[data-index="${active}"]`)
    if (!box || !node) return
    const top = node.offsetTop, bottom = top + node.offsetHeight
    if (top < box.scrollTop) box.scrollTop = top - 6
    else if (bottom > box.scrollTop + box.clientHeight) box.scrollTop = bottom - box.clientHeight + 6
  }, [active, open])

  const show = (q: string) => {
    setQuery(q)
    setOpen(true)
    const filtered = filterOptions(options, q)
    // Opening on the current choice centres it; a search starts at the first match.
    const at = q ? 0 : filtered.findIndex((o) => o.value === value)
    setActive(at)
    if (!q) requestAnimationFrame(() => {
      const box = list.current, node = box?.querySelector<HTMLElement>(`[data-index="${at}"]`)
      if (box && node) box.scrollTop = node.offsetTop - (box.clientHeight - node.offsetHeight) / 2
    })
  }
  const hide = () => { setOpen(false); setActive(-1) }
  const commit = (next: string) => {
    setText(labelFor(next))
    hide()
    if (next !== value) onChange(next)
  }

  return (
    <div class={'merqa-co-field merqa-co-combo' + (size || '')}>
      <input ref={input} id={id} class="merqa-co-input merqa-co-combo__input" type="text" role="combobox" aria-autocomplete="list" aria-expanded={open ? 'true' : 'false'}
        aria-controls={listId} aria-activedescendant={open && shown[active] ? `${listId}-${active}` : undefined} aria-describedby={id + '-error'}
        aria-invalid={error ? 'true' : undefined} spellcheck={false} autocapitalize="off" autocomplete={autocomplete} required={required} disabled={disabled}
        placeholder={label} value={text}
        onInput={(event) => {
          const typed = event.currentTarget.value
          setText(typed)
          // Autofill (no typing): take the filled name or code at once.
          const kind = (event as InputEvent).inputType
          if (!kind || kind === 'insertReplacementText') {
            const match = optionMatch(options, typed)
            if (match) return commit(match)
          }
          show(typed)
        }}
        onFocus={(event) => event.currentTarget.select()}
        onClick={(event) => { if (!open) { event.currentTarget.select(); show('') } }}
        onKeyDown={(event) => {
          if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
            event.preventDefault()
            if (!open) return show('')
            setActive((a) => Math.max(0, Math.min(shown.length - 1, a + (event.key === 'ArrowDown' ? 1 : -1))))
          } else if (event.key === 'Enter' && open) {
            event.preventDefault()
            const option = shown[active]
            if (option) commit(option.value)
          } else if (event.key === 'Escape' && open) {
            event.preventDefault()
            setText(labelFor(value))
            hide()
          }
        }}
        onBlur={(event) => {
          // Scrolling the list (its scrollbar takes focus) is not leaving the field.
          const to = event.relatedTarget as Node | null
          if (to && list.current?.contains(to)) { input.current?.focus(); return }
          // A typed name, or the only match left, is the choice; anything else restores the last one.
          const typed = optionMatch(options, text)
          const only = filterOptions(options, text)
          commit(typed || (text.trim() && only.length === 1 ? only[0]!.value : value))
        }}
      />
      <label for={id}>{label}</label>
      <button type="button" class="merqa-co-combo__toggle" tabIndex={-1} aria-hidden="true" disabled={disabled}
        onMouseDown={(event) => event.preventDefault()}
        onClick={() => { if (open) hide(); else { input.current?.focus(); show('') } }}>
        <Icon name="chevrons" />
      </button>
      {/* Not a tab stop (a scrollable box otherwise is one): the keyboard works from the field. */}
      <ul ref={list} id={listId} class="merqa-co-combo__list" role="listbox" aria-label={label} hidden={!open} tabIndex={-1}>
        {shown.length === 0 ? <li class="merqa-co-combo__empty" role="presentation">{noMatches}</li> : null}
        {open && shown.map((o, i) => (
          <li key={o.value} id={`${listId}-${i}`} role="option" data-index={i} aria-selected={o.value === value ? 'true' : 'false'}
            class={'merqa-co-combo__option' + (i === active ? ' is-active' : '')}
            onMouseDown={(event) => event.preventDefault()} onMouseMove={() => { if (active !== i) setActive(i) }} onClick={() => commit(o.value)}>
            <span>{o.label}</span><Icon name="check" small />
          </li>
        ))}
      </ul>
      <p id={id + '-error'} class="merqa-co-error" hidden={!error}>{error}</p>
    </div>
  )
}
