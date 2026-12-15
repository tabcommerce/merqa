import { execFileSync } from 'node:child_process'
import { readFileSync } from 'node:fs'
import { posix } from 'node:path'
import { fileURLToPath } from 'node:url'

export const REGISTERED_EXCEPTIONS = []

export function engineProblems(path, source) {
  // Match the module anywhere, including grouped declarations, test imports
  // and either side of replace. Workspace use lines name a directory instead.
  const problems = []
  for (const [index, line] of source.split('\n').entries()) {
    const localEngine = !path.endsWith('.go') && line.split(/[\s"`]+/).some((token) =>
      token.endsWith('/engine') && posix.join(posix.dirname(path), token) === 'packages/go/engine')
    if (line.includes('tabcommerce.io/' + 'engine') || localEngine) {
      problems.push(`${path}:${index + 1}`)
    }
  }
  return problems
}

export function repositoryProblems() {
  const paths = execFileSync('git', ['ls-files', '-z', '--cached', '--others', '--exclude-standard',
    '--', '*.go', 'go.mod', '*/go.mod', 'go.work', '*/go.work'], { encoding: 'utf8', maxBuffer: 64 << 20 })
  return paths.split('\0').filter(Boolean).flatMap((path) => {
    try {
      return engineProblems(path, readFileSync(path, 'utf8'))
    } catch (error) {
      if (error.code === 'ENOENT') return [] // deleted in this worktree
      throw error
    }
  })
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const problems = repositoryProblems()
  if (problems.length) {
    console.error(`check-no-engine: forbidden engine references\n${problems.join('\n')}`)
    process.exitCode = 1
  } else {
    console.log('check-no-engine: ok')
  }
}
