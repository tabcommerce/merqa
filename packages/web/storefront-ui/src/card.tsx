import type { ReactNode } from 'react'

/** A surface. With a title it lays out a heading over its content. */
export function Card({ children, title }: { children?: ReactNode; title?: ReactNode }) {
  return (
    <div className="loom-Card">
      <div className="loom-Card__Content loom-Card__Content--paddingMedium">
        {title ? (
          <div className="loom-Card__Layout">
            <div className="loom-Card__Body">
              <div className="loom-Card__Header"><h2 className="loom-Card__Title">{title}</h2></div>
              {children ? <div className="loom-Card__Children">{children}</div> : null}
            </div>
          </div>
        ) : children}
      </div>
    </div>
  )
}
