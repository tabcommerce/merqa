import { afterEach, describe, expect, it } from 'vitest'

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
