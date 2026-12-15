import assert from 'node:assert/strict'
import test from 'node:test'
import { spawnSync } from 'node:child_process'
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'

import { checkMigrations, digest, freeze } from './check-migrations.mjs'

// Two released migrations (1 and 3; 2 never existed) and their frozen hashes.
const released = new Map([
  ['000001_stores.up.sql', 'CREATE TABLE stores ();'],
  ['000001_stores.down.sql', 'DROP TABLE stores;'],
  ['000003_themes.up.sql', 'CREATE TABLE themes ();'],
  ['000003_themes.down.sql', 'DROP TABLE themes;'],
])
const sum = freeze(released)

test('the frozen tree and contiguous new migrations pass', () => {
  const files = new Map([...released, ['000004_a.up.sql', 'SELECT 1;'], ['000004_a.down.sql', 'SELECT 1;'], ['000005_b.up.sql', 'SELECT 2;'], ['000005_b.down.sql', 'SELECT 2;']])
  assert.deepEqual(checkMigrations(files, sum), [])
})

test('editing a frozen migration is refused', () => {
  const files = new Map(released)
  files.set('000003_themes.up.sql', 'CREATE TABLE themes (id int);')
  assert.match(checkMigrations(files, sum).join('\n'), /000003_themes\.up\.sql changed after it was released/)
  const removed = new Map(released)
  removed.delete('000001_stores.down.sql')
  assert.match(checkMigrations(removed, sum).join('\n'), /000001_stores\.down\.sql was released and is missing/)
})

test('a new migration at or below the frozen head is refused', () => {
  const files = new Map([...released, ['000002_late.up.sql', 'SELECT 1;'], ['000002_late.down.sql', 'SELECT 1;']])
  assert.match(checkMigrations(files, sum).join('\n'), /000002_late is at or below the frozen head 000003/)
  const renamed = new Map([...released, ['000003_other.up.sql', 'SELECT 1;'], ['000003_other.down.sql', 'SELECT 1;']])
  assert.match(checkMigrations(renamed, sum).join('\n'), /000003_other is at or below the frozen head 000003/)
})

test('gaps and missing down files are refused', () => {
  const gap = new Map([...released, ['000005_b.up.sql', 'SELECT 1;'], ['000005_b.down.sql', 'SELECT 1;']])
  assert.match(checkMigrations(gap, sum).join('\n'), /000005 leaves a gap after 000003/)
  const noDown = new Map([...released, ['000004_a.up.sql', 'SELECT 1;']])
  assert.match(checkMigrations(noDown, sum).join('\n'), /000004_a has no down migration/)
  const stray = new Map([...released, ['000004_a.up.sql', 'SELECT 1;'], ['000004_a.down.sql', 'SELECT 1;'], ['notes.txt', '']])
  assert.match(checkMigrations(stray, sum).join('\n'), /notes\.txt is not a migration file/)
})

test('new migrations cannot skip versions at historical segment boundaries', () => {
  const pair = (version, name) => [[`${version}_${name}.up.sql`, 'SELECT 1;'], [`${version}_${name}.down.sql`, 'SELECT 1;']]
  const segments = new Map([...released, ...pair('000004', 'p3'), ...pair('000200', 'p4'), ...pair('000201', 'p4b'), ...pair('000250', 'p5')])
  assert.match(checkMigrations(segments, sum).join('\n'), /000200 leaves a gap after 000004/)
  const inside = new Map([...released, ...pair('000004', 'p3'), ...pair('000250', 'p5'), ...pair('000252', 'p5c')])
  assert.match(checkMigrations(inside, sum).join('\n'), /000252 leaves a gap after 000250/)
  const offStart = new Map([...released, ...pair('000004', 'p3'), ...pair('000210', 'p4')])
  assert.match(checkMigrations(offStart, sum).join('\n'), /000210 leaves a gap after 000004/)
})

test('freeze lists each released file with its digest', () => {
  assert.equal(sum.split('\n').filter(Boolean).length, 4)
  assert.ok(sum.includes(`${digest('CREATE TABLE stores ();')}  000001_stores.up.sql`))
})

const newUp = '000004_change.up.sql'
const plan = 'docs/plan/2026-12-10-standalone-single-store-roadmap.md'
function checkUp(sql, down = 'DROP TABLE stores;') {
  return checkMigrations(new Map([...released, [newUp, sql], ['000004_change.down.sql', down]]), sum)
}

