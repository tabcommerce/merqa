/**
 * The words the kit's parts say by themselves: labels for screen readers and a
 * few defaults. English is built in; everything a page passes in through props
 * is the page's own.
 */
const english = {
  'common.clearSearch': 'Clear search',
  'common.copied': 'Copied',
  'common.nextPage': 'Next page',
  'common.notifications': 'Notifications',
  'common.pagination': 'Pagination',
  'common.previousPage': 'Previous page',
  'copyButton.failed': "Couldn't copy",
  'datePicker.nextMonth': 'Next month',
  'datePicker.previousMonth': 'Previous month',
  'modal.close': 'Close modal',
  'pagination.page': 'Page {page}',
  'spinner.loading': 'Loading',
  'toast.dismiss': 'Dismiss notification',
}

export type KitWord = keyof typeof english

let words: Partial<Record<string, string>> = {}

/** Sets the page's own words for the kit's parts; a word it lacks stays English. Call it before they render. */
export function setKitWords(next: Partial<Record<string, string>>) {
  words = next
}

/** A word in the page's language, with its `{name}` placeholders filled. Read it while rendering, never at module scope. */
export function word(key: KitWord, vars: Record<string, string | number> = {}): string {
  return (words[key] ?? english[key]).replace(/\{(\w+)\}/g, (match, name: string) => (name in vars ? String(vars[name]) : match))
}
