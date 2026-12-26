import type { Customization } from '../types'

/** Both filenames and instructions are plain text. */
export function customizationFields(fields?: Customization[], className = 'merqa-co-item__variant') {
  return fields?.map(field => <span key={field.key} class={className}>{field.label}: {field.value}</span>)
}
