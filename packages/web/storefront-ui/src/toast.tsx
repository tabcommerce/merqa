import { X } from 'lucide-react'
import { createContext, useCallback, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'

import { Button } from './button'
import { cn } from './cn'
import { word } from './words'

export type ToastOptions = {
  content: ReactNode
  tone?: 'default' | 'critical'
  /** One follow-up, such as View cart. Pressing it also dismisses the toast. */
  action?: { content: ReactNode; onAction: () => void }
}

export type ToastApi = { show: (options: ToastOptions) => void }

/** `closing` keeps a dismissed toast mounted while its exit animation runs. */
type Toast = ToastOptions & { id: number; closing?: boolean }

/** Older toasts give way once this many are on screen. */
const MAX_VISIBLE = 3
/** `loom-toast-out` in toast.css runs 260ms; this is for an `animationend` that never comes (a hidden tab). */
const EXIT_FALLBACK_MS = 360

const ToastContext = createContext<ToastApi | null>(null)

/** Brief confirmation that something happened. Anything the shopper must act on is a Banner or a field's error. */
export function ToastProvider({ children }: { children: ReactNode }) {
  const [toasts, setToasts] = useState<Toast[]>([])
  const nextId = useRef(0)
  const dismiss = useCallback((id: number) => setToasts((now) => now.map((toast) => (toast.id === id ? { ...toast, closing: true } : toast))), [])
  const remove = useCallback((id: number) => setToasts((now) => now.filter((toast) => toast.id !== id)), [])
  const api = useMemo<ToastApi>(() => ({
    show: (options) => {
      const id = ++nextId.current
      setToasts((now) => {
        const next: Toast[] = [...now, { ...options, id }]
        const leaving = next.filter((toast) => !toast.closing).slice(0, -MAX_VISIBLE)
        return next.map((toast) => (leaving.includes(toast) ? { ...toast, closing: true } : toast))
      })
    },
  }), [])
  return (
    <ToastContext.Provider value={api}>
      {children}
      <ToastRegion toasts={toasts} onDismiss={dismiss} onRemove={remove} />
    </ToastContext.Provider>
  )
}

export function useToast(): ToastApi {
  const api = useContext(ToastContext)
  if (!api) throw new Error('useToast() needs a ToastProvider above it.')
  return api
}

/** Mounted even when empty: a screen reader only announces content added to a live region that already existed. */
function ToastRegion({ onDismiss, onRemove, toasts }: { onDismiss: (id: number) => void; onRemove: (id: number) => void; toasts: Toast[] }) {
  const [paused, setPaused] = useState(false)
  const [mounted, setMounted] = useState(false)
  useEffect(() => setMounted(true), [])
  if (!mounted) return null
  return createPortal(
    <section
      aria-label={word('common.notifications')}
      className="loom-ToastRegion"
      onPointerEnter={() => setPaused(true)}
      onPointerLeave={() => setPaused(false)}
      onFocus={() => setPaused(true)}
      onBlur={(event) => { if (!event.currentTarget.contains(event.relatedTarget)) setPaused(false) }}
      onKeyDown={(event) => {
        const newest = event.key === 'Escape' ? toasts.filter((toast) => !toast.closing).at(-1) : undefined
        if (newest) onDismiss(newest.id)
      }}
    >
      <ol className="loom-ToastRegion__List" aria-live="polite">
        {toasts.map((toast, i) => (
          <ToastItem
            key={toast.id}
            toast={toast}
            // The open toasts in front of this one; a closing toast keeps its step while the rest close up.
            depth={Math.min(2, toasts.slice(i + 1).filter((other) => !other.closing).length)}
            paused={paused}
            onDismiss={() => onDismiss(toast.id)}
            onRemove={() => onRemove(toast.id)}
          />
        ))}
      </ol>
    </section>,
    document.body,
  )
}

function ToastItem({ depth, onDismiss, onRemove, paused, toast }: { depth: number; onDismiss: () => void; onRemove: () => void; paused: boolean; toast: Toast }) {
  const critical = toast.tone === 'critical'
  const closing = Boolean(toast.closing)
  // Time to read it, and longer when there is something to reach or to understand.
  const remaining = useRef(toast.action || critical ? 10_000 : 5_000)
  const latest = useRef({ onDismiss, onRemove })
  latest.current = { onDismiss, onRemove }
  const itemRef = useRef<HTMLLIElement>(null)

  // Counts down only while nobody is on the toasts; pausing keeps the time already spent.
  useEffect(() => {
    if (paused || closing) return
    const startedAt = Date.now()
    const timer = window.setTimeout(() => latest.current.onDismiss(), remaining.current)
    return () => {
      window.clearTimeout(timer)
      remaining.current -= Date.now() - startedAt
    }
  }, [paused, closing])

  // Before the exit paints: out of focus order and clicks, with its height recorded so the exit can close the gap.
  useLayoutEffect(() => {
    const item = itemRef.current
    if (!closing || !item) return
    item.inert = true
    item.style.setProperty('--loom-toast-height', `${item.offsetHeight}px`)
    const timer = window.setTimeout(() => latest.current.onRemove(), EXIT_FALLBACK_MS)
    return () => window.clearTimeout(timer)
  }, [closing])

  return (
    <li
      ref={itemRef}
      className={cn('loom-Toast loom-Toast--dark', critical && 'loom-Toast--critical')}
      data-state={closing ? 'closed' : 'open'}
      data-depth={depth || undefined}
      aria-hidden={closing || undefined}
      role={critical ? 'alert' : 'status'}
      onAnimationEnd={(event) => { if (closing && event.target === event.currentTarget && event.animationName === 'loom-toast-out') onRemove() }}
    >
      <span className="loom-Toast__Content">{toast.content}</span>
      {toast.action ? (
        <Button className="loom-Toast__Action" size="micro" variant="tertiary" onClick={() => { toast.action?.onAction(); onDismiss() }}>{toast.action.content}</Button>
      ) : null}
      <Button aria-label={word('toast.dismiss')} className="loom-Toast__Dismiss" icon={<X />} size="micro" variant="tertiary" onClick={onDismiss} />
    </li>
  )
}
