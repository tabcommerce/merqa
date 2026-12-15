import type { ReactNode } from 'react'

import { Button } from './button'
import { cn } from './cn'

export type AuthPageProps = {
  className?: string
  /** The store's mark above the card. */
  logo?: ReactNode
  title: ReactNode
  description?: ReactNode
  /** The form's submit; Enter submits from any field. */
  primaryAction: { content: ReactNode; onAction: () => void; loading?: boolean }
  footer?: ReactNode
  children: ReactNode
}

/** A page outside the signed-in account: one narrow column with one filled action. */
export function AuthPage({ children, className, description, footer, logo, primaryAction, title }: AuthPageProps) {
  return (
    <main className={cn('loom-AuthPage', className)}>
      <div className="loom-AuthPage__Column">
        {logo ? <div className="loom-AuthPage__Logo">{logo}</div> : null}
        <div className="loom-Card loom-AuthPage__Card">
          <div className="loom-AuthPage__Body">
            <header className="loom-AuthPage__Header">
              <h1 className="loom-AuthPage__Title">{title}</h1>
              {description ? <div className="loom-AuthPage__Description">{description}</div> : null}
            </header>
            <form
              className="loom-AuthPage__Form"
              noValidate
              onSubmit={(event) => {
                event.preventDefault()
                if (!primaryAction.loading) primaryAction.onAction()
              }}
            >
              {children}
              <Button type="submit" variant="primary" size="large" fullWidth loading={primaryAction.loading}>{primaryAction.content}</Button>
            </form>
          </div>
        </div>
        {footer ? <div className="loom-AuthPage__Footer">{footer}</div> : null}
      </div>
    </main>
  )
}
