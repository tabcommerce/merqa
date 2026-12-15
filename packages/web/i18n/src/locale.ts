/** Interface languages, English first (the source language, which has no catalog). */
export const LOCALES = ['en', 'es', 'fr', 'de', 'zh-CN'] as const
export type Locale = (typeof LOCALES)[number]

/** Each language in its own words: shown untranslated in every language picker. */
export const LOCALE_NAMES: Record<Locale, string> = {
  en: 'English',
  es: 'Español',
  fr: 'Français',
  de: 'Deutsch',
  'zh-CN': '简体中文',
}

export function isLocale(value: unknown): value is Locale {
  return typeof value === 'string' && (LOCALES as readonly string[]).includes(value)
}

/**
 * The first supported language in a browser's preference list (navigator.languages), else English.
 * Tags match on their language subtag; every Chinese tag reads the Simplified catalog, the closest
 * one shipped.
 */
export function matchLocale(tags: readonly string[]): Locale {
  for (const tag of tags) {
    const language = tag.trim().toLowerCase().split(/[-_]/)[0]
    if (language === 'zh') return 'zh-CN'
    const match = LOCALES.find((locale) => locale === language)
    if (match) return match
  }
  return 'en'
}
