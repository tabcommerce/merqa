import { useLayoutEffect } from 'react'

/*
 * Entrance animations mark change the shopper is watching, but a CSS animation
 * plays whenever its element mounts. Content that takes its skeleton's place is
 * not such a change: in the frame where a placeholder leaves the document, the
 * entrances that would start are finished before it paints. Endless animations
 * (shimmer, spinners), exits and animations under way keep running.
 */
function settleEntrances() {
  for (const animation of document.getAnimations?.() ?? []) {
    if (animation.playState === 'finished' || (animation.currentTime ?? 0) !== 0) continue
    if (animation.effect?.getComputedTiming().iterations === Infinity) continue
    if (/-out$/.test((animation as CSSAnimation).animationName ?? '')) continue
    animation.finish()
  }
}

let queued = false

/** One settle per frame, however many placeholders leave in it: the microtask runs after React's commit and before the paint. */
function settleHandOver() {
  if (queued) return
  queued = true
  queueMicrotask(() => {
    queued = false
    settleEntrances()
  })
}

/** For loading placeholders: whatever replaces one takes its place without an entrance. */
export function usePlaceholderHandOver() {
  useLayoutEffect(() => settleHandOver, [])
}
