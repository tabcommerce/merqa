import * as PopoverPrimitive from '@radix-ui/react-popover'
import { Check, ChevronsUpDown, Search, X } from 'lucide-react'
import { useEffect, useId, useRef, useState, type KeyboardEvent, type ReactNode } from 'react'

import { cn } from './cn'
import { word } from './words'

export type SearchSelectOption = { value: string; label: string }

export type SearchSelectProps = {
  label: ReactNode
  options: SearchSelectOption[]
  value: string
  onChange: (value: string) => void
  /** Shown while no option is selected. */
  placeholder: string
  searchPlaceholder: string
  /** Shown when the search matches nothing. */
  emptyText: ReactNode
  error?: ReactNode
}

export function filterOptions(options: SearchSelectOption[], query: string) {
  const needle = query.trim().toLowerCase()
  return needle ? options.filter((option) => option.label.toLowerCase().includes(needle)) : options
}

/** A form field that searches its options, for lists too long to scroll (countries, states). */
export function SearchSelect({ emptyText, error, label, onChange, options, placeholder, searchPlaceholder, value }: SearchSelectProps) {
  const id = useId()
  const listId = `${id}-list`
  const [open, setOpen] = useState(false)
  const [query, setQuery] = useState('')
  const [active, setActive] = useState(0)
  const listRef = useRef<HTMLUListElement>(null)
  const searchRef = useRef<HTMLInputElement>(null)
  // Set when the list opens on the selected row: that first scroll centres it.
  const centre = useRef(false)

  const selected = options.find((option) => option.value === value)
  const visible = filterOptions(options, query)
  const search = (next: string) => { setQuery(next); setActive(0) }
  const openChange = (next: boolean) => {
    if (next) {
      const at = selected ? options.indexOf(selected) : -1
      setQuery('')
      centre.current = at >= 0
      setActive(Math.max(0, at))
    }
    setOpen(next)
  }
  const choose = (option: SearchSelectOption) => { onChange(option.value); setOpen(false) }

  useEffect(() => {
    if (!open) return
    let frame = 0
    // The popover's list mounts a frame or two after opening: wait for the row.
    const scroll = (tries: number) => {
      const list = listRef.current
      const option = list?.querySelector<HTMLElement>(`[data-index="${active}"]`)
      if (!list || !option) {
        if (tries > 0) frame = requestAnimationFrame(() => scroll(tries - 1))
        return
      }
      if (centre.current) {
        // Only the list scrolls, never the page or a dialog around it. Layout offsets, not rects:
        // the popover may still be animating its transform.
        let top = 0
        for (let el: HTMLElement | null = option; el && el !== list; el = el.offsetParent as HTMLElement | null) top += el.offsetTop
        list.scrollTop = top - (list.clientHeight - option.offsetHeight) / 2
        centre.current = false
      } else {
        option.scrollIntoView({ block: 'nearest' })
      }
    }
    scroll(5)
    return () => cancelAnimationFrame(frame)
  }, [active, open])

  const keyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.key === 'ArrowDown') setActive((i) => Math.max(0, Math.min(visible.length - 1, i + 1)))
    else if (event.key === 'ArrowUp') setActive((i) => Math.max(0, i - 1))
    else if (event.key === 'Enter') { if (visible[active]) choose(visible[active]) }
    else return
    event.preventDefault()
  }
  const shown = selected?.label ?? placeholder

  return (
    <div className="loom-SelectField">
      <label className="loom-Select__Label" htmlFor={id}>{label}</label>
      <PopoverPrimitive.Root onOpenChange={openChange} open={open}>
        <div className={cn('loom-Select', Boolean(error) && 'loom-Select--error')}>
          <PopoverPrimitive.Trigger asChild>
            <button aria-describedby={error ? `${id}-error` : undefined} aria-haspopup="listbox" aria-invalid={error ? true : undefined} className="loom-Select__Input" id={id} type="button">
              {shown}
            </button>
          </PopoverPrimitive.Trigger>
          <div aria-hidden="true" className="loom-Select__Content">
            <span className={cn('loom-Select__SelectedOption', !selected && 'loom-SearchSelect__Placeholder')}>{shown}</span>
            <span className="loom-Select__Icon"><ChevronsUpDown /></span>
          </div>
          <div className="loom-Select__Backdrop" />
        </div>
        <PopoverPrimitive.Portal>
          <PopoverPrimitive.Content
            align="start"
            className="loom-SearchSelect"
            collisionPadding={16}
            onEscapeKeyDown={(event) => { if (query) { event.preventDefault(); search('') } }}
            side="bottom"
            sideOffset={6}
          >
            <div className="loom-SearchSelect__Search">
              <span aria-hidden="true" className="loom-SearchSelect__SearchIcon"><Search /></span>
              <input
                ref={searchRef}
                aria-activedescendant={visible[active] ? `${listId}-${active}` : undefined}
                aria-autocomplete="list"
                aria-controls={listId}
                aria-expanded="true"
                aria-label={searchPlaceholder}
                autoComplete="off"
                autoFocus
                className="loom-SearchSelect__SearchInput"
                onChange={(event) => search(event.currentTarget.value)}
                onKeyDown={keyDown}
                placeholder={searchPlaceholder}
                role="combobox"
                type="text"
                value={query}
              />
              {query ? (
                <button type="button" aria-label={word('common.clearSearch')} className="loom-SearchSelect__Clear" onMouseDown={(event) => event.preventDefault()} onClick={() => { search(''); searchRef.current?.focus() }}><X /></button>
              ) : null}
            </div>
            {visible.length === 0 ? <div className="loom-SearchSelect__Empty">{emptyText}</div> : (
              <ul className="loom-SearchSelect__List" id={listId} ref={listRef} role="listbox">
                {visible.map((option, i) => (
                  <li
                    key={option.value}
                    aria-selected={option.value === value}
                    className={cn('loom-SearchSelect__Option', option.value === value && 'loom-SearchSelect__Option--selected', i === active && 'loom-SearchSelect__Option--active')}
                    data-index={i}
                    id={`${listId}-${i}`}
                    onMouseDown={(event) => event.preventDefault()}
                    onClick={() => choose(option)}
                    onMouseMove={() => setActive(i)}
                    role="option"
                  >
                    <span className="loom-SearchSelect__OptionLabel">{option.label}</span>
                    {option.value === value ? <span aria-hidden="true" className="loom-SearchSelect__Check"><Check /></span> : null}
                  </li>
                ))}
              </ul>
            )}
          </PopoverPrimitive.Content>
        </PopoverPrimitive.Portal>
      </PopoverPrimitive.Root>
      {error ? <div className="loom-Select__Error" id={`${id}-error`}>{error}</div> : null}
    </div>
  )
}
