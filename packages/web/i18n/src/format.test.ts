import { describe, expect, it } from 'vitest'

import {
  currencyDecimals,
  currencySymbol,
  displayNameValue,
  formatBytesValue,
  formatDateTimeValue,
  formatDateValue,
  formatHourLabel,
  formatListValue,
  formatMoneyValue,
  formatMonthValue,
  formatNumberValue,
  formatPercentValue,
  formatRelativeValue,
  formatShortDateValue,
  formatTimeValue,
  intlLocale,
  parseFixedOffsetMinutes,
  parseGmt,
  storeCalendarDate,
  timestampZoneDiff,
} from './format'

describe('@project-w/i18n formatters', () => {
  it('maps UI locales to Intl locale tags', () => {
    expect(intlLocale('en')).toBe('en-US')
    expect(intlLocale('de')).toBe('de')
    expect(intlLocale('zh-CN')).toBe('zh-CN')
  })

  it('parses Woo GMT timestamps and fixed UTC offsets', () => {
    expect(parseGmt('2026-10-17T04:12:17')?.toISOString()).toBe('2026-10-17T04:12:17.000Z')
    expect(parseGmt('2026-10-17T04:12:17Z')?.toISOString()).toBe('2026-10-17T04:12:17.000Z')
    expect(parseGmt('')).toBeNull()
    expect(parseGmt('invalid')).toBeNull()

    expect(parseFixedOffsetMinutes('UTC+8')).toBe(480)
    expect(parseFixedOffsetMinutes('UTC-5.5')).toBe(-330)
    expect(parseFixedOffsetMinutes('UTC+5:30')).toBe(330)
    expect(parseFixedOffsetMinutes('+08:00')).toBe(480)
    expect(parseFixedOffsetMinutes('-05:30')).toBe(-330)
    expect(parseFixedOffsetMinutes('UTC+0')).toBe(0)
    expect(parseFixedOffsetMinutes('UTC')).toBeNull()
    expect(parseFixedOffsetMinutes('America/New_York')).toBeNull()
    expect(parseFixedOffsetMinutes('')).toBeNull()
  })

  it('formats dates and timestamps in IANA and WordPress offset store timezones without shifting calendar dates', () => {
    expect(formatDateTimeValue('2026-12-01T15:29:00', { locale: 'en-US', timeZone: 'UTC' })).toBe('Dec 1, 2026, 3:29 PM')
    expect(formatDateTimeValue('2026-12-01T15:29:00', { locale: 'en-US', timeZone: 'UTC+8' })).toBe('Dec 1, 2026, 11:29 PM')
    expect(formatDateTimeValue('2026-12-01T15:29:00', { locale: 'en-US', timeZone: 'America/New_York' })).toBe('Dec 1, 2026, 10:29 AM')
    expect(formatDateTimeValue('2026-12-01T20:00:00Z', { locale: 'en-US', timeZone: 'UTC+8' })).toBe('Dec 2, 2026, 4:00 AM')
    expect(formatDateValue('2026-12-01T20:00:00Z', { locale: 'en-US', timeZone: 'UTC+8' })).toBe('Dec 2, 2026')
    expect(formatDateValue('2026-12-31', { locale: 'en-US', timeZone: 'America/Los_Angeles' })).toBe('Dec 31, 2026')
    expect(formatDateTimeValue('2026-12-31', { locale: 'en-US', timeZone: 'America/Los_Angeles' })).toBe('Dec 31, 2026')
    expect(formatDateValue('2026-02-30', { locale: 'en-US', timeZone: 'UTC' })).toBe('—')
    expect(formatTimeValue('2026-12-01T15:29:00', { locale: 'de', timeZone: 'UTC' })).toBe('15:29')
    expect(formatShortDateValue('2026-12-01T20:00:00Z', { locale: 'en-US', timeZone: 'UTC+8', withTime: true })).toBe('Dec 2, 4:00 AM')
    expect(formatHourLabel(9, 'en-US')).toBe('9 AM')
    expect(formatMonthValue(Date.UTC(2026, 2, 15) / 1000, { locale: 'de' })).toBe('März 2026')
    expect(formatMonthValue(Date.UTC(2026, 10, 15) / 1000, { locale: 'en-US', style: 'short' })).toBe('Nov 2026')
  })

  it('computes store calendar dates across UTC offsets and IANA timezones', () => {
    const instant = new Date('2026-12-01T20:00:00Z')
    expect(storeCalendarDate('UTC', instant)).toEqual({ year: 2026, month: 12, day: 1 })
    expect(storeCalendarDate('UTC+8', instant)).toEqual({ year: 2026, month: 12, day: 2 })
    expect(storeCalendarDate('Asia/Shanghai', instant)).toEqual({ year: 2026, month: 12, day: 2 })
    expect(storeCalendarDate('UTC-5.5', new Date('2026-12-01T04:00:00Z'))).toEqual({ year: 2026, month: 11, day: 30 })
  })

  it('detects timezone differences for viewer tooltips only when zones differ', () => {
    expect(timestampZoneDiff('2026-12-01T15:29:00', {
      locale: 'en-US',
      storeTimeZone: 'UTC',
      viewerTimeZone: 'Asia/Shanghai',
    })).toEqual({
      storeTime: '3:29 PM',
      storeZone: 'UTC',
      viewerTime: '11:29 PM',
      viewerZone: 'GMT+8',
    })

    // Cross-day timestamps include the month and day on both sides.
    expect(timestampZoneDiff('2026-12-01T20:00:00Z', {
      locale: 'en-US',
      storeTimeZone: 'UTC',
      viewerTimeZone: 'UTC+8',
    })).toEqual({
      storeTime: 'Dec 1, 8:00 PM',
      storeZone: 'UTC',
      viewerTime: 'Dec 2, 4:00 AM',
      viewerZone: 'UTC+8',
    })

    // Equivalent offsets (e.g. Asia/Shanghai vs UTC+8) do not trigger a redundant tooltip.
    expect(timestampZoneDiff('2026-12-01T15:29:00', {
      locale: 'en-US',
      storeTimeZone: 'UTC+8',
      viewerTimeZone: 'Asia/Shanghai',
    })).toBeNull()

    // Calendar-only strings and missing store timezone never show a tooltip.
    expect(timestampZoneDiff('2026-12-01', { locale: 'en-US', storeTimeZone: 'UTC', viewerTimeZone: 'Asia/Shanghai' })).toBeNull()
    expect(timestampZoneDiff('2026-12-01T15:29:00', { locale: 'en-US', storeTimeZone: '', viewerTimeZone: 'Asia/Shanghai' })).toBeNull()
  })

  it('formats money, numbers, percents, bytes, relative times, lists and display names', () => {
    expect(currencyDecimals('JPY')).toBe(0)
    expect(currencyDecimals('KWD')).toBe(3)
    expect(currencySymbol('USD')).toBe('$')
    expect(currencySymbol('EUR')).toBe('€')

    expect(formatMoneyValue('33.48', { currency: 'USD', locale: 'en-US' })).toBe('$33.48')
    expect(formatMoneyValue('', { currency: 'USD', locale: 'en-US' })).toBe('—')
    expect(formatNumberValue(12500, { locale: 'en-US' })).toBe('12,500')
    expect(formatNumberValue(null, { locale: 'en-US' })).toBe('—')
    expect(formatPercentValue(0.125, { locale: 'en-US' })).toBe('12.5%')
    expect(formatPercentValue(null, { locale: 'en-US' })).toBe('—')

    expect(formatBytesValue(0, { locale: 'en-US' })).toBe('0 B')
    expect(formatBytesValue(10_000_000_000, { locale: 'en-US' })).toBe('10 GB')
    expect(formatBytesValue(1_274_000, { locale: 'en-US' })).toBe('1.3 MB')
    expect(formatBytesValue(1536, { locale: 'en-US', binary: true, iec: true })).toBe('1.5 KiB')
    expect(formatBytesValue(1536, { locale: 'en-US', binary: true, iec: false })).toBe('1.5 KB')

    const now = new Date('2026-12-01T12:00:00Z')
    expect(formatRelativeValue('2026-12-01T11:55:00Z', { locale: 'en-US', now })).toBe('5 minutes ago')
    expect(formatRelativeValue('2026-12-01T11:59:40Z', { locale: 'en-US', now })).toBe('now')

    expect(formatListValue(['Stripe', 'PayPal'], { locale: 'en-GB' })).toBe('Stripe and PayPal')
    expect(displayNameValue('region', 'US', { locale: 'en-US' })).toBe('United States')
  })
})
