// The platform checkout page (architecture §7.3): the Go shell renders #merqa-checkout with the page
// data in data-config and a loading skeleton; this replaces the skeleton with the page.
import { render } from 'preact'

import './checkout.css'
import { PurchaseCheckout } from '../purchase/Checkout'
import { translator } from '../strings'
import { policies } from '../ui/policies'
import { App } from './App'
import { createStore, type PageConfig } from './store'
// Last: the card layout is drawn over every sheet above.
import './cards.css'

const root = document.getElementById('merqa-checkout')
if (root) {
  const config = JSON.parse(root.dataset.config || '{}') as PageConfig
  // The server's skeleton stays on screen until the cart answers (App draws the same markup).
  const skeleton = root.querySelector('.merqa-co-skeleton')?.outerHTML || ''
  root.textContent = ''
  policies(translator(config.strings))
  const query = new URLSearchParams(window.location.search)
  if (!config.preview && !config.pay && query.has('purchase_plan')) {
    render(<PurchaseCheckout config={config} root={root} query={query} skeleton={skeleton} />, root)
  } else {
    render(<App store={createStore(config)} root={root} skeleton={skeleton} />, root)
  }
}
