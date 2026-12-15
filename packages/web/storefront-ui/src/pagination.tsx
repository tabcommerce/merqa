import { ChevronLeft, ChevronRight } from 'lucide-react'
import { useRef } from 'react'

import { cn } from './cn'
import { useSlidingIndicator } from './sliding-indicator'
import { word } from './words'

/**
 * The pages to show: always the first and last, one either side of the current
 * page, and a gap where pages are skipped. A gap never stands for a single
 * page, so the row keeps its length while the shopper moves through it.
 */
export function pageRange(page: number, pageCount: number): (number | 'gap')[] {
  const total = Math.max(0, Math.floor(pageCount))
  const run = (from: number, length: number) => Array.from({ length }, (_, i) => from + i)
  if (total <= 7) return run(1, total)
  const current = Math.min(Math.max(1, page), total)
  if (current <= 4) return [...run(1, 5), 'gap', total]
  if (current >= total - 3) return [1, 'gap', ...run(total - 4, 5)]
  return [1, 'gap', ...run(current - 1, 3), 'gap', total]
}

export function Pagination({ onPageChange, page, pageCount }: { onPageChange: (page: number) => void; page: number; pageCount: number }) {
  const pagesRef = useRef<HTMLDivElement>(null)
  const indicatorRef = useRef<HTMLSpanElement>(null)
  const range = pageRange(page, pageCount)
  useSlidingIndicator(pagesRef, indicatorRef, '.loom-Pagination__Page', range.filter((entry) => entry !== 'gap').indexOf(page), range.join(','))

  return (
    <nav aria-label={word('common.pagination')} className="loom-Pagination">
      <div className="loom-Pagination__Pages" ref={pagesRef}>
        <button aria-label={word('common.previousPage')} className="loom-Pagination__Arrow" disabled={page <= 1} onClick={() => onPageChange(page - 1)} type="button"><ChevronLeft aria-hidden="true" /></button>
        {range.map((entry, i) => entry === 'gap' ? (
          <span aria-hidden="true" className="loom-Pagination__Gap" key={`gap-${i}`}>…</span>
        ) : (
          <button
            aria-current={entry === page ? 'page' : undefined}
            aria-label={word('pagination.page', { page: entry })}
            className={cn('loom-Pagination__Page', entry === page && 'loom-Pagination__Page--current')}
            key={entry}
            onClick={() => { if (entry !== page) onPageChange(entry) }}
            type="button"
          >
            {entry}
          </button>
        ))}
        <button aria-label={word('common.nextPage')} className="loom-Pagination__Arrow" disabled={page >= pageCount} onClick={() => onPageChange(page + 1)} type="button"><ChevronRight aria-hidden="true" /></button>
        <span aria-hidden="true" className="loom-Pagination__Indicator" ref={indicatorRef} />
      </div>
    </nav>
  )
}
