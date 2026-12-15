const CALENDAR_DATE = /^(\d{4})-(\d{2})-(\d{2})$/
const HAS_ZONE = /[zZ]|[+-]\d\d:?\d\d$/
const UTC_OFFSET = /^UTC([+-])(\d{1,2})(?::?(\d{2})|\.(\d+))?$/i
const ISO_OFFSET = /^([+-])(\d{2}):?(\d{2})$/

export type CalendarDate = { year: number; month: number; day: number }

export type TimeZoneDiff = {
  storeTime: string
  storeZone: string
  viewerTime: string
  viewerZone: string
}

/** The BCP 47 locale tag used for Intl formatting (English defaults to US conventions). */
export function intlLocale(locale: string): string {
  return locale === 'en' ? 'en-US' : locale
}

function parseCalendarDate(value: string): CalendarDate | null {
  const m = CALENDAR_DATE.exec(value)
  if (!m) return null
  const year = Number(m[1]), month = Number(m[2]), day = Number(m[3])
  const check = new Date(Date.UTC(year, month - 1, day))
  if (check.getUTCFullYear() !== year || check.getUTCMonth() + 1 !== month || check.getUTCDate() !== day) return null
  return { year, month, day }
}

/** Parses Woo GMT timestamps (which may omit trailing Z) or ISO timestamps; rejects empty/invalid values. */
export function parseGmt(value: string | Date | null | undefined): Date | null {
  if (!value) return null
  if (value instanceof Date) return Number.isNaN(value.getTime()) ? null : value
  const text = value.trim()
  if (!text) return null
  const date = new Date(HAS_ZONE.test(text) ? text : `${text}Z`)
  return Number.isNaN(date.getTime()) ? null : date
}

/**
 * Parses WordPress or ISO fixed UTC offsets ("UTC+8", "UTC-5.5", "+08:00") into signed minutes.
 * Returns null for IANA timezone names (e.g. "America/New_York", "UTC") or empty values.
 */
export function parseFixedOffsetMinutes(timeZone: string | null | undefined): number | null {
  const tz = timeZone?.trim()
  if (!tz) return null
  const utc = UTC_OFFSET.exec(tz)
  if (utc) {
    const sign = utc[1] === '+' ? 1 : -1
    const hours = Number(utc[2])
    const mins = utc[3] ? Number(utc[3]) : utc[4] ? Math.round(Number(`0.${utc[4]}`) * 60) : 0
    if (hours > 24 || mins >= 60) return null
    const total = sign * (hours * 60 + mins)
    return total === 0 ? 0 : total
  }
  const iso = ISO_OFFSET.exec(tz)
  if (iso) {
    const sign = iso[1] === '+' ? 1 : -1
    const hours = Number(iso[2]), mins = Number(iso[3])
    if (hours > 24 || mins >= 60) return null
    const total = sign * (hours * 60 + mins)
    return total === 0 ? 0 : total
  }
  return null
}

function formatFixedOffsetLabel(minutes: number): string {
  if (minutes === 0) return 'UTC'
  const sign = minutes >= 0 ? '+' : '-'
  const abs = Math.abs(minutes)
  const h = Math.floor(abs / 60)
  const m = abs % 60
  return m === 0 ? `UTC${sign}${h}` : `UTC${sign}${h}:${String(m).padStart(2, '0')}`
}

function zoneOffsetMinutes(date: Date, timeZone: string): number | null {
  const tz = timeZone.trim()
  if (!tz) return null
  const fixed = parseFixedOffsetMinutes(tz)
  if (fixed !== null) return fixed
  try {
    const parts = new Intl.DateTimeFormat('en-US', {
      timeZone: tz,
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      second: '2-digit',
      hourCycle: 'h23',
    }).formatToParts(date)
    const get = (type: Intl.DateTimeFormatPartTypes) => Number(parts.find((p) => p.type === type)?.value)
    const year = get('year'), month = get('month'), day = get('day')
    const hour = get('hour') % 24, minute = get('minute'), second = get('second')
    if ([year, month, day, hour, minute, second].some(Number.isNaN)) return null
    const wallMs = Date.UTC(year, month - 1, day, hour, minute, second)
    const utcSecMs = Math.trunc(date.getTime() / 1000) * 1000
    const offset = Math.round((wallMs - utcSecMs) / 60_000)
    return offset === 0 ? 0 : offset
  } catch {
    return null
  }
}

function resolveTimeZoneLabel(date: Date, locale: string, timeZone: string): string {
  const fixed = parseFixedOffsetMinutes(timeZone)
  if (fixed !== null) return formatFixedOffsetLabel(fixed)
  try {
    return new Intl.DateTimeFormat(locale, { timeZone, timeZoneName: 'short' })
      .formatToParts(date)
      .find((p) => p.type === 'timeZoneName')?.value ?? timeZone.replaceAll('_', ' ')
  } catch {
    return timeZone.replaceAll('_', ' ')
  }
}

