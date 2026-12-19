import { useSignal } from '@preact/signals'
import { useEffect } from 'preact/hooks'

/** A media query, followed while the component is on the page. */
export function useQuery(query: MediaQueryList | null) {
  const matches = useSignal(Boolean(query?.matches))
  useEffect(() => {
    if (!query) return
    const on = () => { matches.value = query.matches }
    query.addEventListener('change', on)
    return () => query.removeEventListener('change', on)
  }, [])
  return matches
}
