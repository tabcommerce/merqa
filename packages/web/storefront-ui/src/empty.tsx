import type { ReactNode } from 'react'

import { Button } from './button'

export type EmptyAction = { content: ReactNode; onAction?: () => void; url?: string }

/** A list or page with nothing to show: what it is, and the one way on. */
export function Empty({ action, children, heading }: { action?: EmptyAction; children?: ReactNode; heading: ReactNode }) {
  return (
    <div className="loom-Empty loom-Empty--full">
      <div className="loom-Empty__Content">
        <h2 className="loom-Empty__Heading">{heading}</h2>
        {children ? <div className="loom-Empty__Body">{children}</div> : null}
      </div>
      {action ? (
        <div className="loom-Empty__Actions">
          {action.url
            ? <Button asChild variant="primary"><a href={action.url}>{action.content}</a></Button>
            : <Button variant="primary" onClick={action.onAction}>{action.content}</Button>}
        </div>
      ) : null}
    </div>
  )
}