function formatInZone(date: Date, locale: string, options: Intl.DateTimeFormatOptions, timeZone?: string): string {
  const tz = timeZone?.trim()
  if (tz) {
    const fixed = parseFixedOffsetMinutes(tz)
    if (fixed !== null) {
      const shifted = new Date(date.getTime() + fixed * 60_000)
      return new Intl.DateTimeFormat(locale, { ...options, timeZone: 'UTC' }).format(shifted)
    }
    try {
      return new Intl.DateTimeFormat(locale, { ...options, timeZone: tz }).format(date)
    } catch {
      // Unrecognized zone falls back to the viewer's clock.
    }
  }
  return new Intl.DateTimeFormat(locale, options).format(date)
}

/** The viewer browser's IANA timezone name. */
export function browserTimeZone(): string {
  return Intl.DateTimeFormat().resolvedOptions().timeZone
}

/** Today's (or an instant's) calendar date in the given store timezone, falling back to the local clock. */
export function storeCalendarDate(timeZone?: string, now = new Date()): CalendarDate {
  const tz = timeZone?.trim()
  if (tz) {
    const fixed = parseFixedOffsetMinutes(tz)
    if (fixed !== null) {
      const shifted = new Date(now.getTime() + fixed * 60_000)
      return { year: shifted.getUTCFullYear(), month: shifted.getUTCMonth() + 1, day: shifted.getUTCDate() }
    }
    try {
      const iso = new Intl.DateTimeFormat('en-CA', { timeZone: tz, year: 'numeric', month: '2-digit', day: '2-digit' }).format(now)
      const parsed = parseCalendarDate(iso)
      if (parsed) return parsed
    } catch {
      // Unrecognized zone falls back to local clock below.
    }
  }
  return { year: now.getFullYear(), month: now.getMonth() + 1, day: now.getDate() }
}

/** Standard minor-unit digits for an ISO 4217 currency code. */
export function currencyDecimals(currency: string, fallback = 2): number {
  try {
    return new Intl.NumberFormat('en-US', { style: 'currency', currency }).resolvedOptions().maximumFractionDigits ?? fallback
  } catch {
    return fallback
  }
}

/** The narrow symbol for a currency code ("$" for USD, "€" for EUR); the code itself if Intl has none. */
export function currencySymbol(currency: string): string {
  try {
    return new Intl.NumberFormat('en', { style: 'currency', currency, currencyDisplay: 'narrowSymbol' })
      .formatToParts(0)
      .find((p) => p.type === 'currency')?.value ?? currency
  } catch {
    return currency
  }
}

/** Formats a decimal string or number in the given currency; empty/malformed renders as "—". */
export function formatMoneyValue(
  amount: string | number | null | undefined,
  options: { currency: string; decimals?: number; maximumFractionDigits?: number; locale: string },
): string {
  if (amount === null || amount === undefined) return '—'
  if (typeof amount === 'string' && amount.trim() === '') return '—'
  const numeric = Number(amount)
  if (!Number.isFinite(numeric)) return '—'
  const currency = options.currency || 'USD'
  const decimals = options.decimals ?? currencyDecimals(currency)
  const maximumFractionDigits = options.maximumFractionDigits ?? decimals
  try {
    return new Intl.NumberFormat(options.locale, {
      style: 'currency',
      currency,
      minimumFractionDigits: Math.min(decimals, maximumFractionDigits),
      maximumFractionDigits,
    }).format(numeric)
  } catch {
    return `${numeric.toFixed(decimals)} ${currency}`
  }
}

/** Formats a finite number in the given locale; null/undefined/NaN renders as "—". */
export function formatNumberValue(
  value: number | null | undefined,
  options: { locale: string; minimumFractionDigits?: number; maximumFractionDigits?: number },
): string {
  if (value === null || value === undefined || !Number.isFinite(value)) return '—'
  return new Intl.NumberFormat(options.locale, {
    ...(options.minimumFractionDigits !== undefined ? { minimumFractionDigits: options.minimumFractionDigits } : {}),
    ...(options.maximumFractionDigits !== undefined ? { maximumFractionDigits: options.maximumFractionDigits } : {}),
  }).format(value)
}