test('new destructive up statements require a prerequisite header', () => {
  for (const [sql, match] of [
    ['DROP TABLE 既有表;', /drop table 既有表/i],
    ['DROP TABLE IF EXISTS audit, stores CASCADE;', /drop table.*stores/i],
    ['ALTER TABLE ONLY public.stores DROP COLUMN IF EXISTS "Old Name";', /drop column.*Old Name/i],
    ['ALTER TABLE stores ADD n numeric(5,2), DROP legacy;', /drop legacy/i],
    ['ALTER TABLE stores RENAME TO former;', /rename to former/i],
    ['ALTER TABLE stores RENAME COLUMN old TO new;', /rename column old to new/i],
    ['ALTER TABLE stores RENAME old TO new;', /rename old to new/i],
    ['ALTER TABLE stores ALTER COLUMN id SET NOT NULL;', /set not null/i],
    ['REVOKE SELECT ON stores FROM pw_api;', /revoke select on stores/i],
    ['REVOKE ALL ON ALL TABLES IN SCHEMA public FROM pw_api;', /all tables in schema/i],
    ['REVOKE SELECT (id) ON TABLE stores FROM pw_jobs;', /revoke select.*pw_jobs/i],
  ]) {
    const errors = checkUp(sql).join('\n')
    assert.ok(errors.includes(newUp), sql)
    assert.match(errors, match)
    assert.match(errors, /-- previous-release:/)
  }
})

test('a prerequisite commit or existing plan in the header passes', () => {
  for (const ref of ['8ab9500e6be9525086f91d3a7c8dfb79b26c7450', plan]) {
    assert.deepEqual(checkUp(`/* release notes */\n-- release note\n-- previous-release: ${ref}\nDROP TABLE stores;`), [])
  }
  for (const bad of ['main', 'docs/plan/absent-test-plan.md', 'docs/plan/../../README.md']) {
    assert.equal(checkUp(`-- previous-release: ${bad}\nDROP TABLE stores;`).length, 1)
  }
  for (const prefix of ['SELECT 1;\n', '/*\n', "SELECT '\n"]) {
    const end = prefix.startsWith('/') ? '\n*/' : prefix.includes("'") ? "\n';" : ''
    assert.equal(checkUp(`${prefix}-- previous-release: ${plan}${end}\nDROP TABLE stores;`).length, 1)
  }
})

test('frozen up files and new down files need no prerequisite', () => {
  const history = new Map(released).set('000003_themes.up.sql', 'DROP TABLE legacy;')
  const manifest = freeze(history)
  assert.deepEqual(checkMigrations(new Map([...history, [newUp, 'SELECT 1;'], ['000004_change.down.sql', 'DROP TABLE stores;']]), manifest), [])
  assert.match(checkMigrations(released, manifest).join('\n'), /changed after it was released/)
})

test('only unconditional creations earlier in this file own the table or column', () => {
  assert.deepEqual(checkUp(`CREATE TEMP TABLE stage(id int); ALTER TABLE stage DROP COLUMN id;
    SET LOCAL lock_timeout = '1s'; DROP TABLE stage; ALTER TABLE stores ADD COLUMN "x" int, DROP COLUMN x;
    CREATE TABLE "a, !"(id int); REVOKE ALL ON TABLE "a, !" FROM PUBLIC;`), [])
  for (const sql of [
    'DROP TABLE stage; CREATE TABLE stage(id int);',
    'CREATE TABLE IF NOT EXISTS stage(id int); DROP TABLE stage;',
    'ALTER TABLE stores ADD COLUMN IF NOT EXISTS x int, DROP COLUMN x;',
    'ALTER TABLE stores ADD COLUMN IF NOT EXISTS x int, DROP COLUMN "column";',
    'CREATE TABLE stage(id int); SET search_path TO other; DROP TABLE stage;',
    'ALTER TABLE stores ADD COLUMN x int; ALTER TABLE themes DROP COLUMN x;',
    'CREATE TABLE a.stage(id int); DROP TABLE b.stage;',
    'CREATE TABLE stage(id int); DROP TABLE stage, stores;',
  ]) assert.ok(checkUp(sql).length, sql)
})

