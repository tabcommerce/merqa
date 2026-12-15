import type { ReactNode } from 'react'

import { cn } from './cn'

/** A main column with an optional one-third column beside it. */
export function Layout({ children }: { children: ReactNode }) {
  return <div className="loom-Layout">{children}</div>
}

Layout.Section = function Section({ children, variant }: { children: ReactNode; variant?: 'oneThird' }) {
  return <div className={cn('loom-Layout__Section', variant && 'loom-Layout__Section--oneThird')}>{children}</div>
}
