import { Fragment, createElement, isValidElement, type ReactNode } from 'react'

import { t, type TranslateOptions } from './translate'

/**
 * Text with elements inside, such as a link in a sentence: t.rich('Read the {guide}.', { guide: <a>guide</a> }).
 * The sentence is one message, so each language orders it naturally; the elements' own text is
 * translated where they are built.
 */
export function rich(source: string, vars: Record<string, ReactNode>, options?: TranslateOptions): ReactNode {
  return splitRich(t(source, undefined, options), vars).map((part, index) =>
    isValidElement(part) ? createElement(Fragment, { key: index }, part) : part,
  )
}

/** The translated text cut at its {placeholders}, each replaced by its node; unknown ones stay as text. */
export function splitRich(text: string, vars: Record<string, ReactNode>): ReactNode[] {
  const parts: ReactNode[] = []
  let last = 0
  for (const match of text.matchAll(/\{(\w+)\}/g)) {
    const name = match[1]!
    if (!(name in vars)) continue
    if (match.index > last) parts.push(text.slice(last, match.index))
    parts.push(vars[name])
    last = match.index + match[0].length
  }
  if (last < text.length) parts.push(text.slice(last))
  return parts
}
