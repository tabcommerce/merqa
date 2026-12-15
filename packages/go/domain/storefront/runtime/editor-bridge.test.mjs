import { test } from 'node:test'
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'

const require = createRequire(import.meta.url)
const { selectionEvents, retryDelay, insertionPoint, refreshesByReload, shellSelector, envelope, editorMessage, fromUser } = require('./editor-bridge.js')
const none = { sectionId: null, blockId: null }
const names = (events) => events.map((e) => `${e.type} ${e.sectionId}${e.blockId ? `/${e.blockId}` : ''}`)

test('dispatches select and deselect events', () => {
  // Selecting a section, then one of its blocks, then another section.
  assert.deepEqual(names(selectionEvents(none, { sectionId: 'hero', blockId: null })), ['merqa:section:select hero'])
  assert.deepEqual(names(selectionEvents({ sectionId: 'hero', blockId: null }, { sectionId: 'hero', blockId: 'b1' })), ['merqa:block:select hero/b1'])
  assert.deepEqual(names(selectionEvents({ sectionId: 'hero', blockId: 'b1' }, { sectionId: 'hero', blockId: 'b2' })), ['merqa:block:deselect hero/b1', 'merqa:block:select hero/b2'])
  assert.deepEqual(names(selectionEvents({ sectionId: 'hero', blockId: 'b2' }, { sectionId: 'faq', blockId: 'q1' })), [
    'merqa:block:deselect hero/b2',
    'merqa:section:deselect hero',
    'merqa:section:select faq',
    'merqa:block:select faq/q1',
  ])
  assert.deepEqual(names(selectionEvents({ sectionId: 'faq', blockId: 'q1' }, none)), ['merqa:block:deselect faq/q1', 'merqa:section:deselect faq'])
  assert.deepEqual(selectionEvents({ sectionId: 'faq', blockId: null }, { sectionId: 'faq', blockId: null }), [])
  // Block ids repeat across sections: the same block id in another section is a new block.
  assert.deepEqual(names(selectionEvents({ sectionId: 'a', blockId: 'x' }, { sectionId: 'b', blockId: 'x' })), [
    'merqa:block:deselect a/x',
    'merqa:section:deselect a',
    'merqa:section:select b',
    'merqa:block:select b/x',
  ])
})

test('retries fresh HTML while the overlay or the data behind it is not ready', () => {
  // The overlay with this sequence has not landed: short, growing waits.
  assert.equal(retryDelay(409, 0, null), 60)
  assert.equal(retryDelay(409, 2, null), 180)
  // Busy upstream (a page still loading holds the capacity): back off, honouring Retry-After, at most 2 s.
  assert.equal(retryDelay(429, 0, null), 200)
  assert.equal(retryDelay(429, 1, '1'), 1000)
  assert.equal(retryDelay(503, 3, '30'), 2000)
  // Anything else is the answer.
  assert.equal(retryDelay(200, 0, null), -1)
  assert.equal(retryDelay(404, 0, null), -1)
  assert.equal(retryDelay(500, 0, null), -1)
})

test('a boundary between two sections is one insertion point', () => {
  const hero = { id: 'hero', top: 0, bottom: 400, nextId: 'faq' }
  const faq = { id: 'faq', top: 400, bottom: 800, nextId: null }
  // Near hero's bottom and near faq's top: the same point, before faq.
  assert.deepEqual(insertionPoint(hero, 390, 14), { sectionId: 'faq', position: 'before' })
  assert.deepEqual(insertionPoint(faq, 405, 14), { sectionId: 'faq', position: 'before' })
  // The first section's top and the last section's bottom.
  assert.deepEqual(insertionPoint(hero, 3, 14), { sectionId: 'hero', position: 'before' })
  assert.deepEqual(insertionPoint(faq, 795, 14), { sectionId: 'faq', position: 'after' })
  // Inside a section: no line.
  assert.equal(insertionPoint(hero, 200, 14), null)
})

test('trusted shells reload instead of merging fresh HTML', () => {
  const doc = (ids) => ({ getElementById: (id) => (ids.includes(id) ? {} : null) })
  assert.equal(refreshesByReload(doc(['merqa-checkout'])), true)
  assert.equal(refreshesByReload(doc(['merqa-account'])), true)
  assert.equal(refreshesByReload(doc(['MainContent'])), false)
})

