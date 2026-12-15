import { useEffect, useId, useLayoutEffect, useReducer, useRef, useState, type ChangeEvent, type ClipboardEvent, type CSSProperties, type KeyboardEvent, type MouseEvent, type ReactNode } from 'react'

import { cn } from './cn'
import { useSlidingIndicator } from './sliding-indicator'

const LENGTH = 6

/** The digits of a typed or pasted code: spaces, dashes and letters go. */
export const digits = (raw: string) => raw.replace(/[^0-9]/g, '')

/**
 * The 6-digit code an email brought. One real input lies invisibly over the
 * cells, so one-time-code autofill, paste menus, password managers and screen
 * readers all see an ordinary text field; the cells draw its value. The
 * selection stays on the active cell: a filled one is selected, so typing
 * replaces it and moves on, and an empty one holds a collapsed caret.
 */
export function OtpInput({ autoFocus, disabled = false, error, label, name, onChange, onComplete, value: raw }: {
  autoFocus?: boolean
  disabled?: boolean
  /** Rings the cells red, shakes them once, and is announced under them. */
  error?: ReactNode
  /** The field's accessible name. */
  label: ReactNode
  name?: string
  onChange: (value: string) => void
  /** Called each time the last cell is filled, with the whole code. */
  onComplete: (code: string) => void
  value: string
}) {
  const id = useId()
  const messageId = `${id}-message`
  const value = digits(raw).slice(0, LENGTH)
  const failed = Boolean(error)
  const [focused, setFocused] = useState(false)
  const [activeState, setActive] = useState(0)
  // Never past the first empty cell, so the code stays one unbroken string.
  const active = Math.min(activeState, value.length, LENGTH - 1)
  // Bumped when the selection must be applied again without anything else changing (a rejected key).
  const [selectionTick, bumpSelection] = useReducer((n: number) => n + 1, 0)
  const inputRef = useRef<HTMLInputElement>(null)
  const cellsRef = useRef<HTMLDivElement>(null)
  const ringRef = useRef<HTMLSpanElement>(null)
  useSlidingIndicator(cellsRef, ringRef, '.loom-OtpInput__Cell', active, String(LENGTH))

  useLayoutEffect(() => {
    const input = inputRef.current
    if (!input || document.activeElement !== input) return
    if (active < value.length) input.setSelectionRange(active, active + 1)
    else input.setSelectionRange(value.length, value.length)
  }, [active, value, focused, selectionTick])

  // Each new error shakes the cells once; the attribute comes off when the animation ends.
  const [shaking, setShaking] = useState(false)
  const wasFailed = useRef(failed)
  useEffect(() => {
    if (failed && !wasFailed.current) setShaking(true)
    wasFailed.current = failed
  }, [failed])

  const moveTo = (cell: number) => { setActive(Math.max(0, Math.min(cell, LENGTH - 1))); bumpSelection() }
  const commit = (next: string, caret: number) => {
    if (next !== value) {
      onChange(next)
      if (next.length === LENGTH) onComplete(next)
    }
    moveTo(caret)
  }
  const change = (event: ChangeEvent<HTMLInputElement>) => {
    const typed = event.target.value
    const next = digits(typed).slice(0, LENGTH)
    // A rejected character: React puts the old value back; the selection goes back with it.
    if (next === value) { bumpSelection(); return }
    // Where the browser left the caret, less whatever was stripped before it.
    commit(next, Math.min(digits(typed.slice(0, event.target.selectionStart ?? typed.length)).length, next.length))
  }
  // A whole pasted code replaces the field wherever the caret was; a partial one fills from the active cell.
  const paste = (event: ClipboardEvent<HTMLInputElement>) => {
    const pasted = digits(event.clipboardData.getData('text'))
    event.preventDefault()
    if (!pasted) return
    const next = (pasted.length >= LENGTH ? pasted : value.slice(0, active) + pasted).slice(0, LENGTH)
    commit(next, next.length)
  }
  const keyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    const last = Math.min(value.length, LENGTH - 1)
    const target = ({ ArrowLeft: active - 1, ArrowRight: Math.min(last, active + 1), Home: 0, ArrowUp: 0, End: last, ArrowDown: last } as Record<string, number>)[event.key]
    if (target === undefined) return
    event.preventDefault()
    moveTo(target)
  }
  // The input covers the cells: the one under the pointer becomes active.
  const click = (event: MouseEvent<HTMLInputElement>) => {
    const cells = [...(cellsRef.current?.querySelectorAll<HTMLElement>('.loom-OtpInput__Cell') ?? [])]
    const at = cells.findIndex((cell) => event.clientX < cell.getBoundingClientRect().right)
    moveTo(at < 0 ? cells.length - 1 : at)
  }

  return (
    <div className={cn('loom-OtpInput', disabled && 'loom-OtpInput--disabled')} data-status={failed ? 'error' : 'idle'}>
      <label className="loom-OtpInput__Label loom-OtpInput__Label--hidden" htmlFor={id}>{label}</label>
      <div className="loom-OtpInput__Field">
        <div
          className="loom-OtpInput__Cells"
          data-focused={focused && !disabled ? '' : undefined}
          data-shake={shaking ? '' : undefined}
          onAnimationEnd={(event) => { if (event.target === event.currentTarget) setShaking(false) }}
          ref={cellsRef}
        >
          {Array.from({ length: LENGTH }, (_, i) => (
            <span
              aria-hidden="true"
              className="loom-OtpInput__Cell"
              data-active={focused && !disabled && i === active ? '' : undefined}
              data-filled={value[i] ? '' : undefined}
              key={i}
              style={{ '--loom-otp-index': i } as CSSProperties}
            >
              {value[i] ? <span className="loom-OtpInput__Char" key={value[i]}>{value[i]}</span> : null}
            </span>
          ))}
          <span aria-hidden="true" className="loom-OtpInput__Ring" ref={ringRef}>
            {value.length <= active ? <span className="loom-OtpInput__Caret" /> : null}
          </span>
          <input
            aria-describedby={error ? messageId : undefined}
            aria-invalid={failed || undefined}
            autoCapitalize="off"
            autoComplete="one-time-code"
            autoCorrect="off"
            autoFocus={autoFocus}
            className="loom-OtpInput__Input"
            disabled={disabled}
            id={id}
            inputMode="numeric"
            name={name}
            onBlur={() => setFocused(false)}
            onChange={change}
            onClick={click}
            onFocus={() => { setFocused(true); setActive(value.length) }}
            onKeyDown={keyDown}
            onPaste={paste}
            pattern="[0-9]*"
            ref={inputRef}
            spellCheck={false}
            type="text"
            value={value}
          />
        </div>
      </div>
      {/* Always mounted, so the first error is announced. */}
      <div aria-live="polite" className="loom-OtpInput__Message" id={messageId}>
        {error ? <span className="loom-OtpInput__MessageText loom-OtpInput__MessageText--error" key="error">{error}</span> : null}
      </div>
    </div>
  )
}
