import type { ReactNode } from 'react'

/** One column of labelled controls; a Group sets fields side by side where they fit. */
export function FormLayout({ children }: { children: ReactNode }) {
  return <div className="loom-FormLayout">{children}</div>
}

FormLayout.Group = function Group({ children, columns = 2 }: { children: ReactNode; columns?: 2 | 3 }) {
  return <div className={`loom-FormLayout__Group loom-FormLayout__Group--columns${columns}`}>{children}</div>
}
