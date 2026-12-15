// The page data the shell puts in data-config (packages/go/domain/storefront/account Config).

/** A static content block (checkout-layout.md "Blocks"), its content sanitized by the server. */
export type ContentBlock = { type: 'static_content'; heading?: string; content?: string; style?: 'plain_text' | 'warning_banner' | 'border_box' | 'subdued_box'; collapsible?: boolean }

export type Config = {
  registration_notice_html: string
  shop_name: string
  /** The header's logo, shown on the sign-in card (null: the shop name). */
  logo: { src: string; width: number } | null
  prefix: string
  market: string
  locale_code: string
  locale: string
  home_url: string
  cart_url: string
  wishlist_url: string
  logout_url: string
  strings: Record<string, string>
  /** Editor preview and merqa theme dev: built-in sample data, no API calls. */
  preview: boolean
  /** The theme editor session of a preview. */
  editor: { admin_origin: string; session: string; sequence: number } | null
  /** The links of the navigation menu config/accounts.json names. */
  links: { label: string; url: string }[]
  /** The Order status page's blocks (config/checkout.json order_status), shown above the status. */
  order_status_blocks: ContentBlock[]
}

export function readConfig(root: HTMLElement): Config {
  return configFrom(JSON.parse(root.dataset.config || '{}') as Partial<Config>)
}

/** The page data with every field present (an editor preview's refresh reads it from the refreshed page too). */
export function configFrom(raw: Partial<Config>): Config {
  return {
    registration_notice_html: raw.registration_notice_html ?? '',
    shop_name: raw.shop_name ?? '', logo: raw.logo && raw.logo.src ? raw.logo : null, prefix: raw.prefix ?? '', market: raw.market ?? '', locale_code: raw.locale_code ?? '', locale: raw.locale ?? 'en',
    home_url: raw.home_url ?? '/', cart_url: raw.cart_url ?? '/cart', wishlist_url: raw.wishlist_url ?? '/account/wishlist',
    logout_url: raw.logout_url ?? '/account/logout', strings: raw.strings ?? {}, preview: raw.preview === true,
    editor: raw.editor ?? null, links: raw.links ?? [], order_status_blocks: Array.isArray(raw.order_status_blocks) ? raw.order_status_blocks : [],
  }
}
