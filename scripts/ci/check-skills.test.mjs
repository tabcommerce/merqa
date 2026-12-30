import assert from 'node:assert/strict'
import { lstatSync, readFileSync, readdirSync } from 'node:fs'
import { dirname, join, resolve, sep } from 'node:path'
import test from 'node:test'
import { load } from 'js-yaml'

const root = join(import.meta.dirname, '../..')
const skills = join(root, '.agents/skills')

function readGuide(path) {
  assert.ok(lstatSync(path).isFile(), path + ': expected a regular file')
  const source = readFileSync(path, 'utf8')
  for (const [, target] of source.matchAll(/\]\(([^#\s)]+)(?:#[^)]*)?\)/g)) {
    if (/^https?:/.test(target)) continue
    const file = resolve(dirname(path), target)
    assert.ok(file.startsWith(root + sep) && lstatSync(file, { throwIfNoEntry: false })?.isFile(),
      path + ': missing repository file ' + target)
  }
  return source
}

function validate(name, source) {
  assert.match(name, /^[a-z0-9]+(?:-[a-z0-9]+)*$/)
  assert.ok(name.length <= 64)
  const match = /^---\r?\n([\s\S]*?)\r?\n---\r?\n([\s\S]*)$/.exec(source)
  assert.ok(match, name + ': missing front matter')
  const data = load(match[1])
  assert.equal(data?.name, name)
  assert.ok(typeof data.description === 'string' && data.description.trim(), name + ': missing description')
  assert.ok(match[2].trim(), name + ': empty instructions')
}

test('skill metadata identifies its directory and provides discovery text', () => {
  const valid = '---\nname: review\ndescription: Review an order change\n---\nCheck the final balance.'
  validate('review', valid)
  assert.throws(() => validate('renamed', valid))
  assert.throws(() => validate('review', valid.replace('Review an order change', '')))
  assert.throws(() => validate('review', valid.split('Check')[0]))
})

test('the agent guide links to each self-contained repository skill', () => {
  const guide = readGuide(join(root, 'AGENTS.md'))
  const links = [...guide.matchAll(/\]\(\.agents\/skills\/([^/\s]+)\/SKILL\.md\)/g)].map(m => m[1])
  assert.ok(links.length, 'no skills linked from AGENTS.md')
  assert.ok(lstatSync(skills).isDirectory())
  const names = readdirSync(skills, { withFileTypes: true })
    .filter(entry => entry.isDirectory()).map(entry => entry.name)
  assert.deepEqual([...new Set(links)].sort(), names.sort())
  for (const name of names) {
    validate(name, readGuide(join(skills, name, 'SKILL.md')))
  }
})
