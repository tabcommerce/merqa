// Every error code the API can return resolves to a specific class (x1 "Catalog coverage test").
// packages/contracts/errors/codes.json is written by the server's go/ast exporter (fix track B3); F1 committed a
// provisional scan of NewHumaError and huma.ErrorXXX call sites in services/api and packages/go until it lands.
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

import { describe, expect, it } from 'vitest'

import { classify } from './classify'
import { normalizeError } from './normalize'

const CODES_FILE = resolve(fileURLToPath(import.meta.url), '../../../../contracts/errors/codes.json')

type Entry = { code: string; status: number[] }

function load(): Entry[] {
  const raw = JSON.parse(readFileSync(CODES_FILE, 'utf8')) as unknown
  const list = Array.isArray(raw) ? raw : (raw as { codes?: unknown }).codes
  if (!Array.isArray(list)) throw new Error(`${CODES_FILE}: expected an array of {code, status}`)
  return list.map((e: { code: string; status?: number | number[] }) => ({ code: e.code, status: Array.isArray(e.status) ? e.status : [e.status ?? 0] }))
}

describe('code coverage', () => {
  it('every server code resolves to a specific class', () => {
    const entries = load()
    expect(entries.length).toBeGreaterThan(200)
    const generic: string[] = []
    for (const { code, status } of entries) {
      for (const s of status) {
        const { source } = classify(normalizeError({ status: s, code, message: '' }))
        if (source !== 'code' && source !== 'family') generic.push(`${code} (${s})`)
      }
    }
    expect(generic).toEqual([])
  })
})
