// @vitest-environment jsdom
// The footer is one server element that follows the page from view to view (checkout, payment, result) and is never drawn
// anew. The policies' dialog stays where the server put it.
import { h, render } from 'preact'
import { act } from 'preact/test-utils'
import { expect, test, vi } from 'vitest'

test('the footer moves with the page, and its button keeps the focus', async () => {
  document.body.innerHTML = '<main></main><footer class="merqa-co-footer"><button type="button">Terms and policies</button></footer><dialog></dialog>'
  const main = document.querySelector('main')!, button = document.querySelector('button')!, footer = document.querySelector('footer')!
  const { FooterSlot } = await import('./footer')
  for (const view of ['form', 'done']) {
    act(() => render(h('section', { key: view }, h(FooterSlot, {})), main))
    expect(main.querySelector('section > .merqa-co-footer-slot > footer')).toBe(footer)
    button.focus()
    act(() => render(h('section', { key: view, title: 'again' }, h(FooterSlot, {})), main))
    expect(document.activeElement).toBe(button)
  }
  expect(document.querySelector('dialog')!.parentElement).toBe(document.body)
  act(() => render(null, main))
  expect(footer.parentElement).toBe(document.body)
})

test('a page without a footer has nothing to move', async () => {
  document.body.innerHTML = '<main></main>'
  vi.resetModules()
  const { FooterSlot } = await import('./footer')
  const main = document.querySelector('main')!
  act(() => render(h(FooterSlot, {}), main))
  act(() => render(null, main))
  expect(document.body.innerHTML).toBe('<main></main>')
})
