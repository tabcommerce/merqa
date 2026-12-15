// Populate a fresh release staging directory. No download or Node runtime is
// required in the installed store. Preserve each supplier's notices separately.
import { copyFileSync, cpSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fetchArtifact, loadLock } from './fetch-artifacts.mjs'

const [target, dest] = process.argv.slice(2)
const lock = loadLock()
const renderer = 'merqa-render-' + target
if (!lock[renderer] || !dest) throw new Error('expected OS-ARCH and a new staging directory')
const temp = mkdtempSync(join(tmpdir(), 'merqa-components-'))
try {
  const components = {}
  mkdirSync(dest)
  mkdirSync(join(dest, 'notices'))
  for (const key of ['admin-dist', renderer]) {
    const source = join(temp, key)
    const { version, sha256 } = lock[key]
    await fetchArtifact(key, lock[key], source)
    components[key] = { version, sha256 }
    const file = key === renderer ? 'merqa-render' : 'dist'
    cpSync(join(source, file), join(dest, key === renderer ? file : 'admin'), { recursive: true })
    copyFileSync(join(source, 'THIRD_PARTY_NOTICES'), join(dest, 'notices', key + '.txt'))
  }
  for (const name of ['LICENSE', 'LICENSE-BINARIES', 'packaging/THIRD_PARTY_NOTICES.md']) {
    copyFileSync(new URL('../' + name, import.meta.url), join(dest, name.split('/').at(-1)))
  }
  writeFileSync(join(dest, 'components.json'), JSON.stringify(components, null, 2) + '\n')
} finally {
  rmSync(temp, { recursive: true, force: true })
}
