export type View =
  | { name: 'home' }
  | { name: 'downloads' }
  /** id: one subscription's own page (its purchase contract), or the list without one. */
  | { name: 'subscriptions'; id?: string }
  | { name: 'orders'; page: number }
  /** id: the order number the customer sees (order-numbers.md). */
  | { name: 'order'; id: string }
  | { name: 'addresses'; editing: 'billing' | 'shipping' | null }
  | { name: 'profile' }
  | { name: 'wishlist' }
  | { name: 'unknown' }

/** parse maps a location under the market prefix to its view. */
export function parse(pathname: string, search: string, prefix: string): View {
  const base = prefix + '/account'
  if (pathname === base || pathname === base + '/login' || pathname === base + '/register') return { name: 'home' }
  if (!pathname.startsWith(base + '/') || pathname.endsWith('/') || pathname.includes('//')) return { name: 'unknown' }
  const [endpoint, value, ...more] = pathname.slice(base.length + 1).split('/')
  if (more.length) return { name: 'unknown' }
  switch (endpoint) {
    case 'orders': {
      if (value) return /^[A-Za-z0-9-]{0,10}[0-9]{1,20}[A-Za-z0-9-]{0,10}$/.test(value) ? { name: 'order', id: value } : { name: 'unknown' }
      const params = new URLSearchParams(search)
      if (params.get('view') === 'downloads') return { name: 'downloads' }
      if (params.get('view') === 'subscriptions') {
        const id = params.get('subscription')
        if (id === null) return { name: 'subscriptions' }
        return /^[A-Za-z0-9-]{1,64}$/.test(id) ? { name: 'subscriptions', id } : { name: 'unknown' }
      }
      const page = params.get('page') ?? '1'
      return /^[1-9][0-9]{0,3}$/.test(page) ? { name: 'orders', page: Number(page) } : { name: 'unknown' }
    }
    case 'addresses':
      if (!value) return { name: 'addresses', editing: null }
      return value === 'billing' || value === 'shipping' ? { name: 'addresses', editing: value } : { name: 'unknown' }
    case 'profile':
    case 'wishlist':
      if (!value) return { name: endpoint }
  }
  return { name: 'unknown' }
}

/** href is the address of a view under the market prefix. */
export function href(view: View, prefix: string): string {
  const base = prefix + '/account'
  switch (view.name) {
    case 'downloads': return base + '/orders?view=downloads'
    case 'subscriptions':
      return `${base}/orders?view=subscriptions` + (view.id ? `&subscription=${encodeURIComponent(view.id)}` : '')
    case 'orders':
      return view.page > 1 ? `${base}/orders?page=${view.page}` : `${base}/orders`
    case 'order':
      return `${base}/orders/${encodeURIComponent(view.id)}`
    case 'addresses':
      return view.editing ? `${base}/addresses/${view.editing}` : `${base}/addresses`
    case 'profile':
      return `${base}/profile`
    case 'wishlist':
      return `${base}/wishlist`
    default:
      return base
  }
}

/** pageKey is which page a view is: the dialogs of Profile and the subscriptions of one list stay on theirs. */
export function pageKey(view: View): string {
  switch (view.name) {
    case 'home': return 'orders 1'
    case 'orders': return `orders ${view.page}`
    case 'order': return `order ${view.id}`
    case 'addresses': return 'profile'
    default: return view.name
  }
}

/** Views that need a signed-in customer. */
export function signedInOnly(view: View): boolean {
  return view.name === 'subscriptions' || view.name === 'orders' || view.name === 'order' || view.name === 'addresses' || view.name === 'profile' || view.name === 'wishlist'
}

/** safeReturn is target when it is a path on this site, else null (no open redirects). */
export function safeReturn(target: string | null | undefined): string | null {
  if (!target || target.length > 2048 || !target.startsWith('/') || target.startsWith('//') || /[\\\r\n\t]/.test(target)) return null
  try {
    const u = new URL(target, 'https://same.invalid')
    return u.origin === 'https://same.invalid' ? target : null
  } catch {
    return null
  }
}
