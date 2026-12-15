import type { ReactNode } from 'react'

import { cn } from './cn'

export type ActionListItem = { content: ReactNode; active?: boolean; onAction?: () => void; url?: string }

/** The rows of a menu in a Popover. */
export function ActionList({ items }: { items: ActionListItem[] }) {
  return (
    <div className="loom-ActionList">
      <div className="loom-ActionList__Section">
        <ul className="loom-ActionList__Actions" role="menu">
          {items.map((item, i) => {
            const className = cn('loom-ActionList__ItemAction', item.active && 'loom-ActionList__ItemAction--active')
            const content = <div className="loom-ActionList__Content"><span className="loom-ActionList__Text">{item.content}</span></div>
            return (
              <li key={i} role="none" className="loom-ActionList__Item">
                {item.url
                  ? <a href={item.url} className={className} role="menuitem">{content}</a>
                  : <button type="button" className={className} role="menuitem" onClick={item.onAction}>{content}</button>}
              </li>
            )
          })}
        </ul>
      </div>
    </div>
  )
}
