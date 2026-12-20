// The page's words, all from the server: config.strings holds the whole current language, resolved there from the store's
// edits, the theme and the platform (packages/go/domain/storefront/checkout/wording). No language is kept here.

export type T = (key: string, vars?: Record<string, string | number>) => string

/** What a page that got no words can still say. */
const FAILURE: Record<string, string> = {
  load_failed: 'Checkout could not load.', reload_checkout: 'Reload checkout',
  network: 'We could not reach the store. Check your connection and try again.', retry: 'Try again',
}

/** The count's CLDR form in the page's language ("few" for 3 in Polish); "other" for a locale code the browser does not know. */
function form(locale: string | undefined, count: number): string {
  try {
    return new Intl.PluralRules(locale?.replace(/_/g, '-')).select(count)
  } catch {
    return 'other'
  }
}

/**
 * A page's words: its own (`prefix`, as receipt_total) before the shared ones. With a count, `<key>_<form>`, then
 * `<key>_other`, then the key alone. {name} and {{ name }} take their values; a key without words is shown as it is.
 */
export function translator(strings: Record<string, string> | undefined, locale?: string, prefix = ''): T {
  const words: Record<string, string> = { ...FAILURE, ...strings }
  const word = (key: string) => words[prefix + key] || words[key]
  return (key, vars) => ((typeof vars?.count === 'number' && (word(key + '_' + form(locale, vars.count)) || word(key + '_other'))) || word(key) || key)
    .replace(/\{\{\s*(\w+)\s*\}\}|\{(\w+)\}/g, (_, a: string, b: string) => String(vars?.[a || b] ?? ''))
}
