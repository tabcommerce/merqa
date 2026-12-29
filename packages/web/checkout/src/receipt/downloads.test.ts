import { expect, it } from 'vitest'
import { isAttachment, type PurchaseFile, type OrderFile } from '../../../downloads'
import { languages, words } from '../test-words'
import { confirming, downloadNote } from './Downloads'
import { translator } from './model'

it('distinguishes purchase grants from order attachments even when both have revisions', () => {
  const shared = { id: 'file', name: 'guide.pdf', bytes: 615, revision: 2 }
  const grant: PurchaseFile = { ...shared, title: 'Guide', number: '10', used: 0, max_downloads: 2, status: 'ready', proof: 'proof' }
  const attachment: OrderFile = { ...shared, version: 1, line_title: 'Guide', mime: 'application/pdf' }
  expect(isAttachment(grant)).toBe(false)
  expect(isAttachment({ ...grant, status: 'exhausted' })).toBe(false)
  expect(isAttachment(attachment)).toBe(true)
})

it('says why a file is not there yet, in every language; only a payment being confirmed is waited for', () => {
  const said = (status: string, lang = 'en') => translator(words(lang), lang)(downloadNote(status))
  expect(said('unpaid')).toBe('Waiting for your payment')
  expect(said('failed')).toBe('Your payment didn’t go through')
  expect(said('cancelled')).toBe('This order was cancelled')
  expect(said('refunded')).toBe('This order was refunded')
  expect(said('pending')).toBe('Waiting for payment confirmation. You don’t need to pay again.')
  expect(said('a_later_one')).toBe(said('unavailable'))
  for (const lang of languages) for (const status of ['unpaid', 'failed', 'cancelled', 'refunded', 'pending', 'expired', 'exhausted', 'unavailable', 'revoked']) {
    expect(words(lang)['receipt_' + downloadNote(status)], `${lang} ${status}`).toBeTruthy()
  }
  const files = (...statuses: string[]) => statuses.map((status) => ({ status })) as any
  expect(confirming(files('pending', 'ready'))).toBe(true)
  expect(confirming(files('unpaid', 'failed', 'cancelled', 'refunded', 'ready'))).toBe(false)
})
