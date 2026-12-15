import { execFileSync } from 'node:child_process'
import { existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, realpathSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { pathToFileURL } from 'node:url'

export const closedRoots = [
  'packages/go/engine', 'services/server/cmd/merqa-render',
  'apps/admin', 'packages/web/theme-editor', 'services/cli', 'scripts/release/theme-cli',
  'scripts/release/admin-artifacts', 'packages/web/loom-ui.commit',
]
const privateRepo = /(?:(?:github\.com|gitlab\.com|git[.][\w.-]+)[/:][\w.-]+\/|tabcommerce\.io\/|merqa\.io\/)(?:merqa-admin|merqa-render|merqa-cli|loom-ui)(?:\b|\/)/i
const adminBundle = /merqa-Boot__(?:Side|Mark|Work)|(?:admin[-/]dist|dist\/admin|admin\/assets)\/[\w./-]+\.(?:html|js|css)\b|<title>Merqa Admin<\/title>/i
const splitMarker = /tabcommerce\.io\/(?:engine|cli)\b|apps\/admin\/src\/|packages\/web\/theme-editor\/src\/|routes\/editor\/dist\/editor\.js|@tabcommerceio\/tabui\b/

export function scanFile(path, bytes) {
  const closed = closedRoots.some(dir => path === dir || path.startsWith(dir + '/'))
  const content = bytes.toString('latin1')
  if (closed || privateRepo.test(content) || adminBundle.test(path) || adminBundle.test(content) ||
      /(?:^|\/)(?:admin-dist|admin\/dist|dist\/admin)\//i.test(path) || splitMarker.test(content)) {
    throw new Error(`closed component in ${path}`)
  }
}

function scanTree(root, prefix = '') {
  for (const entry of readdirSync(join(root, prefix), { withFileTypes: true })) {
    const path = prefix + entry.name
    if (entry.isDirectory()) scanTree(root, path + '/')
    else if (entry.isFile()) scanFile(path, readFileSync(join(root, path)))
    else throw new Error(`unexpected link or special file: ${path}`)
  }
}

export function checkCleanRoom(repo = process.cwd()) {
  // Go compares GOWORK against the physical cwd (macOS /var is a symlink).
  const temp = realpathSync(mkdtempSync(join(tmpdir(), 'merqa-build-')))
  try {
    const cwd = join(temp, 'src')
    const bin = join(temp, 'merqa-server')
    mkdirSync(cwd)
    const archive = join(temp, 'source.tar')
    const tools = { PATH: process.env.PATH, HOME: temp, GIT_CONFIG_NOSYSTEM: '1' }
    execFileSync('git', ['archive', '--format=tar', '-o', archive, 'HEAD'], { cwd: repo, env: tools })
    execFileSync('tar', ['-xf', archive], { cwd, env: tools })
    scanTree(cwd)

    // Allow only the installed toolchain and checksum-verified module downloads.
    // No inherited HOME, Go build cache, Go configuration or VCS credentials.
    const env = {
      GOWORK: existsSync(join(cwd, 'go.work')) ? join(cwd, 'go.work') : 'off',
      PATH: process.env.PATH, HOME: temp, TMPDIR: temp, GOTMPDIR: temp,
      GOFLAGS: '-trimpath -modcacherw', GOENV: 'off', GOAUTH: 'off', GOVCS: '*:off',
      GIT_CONFIG_NOSYSTEM: '1', GIT_TERMINAL_PROMPT: '0',
    }
    const downloads = join(execFileSync('go', ['env', 'GOMODCACHE'], { encoding: 'utf8' }).trim(), 'cache/download')
    env.GOPROXY = pathToFileURL(downloads).href + ',https://proxy.golang.org'
    execFileSync('go', ['build', '-trimpath', '-o', bin, './services/server/cmd/merqa-server'],
      { cwd, env, stdio: 'inherit' })
    scanFile('merqa-server', readFileSync(bin))
  } finally {
    // Toolchains downloaded by Go may be read-only even with -modcacherw.
    const modules = join(temp, 'go/pkg/mod')
    if (existsSync(modules)) execFileSync('chmod', ['-R', 'u+w', modules])
    rmSync(temp, { recursive: true, force: true })
  }
}

if (import.meta.main) {
  if (process.argv.slice(2).some(arg => arg !== '--strict')) throw new Error('expected [--strict]')
  checkCleanRoom()
  console.log('Clean build passed with no exceptions.')
}
