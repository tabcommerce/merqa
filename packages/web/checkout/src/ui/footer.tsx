// The store's policies and privacy notice (server markup, .merqa-co-footer) always close the main
// column: the page moves them there. While it loads, the server skeleton draws their shape there
// and checkout.css hides the server copy, so it never sits across the column split.
import { useEffect, useRef } from 'preact/hooks'

const footer = () => (typeof document === 'undefined' ? null : document.querySelector('.merqa-co-footer'))

export function FooterSlot() {
  const slot = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const el = footer()
    if (!el || !slot.current) return
    slot.current.append(el)
    // The next view's slot takes it: give it back to the page before this one goes.
    return () => { document.body.append(el) }
  }, [])
  return <div ref={slot} class="merqa-co-footer-slot" />
}
