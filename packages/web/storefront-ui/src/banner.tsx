import { CircleAlert, Info, TriangleAlert } from 'lucide-react'
import type { ReactNode } from 'react'

import { Button } from './button'
import { cn } from './cn'

export type BannerTone = 'info' | 'warning' | 'critical'
export type BannerAction = { content: ReactNode; onAction?: () => void; url?: string }

const tones: Record<BannerTone, string> = { info: 'loom-Banner--toneInfo', warning: 'loom-Banner--toneWarning', critical: 'loom-Banner--toneCritical' }
const icons = { info: Info, warning: TriangleAlert, critical: CircleAlert }

export function Banner({ action, children, title, tone = 'info' }: { action?: BannerAction; children?: ReactNode; title?: ReactNode; tone?: BannerTone }) {
  const Icon = icons[tone]
  return (
    <div className={cn('loom-Banner', tones[tone], !title && 'loom-Banner--inline')}>
      <span className="loom-Banner__Icon" aria-hidden="true"><Icon /></span>
      <div className="loom-Banner__Body">
        {title ? <h2 className="loom-Banner__Title">{title}</h2> : null}
        {children ? <div className="loom-Banner__Content">{children}</div> : null}
        {action ? (
          <div className="loom-Banner__Actions">
            {action.url ? <Button asChild><a href={action.url}>{action.content}</a></Button> : <Button onClick={action.onAction}>{action.content}</Button>}
          </div>
        ) : null}
      </div>
    </div>
  )
}
