import * as PopoverPrimitive from '@radix-ui/react-popover'
import { CalendarDays, ChevronDown, ChevronLeft, ChevronRight } from 'lucide-react'
import { useId, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from 'react'

import { cn } from './cn'
import { word } from './words'

/**
 * A calendar day as YYYY-MM-DD. It has no time and no zone, so no browser zone can move it to the day before or after:
 * the page says in which zone the day counts. All arithmetic below runs in UTC for the same reason.
 */
export type Day = string

const PATTERN = /^(\d{4})-(\d{2})-(\d{2})$/

function toUTC(day: Day): Date | null {
  const m = PATTERN.exec(day)
  if (!m) return null
  const at = new Date(Date.UTC(Number(m[1]), Number(m[2]) - 1, Number(m[3])))
  return at.toISOString().slice(0, 10) === day ? at : null
}

const fromUTC = (at: Date): Day => at.toISOString().slice(0, 10)

/** isDay is whether text is a real calendar day as YYYY-MM-DD. */
export function isDay(text: string): boolean {
  return toUTC(text) !== null
}

export function addDays(day: Day, count: number): Day {
  const at = toUTC(day)
  if (!at) return day
  at.setUTCDate(at.getUTCDate() + count)
  return fromUTC(at)
}

/** addMonths keeps the day of the month, or the month's last day when it is shorter (31 January + 1 month is 28 or 29 February). */
export function addMonths(day: Day, count: number): Day {
  const at = toUTC(day)
  if (!at) return day
  const first = new Date(Date.UTC(at.getUTCFullYear(), at.getUTCMonth() + count, 1))
  const last = new Date(Date.UTC(first.getUTCFullYear(), first.getUTCMonth() + 1, 0)).getUTCDate()
  first.setUTCDate(Math.min(at.getUTCDate(), last))
  return fromUTC(first)
}

export function clampDay(day: Day, min?: Day, max?: Day): Day {
  if (min && day < min) return min
  if (max && day > max) return max
  return day
}

/** weekStart is the first day of the week in the locale's region: 0 for Sunday to 6 for Saturday. */
export function weekStart(locale: string): number {
  try {
    const l = new Intl.Locale(locale) as Intl.Locale & { getWeekInfo?: () => { firstDay: number }; weekInfo?: { firstDay: number } }
    const first = (l.getWeekInfo?.() ?? l.weekInfo)?.firstDay
    if (first) return first % 7
    // Engines without week data: the regions that start on Sunday or Saturday, else Monday (ISO 8601).
    const region = l.maximize().region ?? ''
    if (['US', 'CA', 'MX', 'BR', 'JP', 'KR', 'TW', 'HK', 'IL', 'PH', 'IN', 'ZA', 'AU'].includes(region)) return 0
    if (['EG', 'SA', 'AE', 'QA', 'KW', 'BH', 'OM', 'JO', 'DZ', 'IQ', 'SY', 'LY', 'SD'].includes(region)) return 6
  } catch { /* an unknown locale starts on Monday */ }
  return 1
}

/** monthWeeks is a month as rows of seven: each day of the month in its weekday column, null before and after. */
export function monthWeeks(year: number, month: number, firstDay: number): (Day | null)[][] {
  const start = new Date(Date.UTC(year, month, 1))
  const lead = (start.getUTCDay() - firstDay + 7) % 7
  const length = new Date(Date.UTC(year, month + 1, 0)).getUTCDate()
  const cells: (Day | null)[] = Array.from({ length: lead }, () => null)
  for (let d = 1; d <= length; d++) cells.push(fromUTC(new Date(Date.UTC(year, month, d))))
  while (cells.length % 7) cells.push(null)
  const weeks: (Day | null)[][] = []
  for (let i = 0; i < cells.length; i += 7) weeks.push(cells.slice(i, i + 7))
  return weeks
}

function format(locale: string, options: Intl.DateTimeFormatOptions, at: Date): string {
  try {
    return new Intl.DateTimeFormat(locale, { ...options, timeZone: 'UTC' }).format(at)
  } catch {
    return new Intl.DateTimeFormat('en', { ...options, timeZone: 'UTC' }).format(at)
  }
}

/** formatDay writes a day in the locale (weekday, day, month, year), in UTC so the day never shifts. */
export function formatDay(day: Day, locale: string, style: 'medium' | 'full' = 'medium'): string {
  const at = toUTC(day)
  if (!at) return day
  return format(locale, style === 'full' ? { dateStyle: 'full' } : { weekday: 'short', year: 'numeric', month: 'short', day: 'numeric' }, at)
}

type CalendarProps = {
  value: Day
  onChange: (day: Day) => void
  /** The earliest and latest days the customer may pick, inclusive. */
  min?: Day
  max?: Day
  /** Today in the zone the days count in, marked on the calendar. */
  today?: Day
  locale: string
}

/**
 * DatePicker is a month calendar: the arrow keys move by day and week (mirrored right to left), Home and End go to
 * the week's ends, Page Up and Page Down by month (with Shift, by year), and Enter or Space picks the day.
 * Days before min or after max cannot be picked or reached.
 */
export function DatePicker({ value, onChange, min, max, today, locale }: CalendarProps) {
  const start = clampDay(isDay(value) ? value : today && isDay(today) ? today : min ?? fromUTC(new Date()), min, max)
  const [active, setActive] = useState(start)
  const moved = useRef(false)
  const grid = useRef<HTMLTableElement>(null)
  const titleId = useId()
  const firstDay = useMemo(() => weekStart(locale), [locale])
  const at = toUTC(active)!
  const year = at.getUTCFullYear()
  const month = at.getUTCMonth()
  const weeks = useMemo(() => monthWeeks(year, month, firstDay), [year, month, firstDay])
  const weekdays = useMemo(() => Array.from({ length: 7 }, (_, i) => {
    // 1 January 2023 was a Sunday.
    const d = new Date(Date.UTC(2023, 0, 1 + ((firstDay + i) % 7)))
    const short = format(locale, { weekday: 'short' }, d)
    return { long: format(locale, { weekday: 'long' }, d), short: short.length > 4 ? format(locale, { weekday: 'narrow' }, d) : short }
  }), [locale, firstDay])
  const title = format(locale, { month: 'long', year: 'numeric' }, at)
  const dayNumber = useMemo(() => {
    try { return new Intl.DateTimeFormat(locale, { day: 'numeric', timeZone: 'UTC' }) } catch { return new Intl.DateTimeFormat('en', { day: 'numeric', timeZone: 'UTC' }) }
  }, [locale])
  const firstOfMonth = fromUTC(new Date(Date.UTC(year, month, 1)))
  const lastOfMonth = fromUTC(new Date(Date.UTC(year, month + 1, 0)))

  // A key moved the active day: focus follows it, also into the next or previous month.
  useLayoutEffect(() => {
    if (!moved.current) return
    moved.current = false
    grid.current?.querySelector<HTMLButtonElement>(`[data-day="${active}"]`)?.focus()
  }, [active])

  const go = (day: Day, focus: boolean) => {
    const next = clampDay(day, min, max)
    if (next === active) return
    moved.current = focus
    setActive(next)
  }
  const keys = (event: KeyboardEvent<HTMLTableElement>) => {
    const rtl = getComputedStyle(event.currentTarget).direction === 'rtl'
    const column = (toUTC(active)!.getUTCDay() - firstDay + 7) % 7
    const moves: Record<string, () => Day> = {
      ArrowLeft: () => addDays(active, rtl ? 1 : -1),
      ArrowRight: () => addDays(active, rtl ? -1 : 1),
      ArrowUp: () => addDays(active, -7),
      ArrowDown: () => addDays(active, 7),
      Home: () => addDays(active, -column),
      End: () => addDays(active, 6 - column),
      PageUp: () => addMonths(active, event.shiftKey ? -12 : -1),
      PageDown: () => addMonths(active, event.shiftKey ? 12 : 1),
    }
    const move = moves[event.key]
    if (!move) return
    event.preventDefault()
    go(move(), true)
  }

  return (
    <div className="loom-DatePicker">
      <div className="loom-DatePicker__Header">
        <button type="button" className="loom-DatePicker__Nav" aria-label={word('datePicker.previousMonth')}
          disabled={Boolean(min && firstOfMonth <= min)} onClick={() => go(addMonths(active, -1), false)}>
          <ChevronLeft size={18} aria-hidden="true" />
        </button>
        <div id={titleId} className="loom-DatePicker__Title" aria-live="polite">{title}</div>
        <button type="button" className="loom-DatePicker__Nav" aria-label={word('datePicker.nextMonth')}
          disabled={Boolean(max && lastOfMonth >= max)} onClick={() => go(addMonths(active, 1), false)}>
          <ChevronRight size={18} aria-hidden="true" />
        </button>
      </div>
      <table ref={grid} role="grid" className="loom-DatePicker__Month" aria-labelledby={titleId} onKeyDown={keys}>
        <thead>
          <tr>
            {weekdays.map((w) => <th key={w.long} scope="col" abbr={w.long} className="loom-DatePicker__Weekday">{w.short}</th>)}
          </tr>
        </thead>
        <tbody>
          {weeks.map((week, i) => (
            <tr key={i}>
              {week.map((day, j) => {
                if (!day) return <td key={j} className="loom-DatePicker__Cell" />
                const outside = Boolean((min && day < min) || (max && day > max))
                const selected = day === value
                return (
                  <td key={day} className="loom-DatePicker__Cell" aria-selected={selected}>
                    <button type="button" data-day={day} tabIndex={day === active ? 0 : -1} disabled={outside}
                      aria-label={formatDay(day, locale, 'full')} aria-current={day === today ? 'date' : undefined}
                      className={cn('loom-DatePicker__Day', selected && 'loom-DatePicker__Day--selected', day === today && 'loom-DatePicker__Day--today')}
                      onClick={() => { setActive(day); onChange(day) }} onFocus={() => { if (day !== active) setActive(day) }}>
                      {dayNumber.format(toUTC(day)!)}
                    </button>
                  </td>
                )
              })}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

/**
 * DateField is a labelled field that shows the chosen day in the locale and opens the calendar under it. It replaces
 * the browser's date input, whose look and language follow the browser rather than the store.
 */
export function DateField({ label, helpText, placeholder, value, onChange, min, max, today, locale }: CalendarProps & {
  label: string; helpText?: ReactNode; placeholder: string
}) {
  const [open, setOpen] = useState(false)
  const id = useId()
  const content = useRef<HTMLDivElement>(null)
  const shown = isDay(value) ? formatDay(value, locale) : ''
  return (
    <div className="loom-InputField">
      <span className="loom-Input__Label" id={`${id}-label`}>{label}</span>
      <PopoverPrimitive.Root open={open} onOpenChange={setOpen}>
        <PopoverPrimitive.Trigger asChild>
          <button type="button" className="loom-DateField" aria-labelledby={`${id}-label ${id}-value`}
            aria-describedby={helpText ? `${id}-help` : undefined}>
            <CalendarDays className="loom-DateField__Icon" size={18} aria-hidden="true" />
            <span id={`${id}-value`} className={cn('loom-DateField__Value', !shown && 'loom-DateField__Value--empty')}>{shown || placeholder}</span>
            <ChevronDown className="loom-DateField__Icon" size={16} aria-hidden="true" />
          </button>
        </PopoverPrimitive.Trigger>
        <PopoverPrimitive.Portal>
          <PopoverPrimitive.Content ref={content} className="loom-Popover__Content loom-DateField__Popover" side="bottom" align="start"
            sideOffset={6} collisionPadding={8} aria-label={label}
            // Open on the chosen day, not on the month buttons, so the arrow keys work at once.
            onOpenAutoFocus={(event) => {
              event.preventDefault()
              content.current?.querySelector<HTMLElement>('[data-day][tabindex="0"]')?.focus()
            }}>
            <DatePicker value={value} min={min} max={max} today={today} locale={locale}
              onChange={(day) => { onChange(day); setOpen(false) }} />
          </PopoverPrimitive.Content>
        </PopoverPrimitive.Portal>
      </PopoverPrimitive.Root>
      {helpText ? <div className="loom-Input__HelpText" id={`${id}-help`}>{helpText}</div> : null}
    </div>
  )
}
