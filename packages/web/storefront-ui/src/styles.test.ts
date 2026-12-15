// The sheets hold only what the kit draws: a class no component uses, or a
// token nothing sets, is a leftover. (Radix sets its own --radix-* at run time.)
import { readdirSync, readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'

const read = (dir: string, kind: RegExp) => readdirSync(new URL(dir, import.meta.url))
  .filter((name) => kind.test(name) && !name.includes('.test.'))
  .map((name) => readFileSync(new URL(dir + name, import.meta.url), 'utf8')).join('\n')
const css = read('./styles/', /\.css$/).replace(/\/\*[\s\S]*?\*\//g, '')
const source = read('./', /\.tsx?$/)
const every = (text: string, pattern: RegExp) => [...new Set([...text.matchAll(pattern)].map((match) => match[1]!))]

describe('kit styles', () => {
  it('style only classes the components draw', () => {
    const composed = every(source, /(loom-[\w-]+)\$\{/g)
    const classes = every(css, /\.((?:loom|tabui)-[\w-]+)/g)
    expect(classes.length).toBeGreaterThan(50)
    expect(classes.filter((name) => !source.includes(name) && !composed.some((start) => name.startsWith(start)))).toEqual([])
  })

  it('read only tokens that are set or carry a fallback', () => {
    const set = new Set(every(css, /(--[\w-]+)\s*:/g))
    expect(every(css, /var\((--(?!radix-)[\w-]+)\)/g).filter((name) => !set.has(name) && !source.includes(name))).toEqual([])
  })

  it('load every sheet', () => {
    const index = readFileSync(new URL('./styles/index.css', import.meta.url), 'utf8')
    const sheets = readdirSync(new URL('./styles/', import.meta.url)).filter((name) => name !== 'index.css')
    expect(sheets.filter((name) => !index.includes(`./${name}`))).toEqual([])
  })

  it('stay within this repository', () => {
    expect(`${css}${source}`).not.toMatch(/@import\s+["'](?!\.\/)|from\s+["']@tabcommerceio/)
  })
})
