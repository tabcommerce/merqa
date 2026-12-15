// Canonical pg_dump writes each table attribute at the start of its own line.
export function retiredColumns(schema) {
  const violations = []
  for (const [, relation, definition] of schema.matchAll(/^CREATE TABLE ([\w.]+) \(\n([\s\S]*?)^\)/gm)) {
    for (const [, column] of definition.matchAll(/^\s*"?(store_id|origin_key)"?\s/gm)) {
      if (relation !== 'public.store_identity' || column !== 'store_id') violations.push(`${relation}.${column}`)
    }
  }
  return violations
}
