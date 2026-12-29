import { ActionList, Empty, Popover, setKitWords, ToastProvider, useToast } from '@project-w/storefront-ui'
import { ChevronDown } from 'lucide-react'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'

import { type Account, createApi, errorText, performSignOut } from './api'
import type { Config } from './config'
import { Ctx, type AppContext, useApp } from './context'
import { href, pageKey, parse, signedInOnly, type View } from './routes'
import { sampleApi } from './sample'
import { kitWords, translator } from './strings'
import { PageSkeleton } from './skeletons'
import { useNarrow } from './ui'
import { DownloadsPage } from './views/Downloads'
import { AuthView } from './views/Auth'
import { OrdersView } from './views/Orders'
import { OrderView } from './views/Order'
import { ProfileView } from './views/Profile'
import { SubscriptionsView } from './views/Subscriptions'
import { WishlistView } from './views/Wishlist'

export function App({ config }: { config: Config }) {
  const t = useMemo(() => {
    setKitWords(kitWords(config.strings))
    return translator(config.strings, config.locale_code || config.locale)
  }, [config.strings, config.locale_code, config.locale])
  const [location, setLocation] = useState(() => ({ pathname: window.location.pathname, search: window.location.search }))
  const [account, setAccount] = useState<Account | null>(null)
  const [loadError, setLoadError] = useState<unknown>(null)
  const [signedOutNotice, setSignedOutNotice] = useState(false)
  const signedIn = useRef(false)
  signedIn.current = Boolean(account?.signed_in)

  const api = useMemo(() => {
    if (config.preview) return sampleApi(new URLSearchParams(window.location.search).get('__merqa_scenario') !== 'signed-out')
    return createApi(config, {
      onSignedOut: () => {
        setSignedOutNotice(true)
        setAccount((a) => (a ? { ...a, signed_in: false, customer: null, company_locations: undefined } : a))
      },
    })
  }, [config])

  const loadState = useCallback(() => {
    setLoadError(null)
    api.state().then(setAccount, setLoadError)
  }, [api])
  useEffect(loadState, [loadState])

  const navigate = useCallback((to: string, opts: { replace?: boolean } = {}) => {
    const url = new URL(to, window.location.href)
    // The subscription document alone permits Stripe. Cross this boundary with a fresh CSP.
    const isSubscriptions = (u: Location | URL) => parse(u.pathname, u.search, config.prefix).name === 'subscriptions'
    if (!config.preview && isSubscriptions(window.location) !== isSubscriptions(url)) {
      if (opts.replace) window.location.replace(url)
      else window.location.assign(url)
      return
    }
    if (opts.replace) window.history.replaceState(null, '', url)
    else window.history.pushState(null, '', url)
    setLocation({ pathname: url.pathname, search: url.search })
    if (!opts.replace) window.scrollTo(0, 0)
  }, [config.prefix, config.preview])

  useEffect(() => {
    const pop = () => setLocation({ pathname: window.location.pathname, search: window.location.search })
    window.addEventListener('popstate', pop)
    // Links to account addresses (and a signed-in customer's wishlist) route here; sign-out and the rest of the store load normally.
    const click = (e: MouseEvent) => {
      if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return
      const a = (e.target as Element | null)?.closest?.('a[href]') as HTMLAnchorElement | null
      if (!a || a.target || a.hasAttribute('download') || a.origin !== window.location.origin) return
      const target = parse(a.pathname, a.search, config.prefix).name
      // A guest's wishlist is the theme's page (kept in the browser): load it.
      if (target === 'unknown' || (target === 'wishlist' && !signedIn.current)) return
      e.preventDefault()
      navigate(a.pathname + a.search)
    }
    document.addEventListener('click', click)
    return () => {
      window.removeEventListener('popstate', pop)
      document.removeEventListener('click', click)
    }
  }, [config.prefix, navigate])

  // The theme editor's preview: the editor bridge selects the regions and blocks marked for it
  // (the header is the server's, or the navigation bar under a theme header), follows the page and refreshes it.
  useEffect(() => {
    if (config.preview) document.querySelector('.merqa-ac-header')?.setAttribute('data-merqa-section', 'header')
  }, [config.preview])

  useEffect(() => {
    document.getElementById('merqa-account')?.setAttribute('aria-busy', account ? 'false' : 'true')
  }, [account])

  if (!account) {
    return (
      <main className="merqa-ac-page">
        {loadError ? (
          <Empty heading={errorText(loadError, t)} action={{ content: t('account.retry'), onAction: loadState }} />
        ) : (
          <PageSkeleton page={skeletonFor(parse(location.pathname, location.search, config.prefix))} />
        )}
      </main>
    )
  }

  const ctx: AppContext = {
    config, t, api, account, location, navigate,
    setAccount: (a) => {
      setSignedOutNotice(false)
      setAccount(a)
    },
  }
  return (
    <Ctx.Provider value={ctx}>
      {/* Results of what the customer did show as toasts, as in the Admin. */}
      <ToastProvider>
        <Navigation />
        <Router signedOutNotice={signedOutNotice} />
      </ToastProvider>
    </Ctx.Provider>
  )
}