/** Formats a ratio (0..1) as a localized percentage; null/undefined/NaN renders as "—". */
export function formatPercentValue(
  ratio: number | null | undefined,
  options: { locale: string; minimumFractionDigits?: number; maximumFractionDigits?: number },
): string {
  if (ratio === null || ratio === undefined || !Number.isFinite(ratio)) return '—'
  return new Intl.NumberFormat(options.locale, {
    style: 'percent',
    ...(options.minimumFractionDigits !== undefined ? { minimumFractionDigits: options.minimumFractionDigits } : {}),
    maximumFractionDigits: options.maximumFractionDigits ?? 1,
  }).format(ratio)
}

/** Formats byte sizes in decimal ("10 GB") or binary ("1.5 KiB" / "1.5 KB") units. */
export function formatBytesValue(
  value: number | null | undefined,
  options: { locale: string; binary?: boolean; iec?: boolean },
): string {
  if (value === null || value === undefined || !Number.isFinite(value)) return '—'
  if (value === 0) return '0 B'
  const base = options.binary ? 1024 : 1000
  const units = options.binary && options.iec ? ['B', 'KiB', 'MiB', 'GiB', 'TiB'] : ['B', 'KB', 'MB', 'GB', 'TB']
  let scaled = value
  let unit = 0
  while (Math.abs(scaled) >= base && unit < units.length - 1) {
    scaled /= base
    unit += 1
  }
  const maximumFractionDigits = unit === 0 || Math.abs(scaled) >= 100 || Number.isInteger(scaled) ? 0 : 1
  const formatted = new Intl.NumberFormat(options.locale, { maximumFractionDigits }).format(scaled)
  return `${formatted} ${units[unit]}`
}

/** Formats a calendar date ("2026-12-31", unshifted) or an instant as a medium date in the store timezone. */
export function formatDateValue(
  value: string | Date | null | undefined,
  options: { locale: string; timeZone?: string },
): string {
  if (typeof value === 'string') {
    const trimmed = value.trim()
    if (CALENDAR_DATE.test(trimmed)) {
      const cal = parseCalendarDate(trimmed)
      if (!cal) return '—'
      return new Intl.DateTimeFormat(options.locale, { dateStyle: 'medium', timeZone: 'UTC' })
        .format(new Date(Date.UTC(cal.year, cal.month - 1, cal.day)))
    }
  }
  const date = parseGmt(value)
  return date ? formatInZone(date, options.locale, { dateStyle: 'medium' }, options.timeZone) : '—'
}

/** Formats a timestamp as date + time in the store timezone; calendar-only strings render without time. */
export function formatDateTimeValue(
  value: string | Date | null | undefined,
  options: { locale: string; timeZone?: string },
): string {
  if (typeof value === 'string' && CALENDAR_DATE.test(value.trim())) {
    return formatDateValue(value, options)
  }
  const date = parseGmt(value)
  return date ? formatInZone(date, options.locale, { dateStyle: 'medium', timeStyle: 'short' }, options.timeZone) : '—'
}

/** Formats the time portion of a timestamp in the store timezone. */
export function formatTimeValue(
  value: string | Date | null | undefined,
  options: { locale: string; timeZone?: string; shortStyle?: boolean },
): string {
  const date = parseGmt(value)
  if (!date) return '—'
  const fmtOptions: Intl.DateTimeFormatOptions = options.shortStyle ? { hour: 'numeric', minute: '2-digit' } : { timeStyle: 'short' }
  return formatInZone(date, options.locale, fmtOptions, options.timeZone)
}

