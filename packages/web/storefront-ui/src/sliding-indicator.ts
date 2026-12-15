import { useCallback, useEffect, useLayoutEffect, useRef, type RefObject } from 'react'

/**
 * Places one indicator element over the selected option of a row, so a
 * selection reads as one pill travelling between options.
 *
 * The hook measures; the stylesheet draws and moves. It writes
 * --loom-indicator-x / -y / -width / -height and data-direction on the
 * indicator, and data-indicator on the container once the indicator is in
 * place; without it the option's own selected style shows. The first placement
 * is "static" and never animates. Positions are divided by the container's
 * scale, so a row measured inside a dialog that is still growing lands right.
 */
export function useSlidingIndicator(
  containerRef: RefObject<HTMLElement | null>,
  indicatorRef: RefObject<HTMLElement | null>,
  optionSelector: string,
  selectedIndex: number,
  /** Changes whenever the set of options changes. */
  layoutKey: string,
) {
  const selectedIndexRef = useRef(selectedIndex)
  const lastXRef = useRef<number | null>(null)

  const measure = useCallback(() => {
    const container = containerRef.current
    const indicator = indicatorRef.current
    if (!container || !indicator) return
    const option = selectedIndexRef.current >= 0 ? container.querySelectorAll<HTMLElement>(optionSelector)[selectedIndexRef.current] : undefined
    const containerRect = container.getBoundingClientRect()

    // Nothing selected, or the row is not laid out: place afresh, without a slide, once it is.
    if (!option || containerRect.width === 0) {
      container.removeAttribute('data-indicator')
      lastXRef.current = null
      return
    }

    const optionRect = option.getBoundingClientRect()
    const scale = container.offsetWidth ? containerRect.width / container.offsetWidth : 1
    const x = (optionRect.left - containerRect.left) / scale - container.clientLeft
    const y = (optionRect.top - containerRect.top) / scale - container.clientTop
    const lastX = lastXRef.current
    if (lastX !== null && x !== lastX) indicator.dataset.direction = x > lastX ? 'forward' : 'backward'
    lastXRef.current = x

    indicator.style.setProperty('--loom-indicator-x', `${x}px`)
    indicator.style.setProperty('--loom-indicator-y', `${y}px`)
    indicator.style.setProperty('--loom-indicator-width', `${optionRect.width / scale}px`)
    indicator.style.setProperty('--loom-indicator-height', `${optionRect.height / scale}px`)

    if (!container.hasAttribute('data-indicator')) {
      container.setAttribute('data-indicator', 'static')
      // Flush styles at the new position before transitions exist, so the first placement is a jump.
      void indicator.offsetWidth
      container.setAttribute('data-indicator', 'animated')
    }
  }, [containerRef, indicatorRef, optionSelector])

  useLayoutEffect(() => {
    selectedIndexRef.current = selectedIndex
    measure()
  }, [measure, selectedIndex, layoutKey])

  // Options change width with their labels and fonts, the row with its container.
  useEffect(() => {
    const container = containerRef.current
    if (!container || typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(() => measure())
    observer.observe(container)
    container.querySelectorAll<HTMLElement>(optionSelector).forEach((option) => observer.observe(option))
    return () => observer.disconnect()
  }, [containerRef, measure, optionSelector, layoutKey])
}
