// The Order status page's content blocks (checkout-layout.md "Blocks", target
// order_status in config/checkout.json): static content (Shopify's Checkout
// Blocks "Static content": a title, a description with basic formatting and
// inline links, a content type and Show collapsible), up to three, above the
// order's status. The checkout draws the same blocks (packages/web/checkout
// ui/blocks.tsx); the two bundles share no package, as with preview-refresh.ts.
//
// The description is drawn as HTML: the shell's config carries it sanitized
// to the contract's allow-list (engine theme.SanitizeCheckoutHTML: p, br,
// strong, b, em, i, u, ul, ol, li and links to a store path or an https
// address, no other attributes); the app trusts only that config.
import { ChevronDown, TriangleAlert } from 'lucide-react'

import type { ContentBlock } from './config'

/** The section's preview id: data-merqa-section on the status, data-merqa-block="order_status:<index>" on each block. */
export const ORDER_STATUS_REGION = 'order_status'

/** Links in a description open in a new tab, so the account page stays open. */
const newTabLinks = (el: HTMLElement | null) => {
  el?.querySelectorAll('a').forEach((a) => {
    a.target = '_blank'
    a.rel = 'noopener noreferrer'
  })
}

function Block({ block, id }: { block: ContentBlock; id: string }) {
  const style = block.style || 'plain_text'
  const body = block.content ? <div className="merqa-ac-block__content" ref={newTabLinks} dangerouslySetInnerHTML={{ __html: block.content }} /> : null
  const icon = style === 'warning_banner' ? <TriangleAlert className="merqa-ac-block__icon" size={18} aria-hidden="true" /> : null
  const cls = `merqa-ac-block merqa-ac-block--${style}`
  if (block.collapsible && block.heading) {
    return (
      <details className={cls + ' merqa-ac-block--collapsible'} data-merqa-block={id}>
        <summary className="merqa-ac-block__summary">
          {icon}
          <span className="merqa-ac-block__heading">{block.heading}</span>
          <ChevronDown className="merqa-ac-block__chevron" size={16} aria-hidden="true" />
        </summary>
        {body ? <div className="merqa-ac-block__body">{body}</div> : null}
      </details>
    )
  }
  return (
    <div className={cls} data-merqa-block={id}>
      {icon}
      <div className="merqa-ac-block__main">
        {block.heading ? <strong className="merqa-ac-block__heading">{block.heading}</strong> : null}
        {body}
      </div>
    </div>
  )
}

/** The blocks in order; nothing when there are none. */
export function OrderStatusBlocks({ blocks }: { blocks: ContentBlock[] }) {
  if (!blocks.length) return null
  return (
    <div className="merqa-ac-blocks">
      {blocks.map((b, i) => <Block key={i} block={b} id={`${ORDER_STATUS_REGION}:${i}`} />)}
    </div>
  )
}