test('comments, SQL literals and procedural bodies do not become top-level DDL', () => {
  const inert = `/* DROP TABLE x; /* nested */ DROP TABLE y; */
    SELECT 'it''s; DROP TABLE x;', E'quote\\\'; DROP TABLE y;', "x; DROP TABLE y;";
    -- DROP TABLE legacy;
    DO $body$ BEGIN DROP TABLE hidden; EXECUTE 'DROP TABLE dynamic'; END $body$;
    SELECT $$DROP TABLE quoted;$$;
    ALTER TABLE stores ADD CHECK (name IN ('a','b')), DROP CONSTRAINT old;
    ALTER TABLE stores ALTER COLUMN id TYPE bigint;
    REVOKE ALL ON FUNCTION f(uuid) FROM PUBLIC;`
  assert.deepEqual(checkUp(inert), [])
  assert.match(checkUp(inert + 'DROP /* reason */ TABLE visible;').join('\n'), /drop table visible/i)
})

test('freeze CLI preserves history and stops at the applied version', (t) => {
  const root = mkdtempSync(join(tmpdir(), 'migration-freeze-'))
  t.after(() => rmSync(root, { recursive: true, force: true }))
  const dir = join(root, 'db/migrations')
  const manifest = join(root, 'db/migrations.sum')
  mkdirSync(dir, { recursive: true })
  for (const [name, sql] of released) writeFileSync(join(dir, name), sql)
  for (const version of ['000004', '000005']) {
    for (const kind of ['up', 'down']) writeFileSync(join(dir, `${version}_add.${kind}.sql`), 'SELECT 1;')
  }
  writeFileSync(manifest, sum)
  const cli = fileURLToPath(new URL('./check-migrations.mjs', import.meta.url))
  const run = (...args) => spawnSync(process.execPath, [cli, '--freeze', ...args], { cwd: root, encoding: 'utf8' })
  assert.equal(run('4').status, 0)
  const saved = readFileSync(manifest, 'utf8')
  assert.ok(saved.startsWith(sum))
  assert.match(saved, /000004_add.up.sql/)
  assert.doesNotMatch(saved, /000005/)
  for (const args of [[], ['3'], ['6'], ['bad'], ['4', '5']]) assert.notEqual(run(...args).status, 0)
  writeFileSync(join(dir, '000005_add.up.sql'), 'DROP TABLE stores;')
  assert.notEqual(run('5').status, 0)
  writeFileSync(join(dir, '000003_themes.up.sql'), 'SELECT 2;')
  assert.notEqual(run('4').status, 0)
  assert.equal(readFileSync(manifest, 'utf8'), saved)
})

test('dropping or renaming a view or routine requires the previous release', () => {
  for (const kind of ['VIEW', 'MATERIALIZED VIEW', 'FUNCTION', 'PROCEDURE', 'ROUTINE']) {
    const target = kind.includes('VIEW') ? 'public.v' : 'public.f(integer, text)'
    for (const op of [`DROP ${kind} IF EXISTS ${target} CASCADE`, `ALTER ${kind} ${target} RENAME TO newer`]) {
      assert.equal(checkUp(op).length, 1, op)
      assert.deepEqual(checkUp(`-- previous-release: ${plan}\n${op}`), [])
    }
  }
  const create = "CREATE FUNCTION f(n integer) RETURNS integer AS 'SELECT 1' LANGUAGE sql;"
  for (const sql of [
    `${create} DROP ROUTINE f(integer);`,
    `${create} ALTER FUNCTION f(integer) RENAME TO renamed; DROP FUNCTION renamed(integer);`,
    "CREATE PROCEDURE f() LANGUAGE sql AS 'SELECT 1'; DROP PROCEDURE f();",
    'CREATE VIEW v AS SELECT 1; ALTER VIEW v RENAME TO renamed; DROP VIEW renamed;',
    'CREATE MATERIALIZED VIEW v AS SELECT 1; DROP MATERIALIZED VIEW v;',
    'CREATE OR REPLACE VIEW v AS SELECT 1;',
  ]) assert.deepEqual(checkUp(sql), [], sql)
  for (const sql of [
    `${create} DROP FUNCTION f(text);`,
    "CREATE FUNCTION f(OUT integer) AS 'SELECT 1' LANGUAGE sql; DROP FUNCTION f(integer);",
    `${create} DROP FUNCTION f(integer), legacy();`,
    `${create.replace('CREATE', 'CREATE OR REPLACE')} DROP FUNCTION f(integer);`,
    'CREATE OR REPLACE VIEW v AS SELECT 1; DROP VIEW v;',
    'DROP PROCEDURE legacy;',
  ]) assert.ok(checkUp(sql).length, sql)
})

