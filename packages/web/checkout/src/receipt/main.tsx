// The platform thank-you page and cart recovery (receipt.js): the Go shell renders #merqa-checkout with
// the page data in data-config and a loading skeleton; this replaces the skeleton with the page.
import { render } from 'preact'

import { RecoverCart } from '../page/RecoverCart'
import { translator } from '../strings'
import { policies } from '../ui/policies'
import { App } from './App'
import { createStore, type ReceiptConfig } from './store'

const root = document.getElementById('merqa-checkout')
if (root) {
  const config = JSON.parse(root.dataset.config || '{}') as ReceiptConfig
  // The server's skeleton stays on screen until the order answers (App draws the same markup).
  const skeleton = root.querySelector('.merqa-co-skeleton')?.outerHTML || ''
  root.replaceChildren()
  policies(translator(config.strings))
  if (config.recovery_id) {
    const token = new URLSearchParams(window.location.hash.slice(1)).get('token') || ''
    history.replaceState(null, '', window.location.pathname + window.location.search)
    root.classList.remove('merqa-co--two_columns')
    root.classList.add('merqa-co--one_column')
    root.setAttribute('aria-busy', 'false')
    render(<RecoverCart config={{ ...config, market: config.market || '', locale_code: config.locale_code || '', prefix: config.prefix || '', strings: config.strings || {} }} token={/^[a-f0-9]{64}$/.test(token) ? token : ''} />, root)
  } else {
    render(<App store={createStore(config, new URLSearchParams(window.location.search).get('key') || '')} root={root} skeleton={skeleton} />, root)
  }
}
