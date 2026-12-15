import type { Locale } from './locale'

/** CLDR plural forms of one message; "other" is required, a missing category reads "other". */
export type PluralForms = Partial<Record<Intl.LDMLPluralRule, string>> & { other: string }

/**
 * One locale's translations, keyed by the English source text. A plural message is keyed by its
 * English "other" form; a message with a context by contextKey(source, context).
 */
export type Catalog = Record<string, string | PluralForms>

export type Vars = Record<string, string | number>

export type TranslateOptions = {
  /** Tells apart English text that translates differently ("Open" as a status or as an action). */
  context?: string
}

export interface Translate {
  /** The text in the interface language; `{name}` placeholders are replaced from vars. */
  (source: string, vars?: Vars, options?: TranslateOptions): string
  /**
   * The form for count in the interface language. `{count}` is the count formatted for the locale;
   * other placeholders come from vars.
   */
  plural(one: string, other: string, count: number, vars?: Vars, options?: TranslateOptions): string
}

export type Translator = { locale: Locale; t: Translate }

export function contextKey(source: string, context: string): string {
  return `${source}@@${context}`
}

const PLACEHOLDER = /\{(\w+)\}/g

export function interpolate(text: string, vars?: Vars): string {
  if (!vars) return text
  return text.replace(PLACEHOLDER, (whole, name: string) => (name in vars ? String(vars[name]) : whole))
}

export function createTranslator(locale: Locale, catalog: Catalog): Translator {
  const rules = new Intl.PluralRules(locale)
  const englishRules = new Intl.PluralRules('en')
  const numbers = new Intl.NumberFormat(locale)
  const lookup = (source: string, options?: TranslateOptions) => catalog[options?.context ? contextKey(source, options.context) : source]

  const t = ((source: string, vars?: Vars, options?: TranslateOptions) => {
    const entry = lookup(source, options)
    return interpolate(typeof entry === 'string' ? entry : source, vars)
  }) as Translate

  t.plural = (one, other, count, vars, options) => {
    const entry = lookup(other, options)
    const filled = { ...vars, count: numbers.format(count) }
    if (typeof entry === 'string') return interpolate(entry, filled)
    if (entry) return interpolate(entry[rules.select(count)] ?? entry.other, filled)
    return interpolate(englishRules.select(count) === 'one' ? one : other, filled)
  }

  return { locale, t }
}

let active: Translator = createTranslator('en', {})

/**
 * Sets the interface language for the whole page. Called once at boot, before the application's
 * modules load, so that text computed at module level is translated too; a change of language
 * reloads the page.
 */
export function setTranslator(translator: Translator) {
  active = translator
}

export function currentLocale(): Locale {
  return active.locale
}

/** The interface text for source in the page's language (see Translate). */
export const t = ((source: string, vars?: Vars, options?: TranslateOptions) => active.t(source, vars, options)) as Translate
t.plural = (one, other, count, vars, options) => active.t.plural(one, other, count, vars, options)

/**
 * Marks text that is stored now and translated where it is shown with t(text): labels kept in data
 * the interface passes around. The catalog check collects it like a t() call.
 */
export function msg(source: string): string {
  return source
}

/**
 * A label (a heading, a field name) placed inside a sentence: its first letter lowercased, as English,
 * French and Spanish write common nouns mid-sentence. German nouns keep their capital, and an
 * acronym ("SEO title") stays as it is.
 */
export function inSentence(label: string): string {
  if (active.locale === 'de' || /^zh\b/i.test(active.locale) || label.length < 2 || label[1] !== label[1]!.toLowerCase()) return label
  return label[0]!.toLocaleLowerCase(active.locale) + label.slice(1)
}
