import { Banner } from '@project-w/storefront-ui'
import { CircleAlert, CircleCheck, CircleX, Clock, ImageIcon, type LucideIcon, Package, RotateCcw, Truck } from 'lucide-react'
import { useCallback, useEffect, useRef, useState, useSyncExternalStore } from 'react'

import { ApiError, errorText, type OrderPreview, type ShipmentState } from './api'
import { useApp } from './context'

export type Load<T> = { data: T | null; error: unknown; loading: boolean; reload: () => void }

/** useLoad runs fetch on mount and when deps change, keeping the last answer for the latest call only. */
export function useLoad<T>(fetch: () => Promise<T>, deps: unknown[]): Load<T> {
  const [state, setState] = useState<{ data: T | null; error: unknown; loading: boolean }>({ data: null, error: null, loading: true })
  const seq = useRef(0)
  const run = useCallback(() => {
    const mine = ++seq.current
    setState((s) => ({ ...s, loading: true, error: null }))
    fetch().then(
      (data) => mine === seq.current && setState({ data, error: null, loading: false }),
      (error) => mine === seq.current && setState({ data: null, error, loading: false }),
    )
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, deps)
  useEffect(run, [run])
  return { ...state, reload: run }
}

/** LoadError is a failed load: retry for the store or network, a plain message otherwise. */
export function LoadError({ error, onRetry }: { error: unknown; onRetry: () => void }) {
  const { t } = useApp()
  if (error instanceof ApiError && error.code === 'sign_in_required') return null
  const retryable = !(error instanceof ApiError) || error.retryable
  // One sentence by the error's class (network, the store, a refusal…), never the server's text.
  return <Banner tone="critical" title={errorText(error, t)} action={retryable ? { content: t('account.retry'), onAction: onRetry } : undefined} />
}

/** Img fades in once loaded (a cached image shows at once). */
export function Img({ src, alt }: { src: string; alt: string }) {
  const [loaded, setLoaded] = useState(false)
  const ref = useCallback((el: HTMLImageElement | null) => {
    if (el?.complete && el.naturalWidth) setLoaded(true)
  }, [])
  return <img ref={ref} src={src} alt={alt} loading="lazy" className={loaded ? 'is-loaded' : undefined} onLoad={() => setLoaded(true)} />
}

/** Thumb is a product image, or a quiet frame without one; quantity shows as a count bubble. */
export function Thumb({ src, alt, quantity, size = 'medium' }: { src: string; alt: string; quantity?: number; size?: 'small' | 'medium' }) {
  return (
    <span className={`merqa-ac-thumb merqa-ac-thumb--${size}`}>
      {src ? <Img src={src} alt={alt} /> : <ImageIcon size={18} aria-hidden="true" />}
      {quantity && quantity > 1 ? <span className="merqa-ac-thumb__count" aria-label={`× ${quantity}`}>{quantity}</span> : null}
    </span>
  )
}

/** Preview the order in up to three tiles, reserving the last for a count when more items follow. */
export function Thumbs({ items, total }: { items: OrderPreview[]; total: number }) {
  const units = (list: OrderPreview[]) => list.reduce((n, i) => n + i.quantity, 0)
  const first = items.slice(0, 3)
  const shown = first.length === 3 && total > units(first) ? first.slice(0, 2) : first
  const rest = total - units(shown)
  return (
    <span className="merqa-ac-thumbs">
      {shown.length ? shown.map((item, i) => (
        <span key={i} className="merqa-ac-thumbs__tile">
          {item.image ? <Img src={item.image} alt={item.name} /> : <ImageIcon size={20} aria-hidden="true" />}
        </span>
      )) : <span className="merqa-ac-thumbs__tile"><ImageIcon size={20} aria-hidden="true" /></span>}
      {shown.length > 0 && rest > 0 ? <span className="merqa-ac-thumbs__tile merqa-ac-thumbs__more" aria-hidden="true">+{rest}</span> : null}
    </span>
  )
}

export function useTitle(title: string) {
  const { config } = useApp()
  useEffect(() => {
    document.title = `${title} · ${config.shop_name}`
  }, [title, config.shop_name])
}

const STATUS_ICONS: Record<string, [LucideIcon, string]> = {
  pending: [Clock, 'attention'], 'on-hold': [Clock, 'attention'], failed: [CircleAlert, 'critical'],
  processing: [Package, ''], completed: [CircleCheck, 'success'], cancelled: [CircleX, ''], refunded: [RotateCcw, ''],
}

/** The width under which the page takes its phone layout (styles.css uses the same 40rem). */
const NARROW = '(max-width: 40rem)'

/** useNarrow is whether the page has its phone layout, following the window as it resizes. */
export function useNarrow(): boolean {
  return useSyncExternalStore(
    (change) => {
      const query = window.matchMedia(NARROW)
      query.addEventListener('change', change)
      return () => query.removeEventListener('change', change)
    },
    () => window.matchMedia(NARROW).matches,
  )
}

/** StateLine is a state as a small icon and words, no coloured pill; quiet ones sit beside a heavier name. */
export function StateLine({ icon: Icon, tone, label, quiet }: { icon: LucideIcon; tone?: string; label: string; quiet?: boolean }) {
  return (
    <span className={'merqa-ac-status-line' + (tone ? ' merqa-ac-status-line--' + tone : '') + (quiet ? ' merqa-ac-status-line--quiet' : '')}>
      <Icon size={quiet ? 14 : 16} strokeWidth={1.75} aria-hidden="true" />
      {label}
    </span>
  )
}

/** StatusLine is an order's status as Shopify shows it on order cards. */
export function StatusLine({ status, label, shipping }: { status: string; label: string; shipping: ShipmentState }) {
  const [icon, tone] = status === 'processing' && shipping !== 'none' ? [Truck, ''] : STATUS_ICONS[status] ?? [Package, '']
  return <StateLine icon={icon} tone={tone} label={label} />
}

/** A parcel's state: on its way, or still being packed. */
export function ParcelState({ shipped, label }: { shipped: boolean; label: string }) {
  return <StateLine icon={shipped ? Truck : Package} label={label} quiet />
}

const RETURN_ICONS: Record<string, [LucideIcon, string]> = {
  open: [RotateCcw, 'attention'], partially_received: [RotateCcw, 'attention'], received: [CircleCheck, 'success'], closed: [CircleCheck, ''], cancelled: [CircleX, ''],
}

/** A return's state, in the order cards' icons and tones. */
export function ReturnState({ status, label }: { status: string; label: string }) {
  const [icon, tone] = RETURN_ICONS[status] ?? [RotateCcw, '']
  return <StateLine icon={icon} tone={tone} label={label} quiet />
}