/** The loading shape for an address before the account state answers. */
function skeletonFor(view: View): 'auth' | 'orders' | 'order' | 'profile' | 'wishlist' | 'downloads' | 'other' {
  if (view.name === 'home') return 'auth'
  if (view.name === 'downloads') return 'downloads'
  if (view.name === 'order') return 'order'
  if (view.name === 'orders') return 'orders'
  if (view.name === 'addresses' || view.name === 'profile') return 'profile'
  if (view.name === 'wishlist') return 'wishlist'
  return 'other'
}

/** The section a view belongs to, for the navigation's current link. */
function section(view: View): 'downloads' | 'subscriptions' | 'orders' | 'wishlist' | 'profile' | null {
  if (view.name === 'downloads') return 'downloads'
  if (view.name === 'subscriptions') return 'subscriptions'
  if (view.name === 'home' || view.name === 'orders' || view.name === 'order') return 'orders'
  if (view.name === 'wishlist') return 'wishlist'
  if (view.name === 'addresses' || view.name === 'profile') return 'profile'
  return null
}

/**
 * Navigation lives in the shell's header (or in the bar under the theme's
 * header): Shop, Orders, Profile, the theme's extra links and the account
 * menu, as on Shopify's customer accounts. On a phone the links move into the
 * account menu, so none hides off the edge of the header, and the menu's
 * button names the section on screen: a bare initial would not say it leads anywhere.
 */
function Navigation() {
  const { config, t, api, account, setAccount, navigate, location } = useApp()
  const [menu, setMenu] = useState(false)
  const narrow = useNarrow()
  const toast = useToast()
  const slot = document.getElementById('merqa-account-nav')
  if (!slot) return null
  const current = section(parse(location.pathname, location.search, config.prefix))
  const signOut = () => {
    setMenu(false)
    void performSignOut(
      api,
      setAccount,
      navigate,
      (content) => toast.show({ tone: 'critical', content }),
      t,
      href({ name: 'home' }, config.prefix),
    )
  }
  const names = { downloads: 'downloads', subscriptions: 'subscriptions.title', orders: 'account.orders', wishlist: 'account.wishlist', profile: 'account.profile_nav' }
  const here = t(current ? names[current] : 'account.nav')
  const c = account.customer
  const initial = (c?.first_name || c?.display_name || c?.email || '?').trim().charAt(0).toUpperCase()
  const link = (to: string, label: string, active: boolean) => (
    <a className={'merqa-ac-nav__link' + (active ? ' is-current' : '')} href={to} aria-current={active ? 'page' : undefined}>{label}</a>
  )
  const go = (to: string) => () => { setMenu(false); navigate(to) }
  const menuItems = [
    ...(narrow ? [
      { content: t('account.nav_shop'), url: config.home_url },
      { content: t('account.orders'), onAction: go(href({ name: 'orders', page: 1 }, config.prefix)), active: current === 'orders' },
    ] : []),
    ...(account.has_downloads ? [{ content: t('downloads'), onAction: go(href({ name: 'downloads' }, config.prefix)), active: narrow && current === 'downloads' }] : []),
    { content: t('subscriptions.title'), onAction: go(href({ name: 'subscriptions' }, config.prefix)), active: narrow && current === 'subscriptions' },
    { content: t('account.profile_nav'), onAction: go(href({ name: 'profile' }, config.prefix)), active: narrow && current === 'profile' },
    { content: t('account.wishlist'), onAction: go(href({ name: 'wishlist' }, config.prefix)), active: narrow && current === 'wishlist' },
    ...(narrow ? config.links.map((l) => ({ content: l.label, url: l.url })) : []),
    { content: t('account.logout'), onAction: signOut },
  ]
  return createPortal(
    <nav className={'merqa-ac-nav' + (account.signed_in && c ? ' merqa-ac-nav--menu' : '')} aria-label={t('account.nav')}>
      <div className="merqa-ac-nav__links">
        {link(config.home_url, t('account.nav_shop'), false)}
        {account.signed_in ? link(href({ name: 'orders', page: 1 }, config.prefix), t('account.orders'), current === 'orders') : null}
        {account.signed_in && account.has_downloads ? link(href({ name: 'downloads' }, config.prefix), t('downloads'), current === 'downloads') : null}
        {account.signed_in ? link(href({ name: 'subscriptions' }, config.prefix), t('subscriptions.title'), current === 'subscriptions') : null}
        {account.signed_in ? link(href({ name: 'wishlist' }, config.prefix), t('account.wishlist'), current === 'wishlist') : null}
        {account.signed_in ? link(href({ name: 'profile' }, config.prefix), t('account.profile_nav'), current === 'profile') : null}
        {account.signed_in ? config.links.map((l) => <a key={l.url} className="merqa-ac-nav__link" href={l.url}>{l.label}</a>) : null}
      </div>
      {account.signed_in && c ? (
        <Popover
          active={menu}
          onClose={() => setMenu(false)}
          preferredAlignment="right"
          activator={narrow ? (
            <button type="button" className="merqa-ac-menu-button" aria-label={`${here} · ${t('account.menu')}`} aria-expanded={menu} onClick={() => setMenu((m) => !m)}>
              <span className="merqa-ac-menu-button__initial" aria-hidden="true">{initial}</span>
              <span className="merqa-ac-menu-button__here">{here}</span>
              <ChevronDown size={16} strokeWidth={1.75} aria-hidden="true" />
            </button>
          ) : (
            <button type="button" className="merqa-ac-avatar" aria-label={t('account.menu')} aria-expanded={menu} onClick={() => setMenu((m) => !m)}>
              <span aria-hidden="true">{initial}</span>
            </button>
          )}
        >
          <div className="merqa-ac-menu__who">
            <span className="merqa-ac-menu__name">{[c.first_name, c.last_name].filter(Boolean).join(' ') || c.display_name}</span>
            <span className="merqa-ac-menu__email">{c.email}</span>
          </div>
          <ActionList items={menuItems} />
        </Popover>
      ) : null}
    </nav>,
    slot,
  )
}

