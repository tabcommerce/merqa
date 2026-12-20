// @vitest-environment jsdom
// The footer is one server element that follows the page from view to view (checkout, payment, result): what is in it,
// the privacy button and its handler included, is never drawn anew.
import { h, render } from 'preact'
import { act } from 'preact/test-utils'
import { afterEach, expect, test, vi } from 'vitest'
import { FooterSlot } from './footer'

afterEach(() => { document.body.replaceChildren() })

test('the policy row and its privacy button move with the page, working and in place', () => {
  document.body.innerHTML = '<main></main><footer class="merqa-co-footer"><nav><ul class="merqa-co-footer__links"><li><a href="/policies/terms-of-service">Terms</a></li><li data-merqa-consent-entry><button type="button">Privacy settings</button></li></ul></nav></footer><div data-merqa-consent-controls><dialog open></dialog></div>'
  const main = document.querySelector('main')!
  const button = document.querySelector('button')!
  const panel = document.querySelector('dialog')!
  const open = vi.fn()
  button.addEventListener('click', open)
  for (const view of ['form', 'done']) {
    act(() => render(h('section', { key: view }, h(FooterSlot, {})), main))
    expect(main.querySelector('.merqa-co-footer__links > li:last-child > button')).toBe(button)
    button.click()
  }
  expect(open).toHaveBeenCalledTimes(2)
  expect(main.contains(panel)).toBe(false)
  expect(panel.open).toBe(true)
  act(() => render(null, main))
  expect(document.body.contains(button)).toBe(true)
})
