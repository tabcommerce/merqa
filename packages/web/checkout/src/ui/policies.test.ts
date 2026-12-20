// @vitest-environment jsdom
// Terms and policies: the footer's button opens the modal. A short policy is in the page; a long one is fetched from the
// address the server gave when it is first shown, and keeps its plain link until its text is there.
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { t } from '../test-words'
import { policies } from './policies'

const link = '<a href="/pages/terms" target="_blank" rel="noopener">Terms of service</a>'
const page = `<main></main><footer class="merqa-co-footer"><button type="button">Terms and policies</button><a href="/withdrawal">Withdraw</a></footer>
<dialog id="merqa-policies"><form method="dialog"><button>Close</button></form><select><option>Refunds</option><option>Terms</option><option>Privacy</option></select>
<section tabindex="0"><p>Final sale.</p></section><section tabindex="0" data-src="/policy?id=7&amp;v=1">${link}</section><section tabindex="0" data-src="/policy?id=8">${link}</section></dialog>`
type Answer = Response | Error
let answers: (Answer | Promise<Answer>)[]
let fetched: ReturnType<typeof vi.fn>

const $ = <E extends HTMLElement>(selector: string) => document.querySelector<E>(selector)!
const section = (n: number) => document.querySelectorAll<HTMLElement>('section')[n]!
const settle = () => new Promise(resolve => setTimeout(resolve))
const choose = async (n: number) => { const select = $<HTMLSelectElement>('select'); select.selectedIndex = n; select.dispatchEvent(new Event('change')); await settle() }
const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })

beforeEach(() => {
  answers = []
  fetched = vi.fn(async () => { const next = await answers.shift()!; if (next instanceof Error) throw next; return next })
  vi.stubGlobal('fetch', fetched)
  document.body.innerHTML = page
  $<HTMLDialogElement>('dialog').showModal = vi.fn()
  policies(t)
})
afterEach(() => { vi.unstubAllGlobals() })

test('opening shows the chosen policy, and only a long one is fetched, once', async () => {
  $('footer button').click()
  expect($<HTMLDialogElement>('dialog').showModal).toHaveBeenCalledOnce()
  await settle()
  expect(fetched).not.toHaveBeenCalled()
  let answer!: (r: Response) => void
  answers = [new Promise(resolve => { answer = resolve })]
  await choose(1)
  expect(fetched).toHaveBeenCalledOnce()
  expect(fetched.mock.calls[0]![0]).toBe('/policy?id=7&v=1')
  // While it loads: said once, the link still there, and no second request for leaving and coming back.
  expect(section(1).getAttribute('aria-busy')).toBe('true')
  expect(section(1).querySelector('[role=status]')!.textContent).toBe(t('policy_loading'))
  expect(section(1).querySelector('a')!.getAttribute('href')).toBe('/pages/terms')
  await choose(0)
  await choose(1)
  expect(fetched).toHaveBeenCalledOnce()
  answer(json({ html: '<h2>Scope</h2><p>Orders</p>' }))
  await settle()
  expect(section(1).innerHTML).toBe('<h2>Scope</h2><p>Orders</p>')
  expect(section(1).hasAttribute('aria-busy')).toBe(false)
  await choose(0)
  await choose(1)
  expect(fetched).toHaveBeenCalledOnce()
  expect(section(2).innerHTML).toBe(link)
})

test('a long policy already chosen is fetched when the dialog opens', async () => {
  answers = [json({ html: '<p>Text</p>' })]
  $<HTMLSelectElement>('select').selectedIndex = 1
  $('footer button').click()
  await settle()
  expect(section(1).innerHTML).toBe('<p>Text</p>')
})

test('every kind of failure keeps the link and offers another try, by keyboard too', async () => {
  answers = [new Error('offline'), json({}, 500), json({ html: '' }), new Response('<html>'), json({ html: '<p>Text</p>' })]
  await choose(1)
  for (let tries = 1; tries < 5; tries++) {
    expect(section(1).querySelector('a')!.getAttribute('href')).toBe('/pages/terms')
    expect(section(1).querySelectorAll('[role=alert]')).toHaveLength(1)
    expect(section(1).querySelector('[role=status]')).toBeNull()
    expect(section(1).hasAttribute('aria-busy')).toBe(false)
    expect(section(1).textContent).toContain(t('policy_failed'))
    const retry = section(1).querySelector('button')!
    expect([retry.type, retry.textContent]).toEqual(['button', t('retry')])
    retry.focus()
    retry.click()
    // The button goes; the focus stays with the policy.
    expect(document.activeElement).toBe(section(1))
    await settle()
    expect(fetched).toHaveBeenCalledTimes(tries + 1)
  }
  expect(section(1).innerHTML).toBe('<p>Text</p>')
  expect(document.activeElement).toBe(section(1))
})

test('coming back to a policy that failed tries again', async () => {
  answers = [json({}, 503), json({ html: '<p>Text</p>' })]
  await choose(1)
  await choose(0)
  await choose(1)
  expect(section(1).innerHTML).toBe('<p>Text</p>')
})

test('a page without policies has nothing to open', () => {
  document.body.innerHTML = '<main></main>'
  expect(() => policies(t)).not.toThrow()
})
