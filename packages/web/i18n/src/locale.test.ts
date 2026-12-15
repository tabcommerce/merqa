import { describe, expect, it } from 'vitest'

import { isLocale, matchLocale } from './locale'

describe('matchLocale', () => {
  it('matches browser languages to supported locales', () => {
    expect(matchLocale(['de-AT', 'en'])).toBe('de')
    expect(matchLocale(['fr-CA'])).toBe('fr')
    expect(matchLocale(['es-419', 'es'])).toBe('es')
    expect(matchLocale(['en-GB', 'de'])).toBe('en')
    // Every Chinese variant reads the Simplified catalog: the closest one shipped.
    expect(matchLocale(['zh'])).toBe('zh-CN')
    expect(matchLocale(['zh-Hans-SG'])).toBe('zh-CN')
    expect(matchLocale(['zh-TW', 'en'])).toBe('zh-CN')
    // An unsupported first choice gives way to the next supported one.
    expect(matchLocale(['ja-JP', 'pt-BR', 'fr'])).toBe('fr')
    expect(matchLocale(['ja'])).toBe('en')
    expect(matchLocale([])).toBe('en')
    expect(matchLocale(['', 'not a tag', 'DE'])).toBe('de')
  })

  it('accepts only supported locale identifiers', () => {
    expect(isLocale('zh-CN')).toBe(true)
    expect(isLocale('de')).toBe(true)
    expect(isLocale('zh')).toBe(false)
    expect(isLocale('auto')).toBe(false)
    expect(isLocale(null)).toBe(false)
  })
})
