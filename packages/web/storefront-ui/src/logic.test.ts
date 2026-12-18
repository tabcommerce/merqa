import { afterEach, describe, expect, it } from 'vitest'

import { addDays, addMonths, clampDay, formatDay, isDay, monthWeeks, weekStart } from './date-picker'
import { digits } from './otp-input'
import { pageRange } from './pagination'
import { filterOptions } from './search-select'
import { setKitWords, word } from './words'

describe('kit words', () => {
  afterEach(() => setKitWords({}))

  it('speaks English until the page sets its own words', () => {
    expect(word('modal.close')).toBe('Close modal')
    setKitWords({ 'modal.close': '关闭' })
    expect(word('modal.close')).toBe('关闭')
    expect(word('common.copied')).toBe('Copied')
  })

  it('fills placeholders and leaves unknown ones', () => {
    expect(word('pagination.page', { page: 3 })).toBe('Page 3')
    expect(word('pagination.page')).toBe('Page {page}')
  })
})

describe('pageRange', () => {
  it('shows every page while they fit', () => {
    expect(pageRange(1, 0)).toEqual([])
    expect(pageRange(3, 7)).toEqual([1, 2, 3, 4, 5, 6, 7])
  })

  it('keeps seven entries and no gap of one page', () => {
    expect(pageRange(4, 10)).toEqual([1, 2, 3, 4, 5, 'gap', 10])
    expect(pageRange(5, 10)).toEqual([1, 'gap', 4, 5, 6, 'gap', 10])
    expect(pageRange(7, 10)).toEqual([1, 'gap', 6, 7, 8, 9, 10])
    expect(pageRange(99, 10)).toEqual([1, 'gap', 6, 7, 8, 9, 10])
  })
})

describe('form fields', () => {
  it('keeps the digits of a pasted code', () => expect(digits(' 12-3 4a56')).toBe('123456'))

  it('searches option labels, ignoring case and outer spaces', () => {
    const options = [{ value: 'US', label: 'United States' }, { value: 'FR', label: 'France' }]
    expect(filterOptions(options, '  ')).toEqual(options)
    expect(filterOptions(options, ' stat ')).toEqual([options[0]])
    expect(filterOptions(options, 'zz')).toEqual([])
  })
})

describe('calendar days', () => {
  it('counts days and months on the calendar, never in a zone', () => {
    expect(isDay('2028-02-29')).toBe(true)
    expect(isDay('2027-02-29')).toBe(false)
    expect(isDay('2027-1-6')).toBe(false)
    expect(addDays('2027-12-31', 1)).toBe('2028-01-01')
    expect(addDays('2027-03-01', -1)).toBe('2027-02-28')
    // A daylight saving change is still one day.
    expect(addDays('2027-03-13', 1)).toBe('2027-03-14')
    expect(addMonths('2027-01-31', 1)).toBe('2027-02-28')
    expect(addMonths('2028-01-31', 1)).toBe('2028-02-29')
    expect(addMonths('2027-03-15', -12)).toBe('2026-03-15')
    expect(clampDay('2027-01-02', '2027-01-05', '2027-02-01')).toBe('2027-01-05')
    expect(clampDay('2027-03-02', '2027-01-05', '2027-02-01')).toBe('2027-02-01')
  })

  it('lays a month out under the locale\'s first weekday', () => {
    // 1 January 2027 is a Friday.
    const monday = monthWeeks(2027, 0, 1)
    expect(monday[0]).toEqual([null, null, null, null, '2027-01-01', '2027-01-02', '2027-01-03'])
    expect(monday.flat().filter(Boolean)).toHaveLength(31)
    expect(monday.every((week) => week.length === 7)).toBe(true)
    expect(monthWeeks(2027, 0, 0)[0]!.indexOf('2027-01-01')).toBe(5)
    expect(weekStart('en-US')).toBe(0)
    expect(weekStart('de')).toBe(1)
    expect(weekStart('not a locale')).toBe(1)
  })

  it('writes the same day in every language and zone', () => {
    expect(formatDay('2027-01-06', 'en')).toBe('Wed, Jan 6, 2027')
    expect(formatDay('2027-01-06', 'en', 'full')).toBe('Wednesday, January 6, 2027')
    expect(formatDay('2027-01-06', 'zh-CN', 'full')).toContain('6')
    expect(formatDay('nonsense', 'en')).toBe('nonsense')
  })
})
