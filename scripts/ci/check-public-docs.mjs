import { execFileSync } from 'node:child_process'
import { existsSync, readFileSync } from 'node:fs'

const markdown = /\.(?:md|mdx|markdown)$/i
const internal = /(?:\bdocs\/(?:plan|product|ops|ai|benchmarks|audit|design|brand)\/|\bProject_W_\w+\.md\b|\barchive\/woo-saas-v2\b|\.merqa-dev\/)/i
const han = /\p{Script=Han}/u

export function checkDocument(path, contents) {
  if (!markdown.test(path)) return []
  const problems = []
  if (internal.test(path) || han.test(path)) problems.push(path + ': use a public English filename')
  for (const [index, line] of contents.toString().split(/\r?\n/).entries()) {
    const where = path + ':' + (index + 1)
    if (internal.test(line)) problems.push(where + ': private document reference')
    // Keep the zh-CN column of the five-language glossary. Check all other cells.
    const prose = path === 'packages/web/i18n/GLOSSARY.md'
      ? line.replace(/^(\|(?:[^|]+\|){4})[^|]+\|\s*$/, '$1')
      : line
    if (han.test(prose)) problems.push(where + ': use English prose')
  }
  return problems
}

if (import.meta.main) {
  const paths = execFileSync('git', ['ls-files', '-z', '--cached', '--others', '--exclude-standard'], { encoding: 'utf8', maxBuffer: 16 << 20 })
  const problems = []
  for (const path of paths.split('\0')) {
    if (markdown.test(path) && existsSync(path)) problems.push(...checkDocument(path, readFileSync(path, 'utf8')))
  }
  if (problems.length) {
    console.error(problems.join('\n'))
    process.exitCode = 1
  } else console.log('check-public-docs: ok')
}
