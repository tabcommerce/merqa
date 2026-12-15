import { afterEach, describe, expect, it } from 'vitest'
import { createTranslator, setTranslator } from '@project-w/i18n'

import { fieldMessage, fieldPath, mapFields } from './fields'

afterEach(() => setTranslator(createTranslator('en', {})))

describe('fields', () => {
  it('paths lose the body prefix and indexes become segments', () => {
    expect(fieldPath('body.title')).toBe('title')
    expect(fieldPath('body.values.amount')).toBe('amount')
    expect(fieldPath('body.variants[2].sku')).toBe('variants.2.sku')
    expect(fieldPath('shipping_address.postcode')).toBe('shipping_address.postcode')
  })

  it('validator text becomes a field message', () => {
    expect(fieldMessage('expected length >= 1', 'Title')).toBe('Enter title.')
    expect(fieldMessage('expected required property name to be present', 'Store name')).toBe('Enter store name.')
    expect(fieldMessage('expected length >= 1')).toBe('Fill in this field.')
    expect(fieldMessage('expected length <= 120')).toBe('Use 120 characters or fewer.')
    expect(fieldMessage('expected number >= 0')).toBe('Enter 0 or more.')
    expect(fieldMessage("expected string to be RFC 5322 email: mail: missing '@' or angle-addr")).toBe('Enter a valid email address.')
    expect(fieldMessage('expected string to match pattern ^[a-z]+$')).toBe('Check the format.')
    expect(fieldMessage('unexpected property')).toBe('')
    expect(fieldMessage('Invalid or duplicated SKU.')).toBe('Invalid or duplicated SKU.')
  })

  it('translates the patterns', () => {
    setTranslator(createTranslator('zh-CN', { 'Enter {label}.': '请输入{label}。' }))
    expect(fieldMessage('expected length >= 1', '标题')).toBe('请输入标题。')
  })

  it('maps onto known fields and sends the rest to the summary', () => {
    const mapped = mapFields(
      [
        { path: 'body.name', message: 'expected length >= 1' },
        { path: 'body.regular_price', message: 'expected number >= 0' },
        { path: 'body.meta_data[0].value', message: 'expected length <= 10' },
        { path: 'body.extra', message: 'unexpected property' },
      ],
      { fieldMap: { name: 'title', regular_price: 'price' }, labels: { title: 'Title', price: 'Price' }, known: ['title', 'price'] },
    )
    expect(mapped.fieldErrors).toEqual({ title: 'Enter title.', price: 'Enter 0 or more.' })
    expect(mapped.unmatched).toEqual(['Value: Use 10 characters or fewer.'])
  })
})
