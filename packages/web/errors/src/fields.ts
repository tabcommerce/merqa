// Server field details → the form's fields, with messages in the interface language. The API's schema check
// writes validator English ("expected length >= 1"); a Woo or app refusal writes its own sentence.
import { inSentence, t } from '@project-w/i18n'

import type { FieldDetail } from './normalize'

/** `body.values.title` → `title`, `body.variants[2].sku` → `variants.2.sku`. */
export function fieldPath(path: string): string {
  return path
    .replace(/^body\.values\./, '')
    .replace(/^body\./, '')
    .replace(/^body$/, '')
    .replace(/\[(\d+)\]/g, '.$1')
    .replace(/^\./, '')
}

/** The last segment of a path as a readable label when the form gave none ("first_name" → "First name"). */
function fallbackLabel(path: string): string {
  const last = path.split('.').filter((s) => !/^\d+$/.test(s)).pop() ?? ''
  const words = last.replace(/[_-]+/g, ' ').trim()
  return words ? words[0]!.toUpperCase() + words.slice(1) : ''
}

const VALIDATOR = /^(expected |unexpected property|validation failed|must |value must |string doesn't match|does not match)/i

/** Whether a message is the API's validator wording rather than a sentence written for people. */
export function isValidatorText(message: string): boolean {
  return VALIDATOR.test(message.trim())
}

/**
 * A field message in the interface language. Validator texts get a translated message by pattern; a
 * message written for people (Woo's "Invalid or duplicated SKU.", an app's own sentence) is kept;
 * `unexpected property` is a developer error and returns ''.
 */
export function fieldMessage(message: string, label = ''): string {
  const m = message.trim()
  const name = label ? inSentence(label) : ''
  let match: RegExpMatchArray | null
  if (/^unexpected property/i.test(m)) return ''
  if (/^expected length >= 1\b/i.test(m) || /^expected required property/i.test(m) || /^expected (array|value|string) to be present/i.test(m) || /is required$/i.test(m)) {
    return name ? t('Enter {label}.', { label: name }) : t('Fill in this field.')
  }
  if ((match = m.match(/^expected length <= (\d+)/i))) return t('Use {count} characters or fewer.', { count: match[1]! })
  if ((match = m.match(/^expected length >= (\d+)/i))) return t('Use {count} characters or more.', { count: match[1]! })
  if ((match = m.match(/^expected (?:array length|array) <= (\d+)/i)) || (match = m.match(/^expected at most (\d+) items/i))) return t('Choose {count} or fewer.', { count: match[1]! })
  if ((match = m.match(/^expected number >= (-?[\d.]+)/i))) return t('Enter {count} or more.', { count: match[1]! })
  if ((match = m.match(/^expected number > (-?[\d.]+)/i))) return t('Enter more than {count}.', { count: match[1]! })
  if ((match = m.match(/^expected number <= (-?[\d.]+)/i))) return t('Enter {count} or less.', { count: match[1]! })
  if ((match = m.match(/^expected number < (-?[\d.]+)/i))) return t('Enter less than {count}.', { count: match[1]! })
  if (/RFC 5322|email/i.test(m) && /^expected/i.test(m)) return t('Enter a valid email address.')
  if (/^expected string to be (RFC 3339|date)/i.test(m)) return t('Enter a valid date.')
  if (/^expected (string to be )?(uri|url)/i.test(m)) return t('Enter a valid web address.')
  if (/^expected string to (match pattern|be )|^string doesn't match|^does not match/i.test(m)) return t('Check the format.')
  if (/^expected (number|integer|boolean|string|object|array)\b/i.test(m)) return t('Check the value.')
  if (/^expected value to be one of/i.test(m)) return t('Choose one of the options.')
  if (isValidatorText(m) || !m) return t('Check this field.')
  return m
}

export type FieldMapping = {
  /** Server path (without `body.`) → the form's field key. Unlisted paths map to themselves. */
  fieldMap?: Record<string, string>
  /** Form key → its label, for "Enter {label}." and the summary. */
  labels?: Record<string, string>
  /** The fields the form shows; details for other paths go to the summary. Omit to accept every path. */
  known?: readonly string[]
}

export type MappedFields = {
  /** Form key → message in the interface language. */
  fieldErrors: Record<string, string>
  /** Details that match no field on the form: "{label}: {message}". */
  unmatched: string[]
}

/** Maps server field details onto a form. */
export function mapFields(details: FieldDetail[], mapping: FieldMapping = {}): MappedFields {
  const fieldErrors: Record<string, string> = {}
  const unmatched: string[] = []
  const known = mapping.known ? new Set(mapping.known) : null
  for (const detail of details) {
    const path = fieldPath(detail.path)
    const key = mapping.fieldMap?.[path] ?? mapping.fieldMap?.[path.split('.')[0]!] ?? path
    const label = mapping.labels?.[key] ?? ''
    const text = fieldMessage(detail.message, label)
    if (!text) continue
    if (key && (!known || known.has(key))) {
      fieldErrors[key] ??= text
      continue
    }
    const shown = label || (key ? fallbackLabel(key) : '')
    const line = shown ? t('{label}: {message}', { label: shown, message: text }) : text
    if (!unmatched.includes(line)) unmatched.push(line)
  }
  return { fieldErrors, unmatched }
}
