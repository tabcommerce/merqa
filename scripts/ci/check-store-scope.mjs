// Validate the schema exported from the migrated PostgreSQL database.
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { retiredColumns } from './single-store-schema.mjs'

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const problems = retiredColumns(readFileSync('db/schema.sql', 'utf8'))
  if (problems.length) {
    console.error('Retired database columns: ' + problems.join(', '))
    process.exitCode = 1
  } else console.log('check-store-scope: ok')
}
