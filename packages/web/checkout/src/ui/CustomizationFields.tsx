import type { Customization } from '../types'

/**
 * What the shopper chose or typed, as plain text. An uploaded file shows its name alone, also when the cart's own form
 * of it (`upload:<name>|<base64>`) comes through: never a path or the file's bytes. Characters that hide or reorder the
 * text (a name reading "fdp.exe" backwards) are dropped.
 */
export function customizationText(value: string): string {
  const file = /^upload:([^|]*)\|/.exec(value)
  return (file ? file[1]!.replace(/^.*[\\/]/, '') : value).replace(/[\u0000-\u0008\u000B\u000C\u000E-\u001F\u007F\u202A-\u202E\u2066-\u2069]/g, '')
}

/** Both filenames and instructions are plain text. */
export function customizationFields(fields?: Customization[], className = 'merqa-co-item__variant') {
  return fields?.map(field => <span key={field.key} class={className}>{field.label}: <bdi>{customizationText(field.value)}</bdi></span>)
}