test('trusted shell targets are regions and indexed blocks with safe ids', () => {
  assert.equal(shellSelector('checkout_top', null), '[data-merqa-section="checkout_top"]')
  assert.equal(shellSelector('home_top', '2'), '[data-merqa-block="home_top:2"]')
  assert.equal(shellSelector('x"]', null), null)
  assert.equal(shellSelector('header', 'b-1'), null)
  assert.equal(shellSelector(null, null), null)
})

test('reads what a pointer is on in a trusted shell, ignoring unsafe marks', () => {
  const { shellTarget } = require('./editor-bridge.js')
  assert.deepEqual(shellTarget('summary', null), { sectionId: 'summary', blockId: null })
  // A block mark wins over its region's.
  assert.deepEqual(shellTarget('shipping', 'shipping:1'), { sectionId: 'shipping', blockId: '1' })
  assert.deepEqual(shellTarget(null, 'order_status:0'), { sectionId: 'order_status', blockId: '0' })
  for (const [section, block] of [[null, null], ['x"]', null], [null, 'header:b-1'], [null, 'nope'], ['', null], [null, 'shipping:1:2']]) assert.equal(shellTarget(section, block), null)
})

test('lets a trusted shell refresh in place before reloading it', async () => {
  const { refreshShellInPlace } = require('./editor-bridge.js')
  const asked = []
  const shell = { __merqaShellRefresh: async (url) => (asked.push(url), true) }
  assert.equal(await refreshShellInPlace(shell, 'http://127.0.0.1:9292/checkout/?a=1#top', '__merqa_seq', 5), true)
  assert.deepEqual(asked, ['http://127.0.0.1:9292/checkout/?a=1&__merqa_seq=5'])
  // A shell that cannot (or whose refresh failed) is reloaded by the bridge.
  assert.equal(await refreshShellInPlace({ __merqaShellRefresh: async () => false }, 'http://127.0.0.1:9292/checkout/', '__merqa_seq', 6), false)
  assert.equal(await refreshShellInPlace({}, 'http://127.0.0.1:9292/checkout/', '__merqa_seq', 6), false)
  assert.equal(await refreshShellInPlace({ __merqaShellRefresh: async () => { throw new Error('x') } }, 'http://127.0.0.1:9292/', '__merqa_seq', 7), false)
})

test('talks protocol 3 through its port, for its session only', () => {
  assert.deepEqual(envelope('s1', 'connect'), { source: 'merqa-preview', protocol: 3, session: 's1', type: 'connect' })
  assert.deepEqual(envelope('s1', 'selected', { sectionId: 'hero', blockId: null }), { source: 'merqa-preview', protocol: 3, session: 's1', type: 'selected', sectionId: 'hero', blockId: null })
  const select = { source: 'merqa-editor', protocol: 3, session: 's1', type: 'select', sectionId: 'hero' }
  assert.equal(editorMessage(select, 's1'), select)
  for (const other of [{ ...select, session: 's2' }, { ...select, protocol: 2 }, { ...select, source: 'merqa-preview' }, null, 'select']) assert.equal(editorMessage(other, 's1'), null)
})

test('only real user input selects, presses shortcuts or uses the toolbar', () => {
  assert.equal(fromUser({ isTrusted: true }), true)
  // A script's el.click() or dispatchEvent(new KeyboardEvent(...)) is not the merchant.
  assert.equal(fromUser({ isTrusted: false }), false)
  assert.equal(fromUser({}), false)
  assert.equal(fromUser(null), false)
})

test('fixed preview keeps internal paths scoped without sending credentials elsewhere', () => {
  const { scopeURL, logicalPath } = require('./editor-bridge.js')
  const base = 'https://shop.test:9443/__preview/abc/products/a/'
  const prefix = '/__preview/abc'
  for (const [path, want] of [['/cart?x=1#top', prefix + '/cart?x=1#top'], ['../b',prefix + '/products/b'], [prefix + '/x',prefix + '/x'], ['//other.test/x','//other.test/x'], ['https://shop.test/x','https://shop.test/x']]) {
    assert.equal(scopeURL(path, base, prefix), want)
  }
  assert.equal(logicalPath(new URL(base + '?v=2'), prefix), '/products/a/?v=2')
})
