// L1 feedback for a source delta. Full builds and repository gates run at L2/L3.
import { execFileSync } from 'node:child_process'
import { existsSync, readdirSync } from 'node:fs'
import { dirname, join, relative, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { collectChangedFiles, resolveGitRef } from './plan-harness-lib.mjs'
import { offlineEnvironment, workspacePackages } from './verify-cache.mjs'
import { goParallelism, webConcurrency } from './verify-parallelism.mjs'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const env = offlineEnvironment(process.env)
env.GOFLAGS ||= '-trimpath'
const within = (file, dir) => file.startsWith(`${dir}/`)
const git = args => execFileSync('git', args, { cwd: root, encoding: 'utf8' }).trim()

function run(command, args, { capture = false, cwd = root } = {}) {
  console.log(`$ ${command} ${args.join(' ')}`)
  return execFileSync(command, args, { cwd, env, encoding: 'utf8', stdio: ['ignore', capture ? 'pipe' : 'inherit', 'inherit'] })
}

function changedGoPackages(files, modules) {
  const all = modules.map(dir => `./${dir}/...`)
  if (files.some(file => /^go\.work(?:\.sum)?$|^db\/migrations\//.test(file))) return all
  return [...new Set(modules.flatMap(dir => {
    const changed = files.filter(file => within(file, dir))
    if (changed.some(file => file === `${dir}/go.mod` || file === `${dir}/go.sum`)) return [`./${dir}/...`]
    return changed.filter(file => /\.go$/.test(file)).map(dirname)
      .filter(pkg => existsSync(join(root, pkg)) && readdirSync(join(root, pkg)).some(file => file.endsWith('.go')))
      .map(pkg => `./${pkg}`)
  }))].sort()
}

function verifyGo(files) {
  const modules = JSON.parse(run('go', ['work', 'edit', '-json'], { capture: true })).Use.map(({ DiskPath }) => relative(root, resolve(root, DiskPath)))
  const packages = changedGoPackages(files, modules)
  if (packages.length) {
    const parallel = ['-p', goParallelism()]
    run('go', ['vet', ...parallel, ...packages])
    if (!env.PROJECTW_TEST_DSN) {
      env.PROJECTW_TEST_DSN = run('go', ['run', './services/db-migrator/cmd/testdb', 'up'], { capture: true }).trim().split('\n').pop()
    }
    run('go', ['test', ...parallel, ...packages])
  } else console.log('No changed Go packages')
  if (files.some(file => /^(services\/api\/|packages\/contracts\/|scripts\/openapi\/|go\.work)/.test(file))) run('pnpm', ['openapi:check'])
}

function changedWebPackages(files, packages) {
  if (files.some(file => /^(package\.json|pnpm-(?:lock\.yaml|workspace\.yaml))$/.test(file))) return packages
  const selected = new Set(packages.filter(pkg => files.some(file => within(file, pkg.dir))).map(pkg => pkg.name))
  for (let size = -1; size !== selected.size;) {
    size = selected.size
    for (const pkg of packages) {
      const depends = Object.assign({}, pkg.manifest.dependencies, pkg.manifest.devDependencies, pkg.manifest.peerDependencies)
      if (Object.entries(depends).some(([name, version]) => version.startsWith('workspace:') && selected.has(name))) selected.add(pkg.name)
    }
  }
  return packages.filter(pkg => selected.has(pkg.name))
}

function verifyWeb(files) {
  const packages = changedWebPackages(files, workspacePackages(root))
  for (const check of ['i18n', 'error-ui']) {
    run('node', [`scripts/ci/check-${check}.mjs`])
  }
  if (!packages.length) {
    console.log('No changed Web packages')
    return
  }
  const filters = list => list.flatMap(({ name }) => ['--filter', name])
  const recursive = ['-r', `--workspace-concurrency=${webConcurrency()}`, '--no-bail']
  const types = packages.filter(pkg => pkg.scripts.typecheck)
  if (types.length) run('pnpm', [...recursive, ...filters(types), 'typecheck'])
  const vitest = packages.filter(pkg => pkg.scripts.test?.includes('vitest run'))
  if (vitest.length) run('pnpm', [...recursive, ...filters(vitest), 'exec', 'vitest', 'run'])
  const other = packages.filter(pkg => pkg.scripts.test && !vitest.includes(pkg))
  if (other.length) run('pnpm', [...recursive, ...filters(other), 'test'])
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const [mode, ...rest] = process.argv.slice(2)
  const args = rest.filter(arg => arg !== '--')
  if (!['go', 'web'].includes(mode) || (args.length && (args.length !== 2 || args[0] !== '--base'))) {
    throw new Error('usage: verify-fast.mjs go|web [--base <ref>]')
  }
  const base = args.length ? resolveGitRef(root, args[1]) : git(['merge-base', 'HEAD', 'main'])
  const files = collectChangedFiles(root, base)
  if (mode === 'go') verifyGo(files)
  else verifyWeb(files)
}
