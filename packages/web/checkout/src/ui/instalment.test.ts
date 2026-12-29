// The button that pays a company order's instalment, in every language.
import { expect, it } from 'vitest'
import { submitLabel } from '../model'
import { translator } from '../strings'
import { languages, words } from '../test-words'

it('names the instalment and its amount, in every language', () => {
  const said = (lang: string, part: 'deposit' | 'balance', amount = '$42.00') => submitLabel(translator(words(lang), lang), { method: { component: 'stripe' }, methodId: 'merqa_stripe', needsPayment: false, amount, page: true, part })
  expect(said('en', 'deposit')).toBe('Pay deposit · $42.00')
  expect(said('en', 'balance')).toBe('Pay balance · $42.00')
  expect(said('zh', 'deposit')).toBe('支付订金 · $42.00')
  // Its amount waits for the address.
  expect(said('en', 'deposit', '')).toBe('Pay deposit')
  for (const lang of languages) for (const part of ['deposit', 'balance'] as const) expect(said(lang, part), lang).not.toContain('pay_')
})
