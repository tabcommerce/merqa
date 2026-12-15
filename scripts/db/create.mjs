// Creates the development and test databases if they are missing (scripts/db/postgres.mjs):
// pnpm db:create.
import { database, pg, testDatabase } from './postgres.mjs'

for (const name of [database, testDatabase]) {
  const exists = pg('psql', ['-d', 'postgres', '-tAc', `SELECT 1 FROM pg_database WHERE datname = '${name}'`]).trim() === '1'
  if (exists) {
    console.log(`database ${name} already exists`)
  } else {
    pg('psql', ['-d', 'postgres', '-c', `CREATE DATABASE ${name}`])
    console.log(`created database ${name}`)
  }
}