function Router({ signedOutNotice }: { signedOutNotice: boolean }) {
  const { config, account, location, t } = useApp()
  const view = parse(location.pathname, location.search, config.prefix)
  const mainRef = useRef<HTMLElement>(null)
  // Which page is on screen: a new one replays its entrance and takes the focus, a dialog's address or a filter does not.
  const page = view.name === 'downloads' ? `downloads ${account.customer?.id ?? 'guest'}` : view.name === 'unknown' ? 'unknown' : account.signed_in ? pageKey(view) : 'sign in'
  const shown = useRef(page)

  useEffect(() => {
    if (shown.current === page) return
    shown.current = page
    // Signing in puts the focus in its own field.
    if (page === 'sign in') return
    const from = document.activeElement
    const focusHeading = () => {
      const root = mainRef.current
      if (!root) return false
      const target = root.querySelector<HTMLElement>('h1') ?? (root.firstElementChild?.classList.contains('loom-Empty') ? root : null)
      if (!target) return false
      if (!target.hasAttribute('tabindex')) target.tabIndex = -1
      target.focus()
      return true
    }
    if (focusHeading()) return
    const root = mainRef.current
    if (!root) return
    const observer = new MutationObserver(() => {
      // The customer moved on while the page was loading: the focus stays where they put it.
      const at = document.activeElement
      if ((at && at !== document.body && at !== from) || focusHeading()) observer.disconnect()
    })
    observer.observe(root, { childList: true, subtree: true })
    return () => observer.disconnect()
  }, [page])

  if (view.name === 'unknown') {
    return (
      <main ref={mainRef} tabIndex={-1} className="merqa-ac-page">
        <Empty heading={t('account.not_found')} action={{ content: t('account.orders'), url: href({ name: 'home' }, config.prefix) }} />
      </main>
    )
  }
  if (!account.signed_in && view.name !== 'downloads') return <AuthView createsAccounts={account.creates_accounts === true} notice={signedOutNotice && signedInOnly(view) ? t('account.signed_out') : undefined} />
  return (
    <main ref={mainRef} tabIndex={-1} className="merqa-ac-page" key={page}>
      {view.name === 'downloads' ? <DownloadsPage /> : null}
      {view.name === 'order' ? <OrderView id={view.id} /> : null}
      {view.name === 'home' ? <OrdersView page={1} /> : null}
      {view.name === 'orders' ? <OrdersView page={view.page} /> : null}
      {view.name === 'addresses' ? <ProfileView editing={view.editing} /> : null}
      {view.name === 'profile' ? <ProfileView editing={null} /> : null}
      {view.name === 'subscriptions' ? <SubscriptionsView id={view.id} /> : null}
      {view.name === 'wishlist' ? <WishlistView /> : null}
    </main>
  )
}