function fixture(t, frozen = true) {
  const root = mkdtempSync(join(tmpdir(), 'freeze-base-'))
  t.after(() => rmSync(root, {recursive: true, force: true}))
  const file = (name, body) => writeFileSync(join(root, name), body)
  const run = (bin, args) => spawnSync(bin, args, {cwd: root, encoding: 'utf8'})
  const git = (...args) => assert.equal(run('git', args).status, 0)
  mkdirSync(join(root, 'db/migrations'), {recursive: true})
  mkdirSync(join(root, 'packages/go/platform/schemaversion'), {recursive: true})
  const files = new Map()
  mkdirSync(join(root, 'services/db-migrator/internal/bootstrap'), {recursive: true})
  const metadata = {}
  const add = (n, sql) => {
    metadata[n] = {down: true}
    file('services/db-migrator/internal/bootstrap/reversibility.json', JSON.stringify(metadata))
    for (const kind of ['up', 'down']) {
      const name = String(n).padStart(6, '0') + '_fixture.' + kind + '.sql'
      files.set(name, kind === 'up' ? sql : 'SELECT 1;')
      file('db/migrations/' + name, files.get(name))
    }
    file('packages/go/platform/schemaversion/check.go', 'package schemaversion\nconst Head = ' + n + '\n')
  }
  const save = () => file('db/migrations.sum', freeze(files))
  add(1, 'SELECT 1;')
  save()
  if (frozen) file('db/migrations.frozen.json', '{}\n')
  git('init', '-q')
  git('add', '.')
  git('-c', 'user.name=fixture', '-c', 'user.email=test@localhost', 'commit', '-qm', 'base')
  const check = () => run(process.execPath, [fileURLToPath(new URL('./check-migrations.mjs', import.meta.url)), '--base', 'HEAD'])
  return {add, save, check, file, root}
}

test('after the freeze a released sum line cannot change against the base', t => {
  const f = fixture(t)
  f.file('db/migrations.sum', '')
  assert.match(f.check().stderr, /released/)
  f.add(1, 'SELECT 2;')
  f.save()
  assert.match(f.check().stderr, /released/)
})
test('removing the freeze marker is refused against the base', t => {
  const f = fixture(t)
  rmSync(join(f.root, 'db/migrations.frozen.json'))
  assert.match(f.check().stderr, /marker/)
})
test('before the freeze the baseline may still be regenerated', t => {
  const f = fixture(t, false)
  f.add(1, 'SELECT 2;')
  f.save()
  assert.equal(f.check().status, 0)
})
test('appended migrations are frozen in the same change', t => {
  const f = fixture(t)
  f.add(2, 'SELECT 2;')
  assert.match(f.check().stderr, /sum/)
  f.save()
  assert.equal(f.check().status, 0)
  f.add(4, 'SELECT 4;')
  f.save()
  assert.match(f.check().stderr, /gap/)
})
test('non-transactional statements are refused in appended migrations', t => {
  const f = fixture(t)
  for (const sql of ['CREATE INDEX CONCURRENTLY idx ON t(n)', 'COMMIT', 'BEGIN','VACUUM','ALTER SYSTEM RESET ALL', "ALTER TYPE color ADD VALUE 'red'", 'END WORK','START TRANSACTION','PREPARE TRANSACTION \'x\'']) {
    f.add(2, 'SELECT 1; -- fixture\n' + sql)
    f.save()
    assert.match(f.check().stderr, /single transaction/, sql)
  }
})
test('the schema head constant matches the newest migration', t => {
  const f = fixture(t)
  f.add(2, 'SELECT 2;')
  f.save()
  f.file('packages/go/platform/schemaversion/check.go','const Head = 1\n')
  assert.match(f.check().stderr, /Head/)
})
test('freezing a new destructive change in the same commit still requires a prerequisite', t => {
  const f = fixture(t)
  f.add(2, 'DROP TABLE stores;')
  f.save()
  assert.match(f.check().stderr, /previous-release/)
})

test('a migration without an explicit rollback declaration fails the gate', t => {
  const f = fixture(t)
  f.add(2, 'SELECT 2;')
  f.save()
  f.file('services/db-migrator/internal/bootstrap/reversibility.json', '{"1":{"down":true}}')
  assert.match(f.check().stderr, /reversibility.json.*2/)
})
