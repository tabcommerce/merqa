import { useEffect, type CSSProperties } from 'react'

import { cn } from './cn'
import { usePlaceholderHandOver } from './settle'

const SHIMMER = 'loom-skeleton-shimmer'
let syncQueued = false

/**
 * Runs every shimmer on the document clock: a loading frame is often handed
 * from one boundary to the next, which remounts identical skeletons, and the
 * sheen would otherwise jump back to its start each time.
 */
function useShimmerClock() {
  usePlaceholderHandOver()
  useEffect(() => {
    if (syncQueued) return
    syncQueued = true
    requestAnimationFrame(() => {
      syncQueued = false
      for (const animation of document.getAnimations?.() ?? []) {
        if ((animation as CSSAnimation).animationName === SHIMMER && animation.startTime !== 0) animation.startTime = 0
      }
    })
  }, [])
}

const size = (value?: number | string) => (typeof value === 'number' ? `${value}px` : value)
const radii = { '100': 'loom-Skeleton--radius100', '200': 'loom-Skeleton--radius200', full: 'loom-Skeleton--radiusFull' }

export function Skeleton({ borderRadius = '100', className, height, width }: { borderRadius?: keyof typeof radii; className?: string; height?: number | string; width?: number | string }) {
  useShimmerClock()
  return <div aria-hidden="true" className={cn('loom-Skeleton', radii[borderRadius], className)} style={{ height: size(height), width: size(width) }} />
}

export function SkeletonText({ lines = 3 }: { lines?: number }) {
  useShimmerClock()
  return (
    <div aria-hidden="true" className="loom-SkeletonText">
      {Array.from({ length: lines }, (_, i) => <div className={cn('loom-SkeletonText__Line', lines > 1 && i === lines - 1 && 'loom-SkeletonText__Line--last')} key={i} />)}
    </div>
  )
}

export function SkeletonDisplayText({ maxWidth }: { maxWidth?: string }) {
  useShimmerClock()
  return <div aria-hidden="true" className="loom-SkeletonDisplayText loom-SkeletonDisplayText--sizeMedium" style={{ '--loom-skeleton-display-max-width': maxWidth } as CSSProperties} />
}