/** Formats a short month + day label (and optional time) in the store timezone. */
export function formatShortDateValue(
  value: string | Date | null | undefined,
  options: { locale: string; timeZone?: string; withTime?: boolean },
): string {
  if (typeof value === 'string' && CALENDAR_DATE.test(value.trim())) {
    const cal = parseCalendarDate(value.trim())
    if (!cal) return '—'
    return new Intl.DateTimeFormat(options.locale, { month: 'short', day: 'numeric', timeZone: 'UTC' })
      .format(new Date(Date.UTC(cal.year, cal.month - 1, cal.day)))
  }
  const date = parseGmt(value)
  if (!date) return '—'
  const fmtOptions: Intl.DateTimeFormatOptions = options.withTime
    ? { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' }
    : { month: 'short', day: 'numeric' }
  return formatInZone(date, options.locale, fmtOptions, options.timeZone)
}

/** Formats an hour bucket (0..23) cleanly without timezone shift. */
export function formatHourLabel(hour: number, locale: string): string {
  return new Intl.DateTimeFormat(locale, { hour: 'numeric', timeZone: 'UTC' }).format(Date.UTC(2000, 0, 1, hour))
}

/** Formats a Unix timestamp (seconds) as a recorded month in UTC ("November 2026" or "Nov 2026"). */
export function formatMonthValue(
  unixSeconds: number,
  options: { locale: string; style?: 'long' | 'short'; timeZone?: string },
): string {
  if (!Number.isFinite(unixSeconds)) return '—'
  const date = new Date(unixSeconds * 1000)
  if (Number.isNaN(date.getTime())) return '—'
  return formatInZone(date, options.locale, { month: options.style ?? 'long', year: 'numeric' }, options.timeZone ?? 'UTC')
}

/** Formats a relative timestamp via Intl.RelativeTimeFormat; invalid values render as "—". */
export function formatRelativeValue(
  value: string | Date | number | null | undefined,
  options: { locale: string; now?: Date; style?: 'long' | 'short' | 'narrow' },
): string {
  if (value === null || value === undefined) return '—'
  const date = typeof value === 'number' ? (Number.isFinite(value) ? new Date(value) : null) : parseGmt(value)
  if (!date || Number.isNaN(date.getTime())) return '—'
  const now = options.now ?? new Date()
  const diffSeconds = Math.round((date.getTime() - now.getTime()) / 1000)
  const rtf = new Intl.RelativeTimeFormat(options.locale, { numeric: 'auto', style: options.style ?? 'long' })
  if (Math.abs(diffSeconds) < 60) return rtf.format(0, 'second')
  const minutes = Math.trunc(diffSeconds / 60)
  if (Math.abs(minutes) < 60) return rtf.format(minutes, 'minute')
  const hours = Math.trunc(diffSeconds / 3600)
  if (Math.abs(hours) < 24) return rtf.format(hours, 'hour')
  const days = Math.trunc(diffSeconds / 86_400)
  if (Math.abs(days) < 30) return rtf.format(days, 'day')
  const months = Math.trunc(days / 30)
  if (Math.abs(months) < 12) return rtf.format(months, 'month')
  return rtf.format(Math.trunc(days / 365), 'year')
}

/**
 * Returns formatted store vs viewer times when the store's offset differs from the viewer's offset at that timestamp;
 * returns null for calendar-only dates, missing store timezone, invalid zones, or matching UTC offsets.
 */
export function timestampZoneDiff(
  value: string | Date | null | undefined,
  options: { locale: string; storeTimeZone?: string; viewerTimeZone?: string },
): TimeZoneDiff | null {
  if (typeof value === 'string' && CALENDAR_DATE.test(value.trim())) return null
  const storeTz = options.storeTimeZone?.trim()
  if (!storeTz) return null
  const date = parseGmt(value)
  if (!date) return null
  const viewerTz = options.viewerTimeZone?.trim() || browserTimeZone()
  const storeOff = zoneOffsetMinutes(date, storeTz)
  const viewerOff = zoneOffsetMinutes(date, viewerTz)
  if (storeOff === null || viewerOff === null || storeOff === viewerOff) return null

  const storeCal = storeCalendarDate(storeTz, date)
  const viewerCal = storeCalendarDate(viewerTz, date)
  const sameDay = storeCal.year === viewerCal.year && storeCal.month === viewerCal.month && storeCal.day === viewerCal.day
  const fmtOptions: Intl.DateTimeFormatOptions = sameDay
    ? { timeStyle: 'short' }
    : { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' }

  return {
    storeTime: formatInZone(date, options.locale, fmtOptions, storeTz),
    storeZone: resolveTimeZoneLabel(date, options.locale, storeTz),
    viewerTime: formatInZone(date, options.locale, fmtOptions, viewerTz),
    viewerZone: resolveTimeZoneLabel(date, options.locale, viewerTz),
  }
}

/** Formats a list with Intl.ListFormat ("A, B, and C"). */
export function formatListValue(
  items: string[],
  options: { locale: string; type?: 'conjunction' | 'disjunction' },
): string {
  return new Intl.ListFormat(options.locale, { type: options.type ?? 'conjunction' }).format(items)
}

const displayNamesCache = new Map<string, Intl.DisplayNames | null>()

/** Resolves a region, currency, or language display name in the given locale; returns undefined when unavailable. */
export function displayNameValue(
  type: 'region' | 'currency' | 'language',
  code: string,
  options: { locale: string; fallback?: 'none' | 'code' },
): string | undefined {
  const fallback = options.fallback ?? 'none'
  const key = `${options.locale}:${type}:${fallback}`
  if (!displayNamesCache.has(key)) {
    displayNamesCache.set(
      key,
      typeof Intl.DisplayNames === 'function' ? new Intl.DisplayNames([options.locale], { type, fallback }) : null,
    )
  }
  try {
    return displayNamesCache.get(key)?.of(code)
  } catch {
    return undefined
  }
}

/** Locale-aware string collator for sorting. */
export function createCollator(locale: string): Intl.Collator {
  return new Intl.Collator(locale)
}
