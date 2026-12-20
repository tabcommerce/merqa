// @vitest-environment jsdom
// The footer is one server element that follows the page from view to view (checkout, payment, result) and is never drawn
// anew. Its one button opens the policies as a modal; the dialog stays where the server put it.
import { h, render } from 'preact'
import { act } from 'preact/test-utils'
import { expect, test, vi } from 'vitest'

test('the footer moves with the page and its button opens the policies, before and in every view', async () => {
  document.body.innerHTML = '<main></main><footer class="merqa-co-footer"><ul><li><button type="button">Terms and policies</button></li><li><a href="/withdrawal">Withdraw</a></li></ul></footer><dialog id="merqa-policies"></dialog>'
  const main = document.querySelector('main')!, button = document.querySelector('button')!, footer = document.querySelector('footer')!
  const dialog = document.querySelector('dialog')!
  const showModal = dialog.showModal = vi.fn()
  const { FooterSlot } = await import('./footer')
  // Cart recovery draws no slot: the footer stays under the page and works there.
  button.click()
  expect(showModal).toHaveBeenCalledTimes(1)
  const views: string[] = []
  for (const view of ['form', 'done']) {
    act(() => render(h('section', { key: view }, h(FooterSlot, {})), main))
    expect(main.querySelector('section > .merqa-co-footer-slot > footer')).toBe(footer)
    // A later draw of the same view leaves it alone: whatever holds the focus keeps it.
    button.focus()
    act(() => render(h('section', { key: view, title: 'again' }, h(FooterSlot, {})), main))
    expect(document.activeElement).toBe(button)
    button.click()
    views.push(view)
  }
  expect(showModal).toHaveBeenCalledTimes(1 + views.length)
  expect(dialog.parentElement).toBe(document.body)
  act(() => render(null, main))
  expect(footer.parentElement).toBe(document.body)
})

test('a page without policies has nothing to open', async () => {
  document.body.innerHTML = '<main></main>'
  vi.resetModules()
  const { FooterSlot } = await import('./footer')
  const main = document.querySelector('main')!
  act(() => render(h(FooterSlot, {}), main))
  act(() => render(null, main))
  expect(document.body.innerHTML).toBe('<main></main>')
})
