// The theme's content blocks (checkout-layout.md "Blocks"): static content
// (Shopify's Checkout Blocks "Static content": a title, a description with
// basic formatting and inline links, a content type and Show collapsible),
// up to three per section that takes them, on the checkout and the
// thank-you page. In an editor preview each block is selectable
// (data-merqa-block="<section>:<index>"); the section around them is marked by
// the page (data-merqa-section), so an empty place draws nothing.
//
// The description is drawn as HTML: the server sends it sanitized to the
// contract's allow-list (engine theme.SanitizeCheckoutHTML: p, br, strong, b,
// em, i, u, ul, ol, li and links to a store path or an https address, no
// other attributes), and the shell trusts only that config, never the file.
import type { BlockTarget, ContentBlock } from '../types'
import { Icon } from './shared-icons'

type T = (key: string, vars?: Record<string, string | number>) => string

/** Links in a description leave the page in a new tab, so the shopper's checkout stays open. */
const newTabLinks = (el: HTMLElement | null) => {
  el?.querySelectorAll('a').forEach((a) => {
    a.target = '_blank'
    a.rel = 'noopener noreferrer'
  })
}

/** One block: its title and description in its content type (plain text, warning banner, border box, subdued box), folded under the title when collapsible. */
export function Block({ block, id }: { block: ContentBlock; t?: T; id?: string }) {
  const style = block.style || 'plain_text'
  const body = block.content ? <div class="merqa-co-block__content" ref={newTabLinks} dangerouslySetInnerHTML={{ __html: block.content }} /> : null
  const icon = style === 'warning_banner' ? <Icon name="warning" class="merqa-co-block__icon" /> : null
  const cls = `merqa-co-block merqa-co-block--${style}`
  if (block.collapsible && block.heading) {
    return (
      <details class={cls + ' merqa-co-block--collapsible'} data-merqa-block={id}>
        <summary class="merqa-co-block__summary">
          {icon}
          <span class="merqa-co-block__heading">{block.heading}</span>
          <Icon name="chevron" small class="merqa-co-block__chevron" />
        </summary>
        {body ? <div class="merqa-co-block__body">{body}</div> : null}
      </details>
    )
  }
  return (
    <div class={cls} data-merqa-block={id}>
      {icon}
      <div class="merqa-co-block__main">
        {block.heading ? <strong class="merqa-co-block__heading">{block.heading}</strong> : null}
        {body}
      </div>
    </div>
  )
}

/** A section's blocks, in order; nothing when it has none. `region` is the section's preview id (the target's by default). */
export function Blocks({ blocks, target, region = target, t }: { blocks: ContentBlock[]; target: BlockTarget; region?: string; t: T }) {
  if (!blocks.length) return null
  return (
    <div class={`merqa-co-blocks merqa-co-blocks--${target}`}>
      {blocks.map((b, i) => <Block key={i} block={b} t={t} id={`${region}:${i}`} />)}
    </div>
  )
}
