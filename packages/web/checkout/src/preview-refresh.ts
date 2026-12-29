// Theme editor previews of a trusted platform page (checkout-layout.md and
// customer-account-pages.md "Editor"): after a change the page updates in
// place instead of reloading, so it never flashes its loading skeleton. It
// asks for itself again with the overlay sequence (409 until the preview has
// that overlay), takes the brand style, the header's shop link and class, the
// theme's card layout and the page config from the answer, and the app re-renders with the new config.
// The checkout and the account center each carry this file (they are separate
// bundles with no shared package).

type Fetch = (input: string, init: RequestInit) => Promise<Response>
type Wait = (ms: number) => Promise<void>

const ATTEMPTS = 20

/** The refreshed page's HTML, waiting while the overlay is pending; null when it cannot be had. */
export async function fetchRefreshed(url: string, fetcher: Fetch = (u, i) => fetch(u, i), wait: Wait = (ms) => new Promise((r) => setTimeout(r, ms))): Promise<string | null> {
  for (let attempt = 1; attempt <= ATTEMPTS; attempt++) {
    let response: Response
    try {
      response = await fetcher(url, { credentials: 'same-origin', cache: 'no-store' })
    } catch {
      return null
    }
    if (response.ok) return response.text()
    if (response.status !== 409) return null
    await wait(Math.min(100 * attempt, 400))
  }
  return null
}

/**
 * The fetched page with its style elements and style attributes renamed, so
 * parsing it applies no style: DOMParser documents inherit this page's style
 * policy (nonce-only), and the fresh page's styles carry another nonce, so
 * parsing them as they are reports a violation on every refresh. The page is
 * html/template output: "<" and ">" in text and attribute values are escaped,
 * so a tag runs to the first ">" and "<style" can only be an element.
 */
export function inertPage(html: string): string {
  return html
    .replace(/<(\/?)style\b/gi, (_, close: string) => (close ? '</script' : '<script type="text/plain" data-merqa-style'))
    .replace(/<[a-z][^>]*>/gi, (tag) => tag.replace(/(\s)style=/gi, '$1data-merqa-style='))
}

const restyled = (html: string) => html.replace(/(\s)data-merqa-style=/g, '$1style=')

export type ShellSelectors = { root: string; header: string; shop: string }

/** The checkout family's parts (checkout.html): the page root with its config, the header, the shop link. */
export const CHECKOUT_SHELL: ShellSelectors = { root: '#merqa-checkout', header: '.merqa-co-header', shop: '.merqa-co-shop' }

/** The body class of the theme's card layout (page/cards.css). */
const CARDS = 'merqa-co-body--cards'

/**
 * Refreshes the page's server-drawn parts from `url` and returns the new
 * page config for the app, or null (the caller then reloads the page).
 */
export async function refreshShell<T>(url: string, selectors: ShellSelectors, doc: Document = document): Promise<T | null> {
  const html = await fetchRefreshed(url)
  if (html === null) return null
  const fresh = new DOMParser().parseFromString(inertPage(html), 'text/html')
  const root = fresh.querySelector<HTMLElement>(selectors.root)
  if (!root?.dataset.config) return null
  let config: T
  try {
    config = JSON.parse(root.dataset.config) as T
  } catch {
    return null
  }
  // The brand variables: the existing nonce'd style keeps its nonce and takes the new rules.
  const style = doc.querySelector('head style[nonce]')
  const freshStyle = fresh.querySelector('head script[data-merqa-style][nonce]')
  if (style && freshStyle) style.textContent = freshStyle.textContent
  // The layout's class alone: the body's other classes belong to the page and whatever else runs on it.
  doc.body.classList.toggle(CARDS, fresh.body.classList.contains(CARDS))
  // The header: its alignment class, and the shop link (logo or name). Anything the app draws into it stays.
  const header = doc.querySelector(selectors.header)
  const freshHeader = fresh.querySelector(selectors.header)
  if (header && freshHeader) {
    // The editor's own marks (merqa-pv-selected, merqa-pv-hovered) stay on.
    const marks = [...header.classList].filter((c) => c.startsWith('merqa-pv-'))
    header.className = freshHeader.className
    header.classList.add(...marks)
    // Through the CSSOM: setting a style attribute is refused by the page's style policy.
    const value = freshHeader.getAttribute('data-merqa-style')
    if (value === null) header.removeAttribute('style')
    else (header as HTMLElement).style.cssText = value
    const shop = header.querySelector(selectors.shop)
    const freshShop = freshHeader.querySelector(selectors.shop)
    if (shop && freshShop && shop.outerHTML !== restyled(freshShop.outerHTML)) {
      const next = doc.importNode(freshShop, true) as HTMLElement
      for (const el of [next, ...next.querySelectorAll<HTMLElement>('[data-merqa-style]')]) {
        const css = el.getAttribute('data-merqa-style')
        if (css === null) continue
        el.removeAttribute('data-merqa-style')
        el.style.cssText = css
      }
      shop.replaceWith(next)
    }
  }
  return config
}

/**
 * Lets the editor bridge update this preview in place after editor changes:
 * it calls `window.__merqaShellRefresh(url)` (url carries the overlay sequence)
 * and reports `page-refreshed` itself, or reloads the page when this answers
 * false. The page holds no editor messaging of its own (the bridge's port is
 * the only channel, architecture §4.4).
 */
export function startLiveRefresh<T>(selectors: ShellSelectors, apply: (config: T) => void): void {
  ;(window as { __merqaShellRefresh?: (url: string) => Promise<boolean> }).__merqaShellRefresh = async (url: string) => {
    const scoped = shellRefreshURL(url, location.origin + location.pathname)
    if (!scoped) return false
    const next = await refreshShell<T>(scoped, selectors)
    if (next === null) return false
    apply(next)
    return true
  }
}

/** Refresh only the current shell. The bridge preserves the capability path. */
export function shellRefreshURL(input: string, page: string): string | null {
  return input.split('?')[0] === page ? input : null
}
