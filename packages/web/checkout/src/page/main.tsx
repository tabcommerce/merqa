// The platform checkout page (architecture §7.3): the Go shell renders #merqa-checkout with the page
// data in data-config and a loading skeleton; this replaces the skeleton with the page.
import { render } from 'preact'

import './checkout.css'
import { App } from './App'
import { createStore, type PageConfig } from './store'

const root = document.getElementById('merqa-checkout')
if (root) {
  const config = JSON.parse(root.dataset.config || '{}') as PageConfig
  // The server's skeleton stays on screen until the cart answers (App draws the same markup).
  const skeleton = root.querySelector('.merqa-co-skeleton')?.outerHTML || ''
  root.textContent = ''
  render(<App store={createStore(config)} root={root} skeleton={skeleton} />, root)
}
