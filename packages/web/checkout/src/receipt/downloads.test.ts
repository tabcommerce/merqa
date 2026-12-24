import { expect, it } from 'vitest'
import { isAttachment, type PurchaseFile, type OrderFile } from '../../../downloads'

it('distinguishes purchase grants from order attachments even when both have revisions', () => {
  const shared = { id: 'file', name: 'guide.pdf', bytes: 615, revision: 2 }
  const grant: PurchaseFile = { ...shared, title: 'Guide', number: '10', used: 0, max_downloads: 2, status: 'ready', proof: 'proof' }
  const attachment: OrderFile = { ...shared, version: 1, line_title: 'Guide', mime: 'application/pdf' }
  expect(isAttachment(grant)).toBe(false)
  expect(isAttachment({ ...grant, status: 'exhausted' })).toBe(false)
  expect(isAttachment(attachment)).toBe(true)
})
