import type { ReactNode } from 'react'

import { cn } from './cn'

export type BadgeTone = 'attention' | 'critical' | 'info' | 'success'

const tones: Record<BadgeTone, string> = { attention: 'loom-Badge--toneAttention', critical: 'loom-Badge--toneCritical', info: 'loom-Badge--toneInfo', success: 'loom-Badge--toneSuccess' }

export function Badge({ children, tone }: { children: ReactNode; tone?: BadgeTone }) {
  return <span className={cn('loom-Badge', tone && tones[tone])}><span className="loom-Badge__Text">{children}</span></span>
}
