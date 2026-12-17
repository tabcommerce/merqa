import test from 'node:test'
import { execFile } from 'node:child_process'
import { createServer } from 'node:http'
import { promisify } from 'node:util'
import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { gzipSync } from 'node:zlib'
import { copyFileSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { tmpdir } from 'node:os'
import { fetchArtifact, loadLock } from './fetch-artifacts.mjs'

const sha = data => createHash('sha256').update(data).digest('hex')
const api = sha(readFileSync(new URL('../packages/contracts/openapi/admin-api.openapi.yaml', import.meta.url)))

function archive(name = 'dist/app.js', body = 'ok', type = '0') {
  const block = Buffer.alloc(512)
  block.write(name)
  block.write('0000644', 100)
  block.write(body.length.toString(8).padStart(11, '0'), 124)
  block.fill(32, 148, 156)
  block.write(type, 156)
  block.write('ustar', 257)
  block.write(block.reduce((a, b) => a + b).toString(8).padStart(6, '0') + '\0 ', 148)
  return gzipSync(Buffer.concat([block, Buffer.from(body), Buffer.alloc(1536 - body.length)]))
}

function fixture(t, data = archive()) {
  const root = mkdtempSync(join(tmpdir(), 'artifact-'))
  t.after(() => rmSync(root, { recursive: true, force: true }))
  const entry = { version: '1.0', url: 'https://example.org/admin.tar.gz', size: data.length,
    sha256: sha(data), openapi_sha256: api }
  const options = { cache: join(root, 'cache'), offline: '', request: async () => new Response(data) }
  const dest = join(root, 'out')
  return { root, entry, dest, options, run: () => fetchArtifact('admin-dist', entry, dest, options) }
}

test('an admin artifact with source maps or source paths is refused', async t => {
  for (const data of [archive('dist/main.js.map'), ...['//# sourceMappingURL=inline', '/home/user/project/app.ts',
    'apps/' + 'admin/src/App.tsx', 'https://build.' + 'internal', 'sk_live_' + 'a'.repeat(26)].map(s => archive('app.js', s))]) {
    const f = fixture(t, data)
    await assert.rejects(f.run(), /unsafe admin/)
    assert.equal(existsSync(f.dest), false)
  }
})

test('library code and interface text are not mistaken for leaks', async t => {
  for (const text of ['this.' + 'local.length', 'error.' + 'internal===!0', 'new URL("http://' + 'localhost")', 'X({"src/main/core.js"(u,l){}})',
    's?"new-password' + '":"current-password"', '"PayPal Client Secret' + '":"PayPal-Client-Secret"']) {
    const f = fixture(t, archive('app.js', text))
    await f.run()
    assert.equal(readFileSync(join(f.dest, 'app.js'), 'utf8'), text)
  }
  for (const text of ['x("src/app/App.tsx")', '{token:"' + 'a1B2c3D4'.repeat(3) + '"}', 'postgres://merqa:' + 'hunter2@db/merqa', 'http://10.' + '1.2.3/']) {
    await assert.rejects(fixture(t, archive('app.js', text)).run(), /unsafe admin/, text)
  }
})

test('a wrong digest is refused before unpacking', async t => {
  const f = fixture(t, Buffer.from('not gzip'))
  f.entry.sha256 = 'a'.repeat(64)
  await assert.rejects(f.run(), /SHA-256/)
  f.entry.size--
  await assert.rejects(f.run(), /size/)
  f.options.request = async () => Response.redirect('https://elsewhere.example/x')
  await assert.rejects(f.run(), /redirect/)
  f.entry.url = 'http://example.org/test'
  await assert.rejects(f.run(), /HTTPS/)
  assert.equal(existsSync(f.dest), false)
})

test('unsafe archive entries are refused', async t => {
  for (const [name, type] of [['/tmp/a'], ['../x'], ['a/../x'], ['C:\\bad'], ...'12346xL'.split('').map(k => ['link', k])]) {
    const f = fixture(t, archive(name, 'x', type))
    await assert.rejects(f.run(), /unsafe archive/)
    assert.equal(existsSync(f.dest), false)
  }
})

test('a verified artifact is reused without the network', async t => {
  const f = fixture(t)
  await f.run()
  f.options.request = () => assert.fail('unexpected network')
  const again = join(f.root, 'again')
  await fetchArtifact('admin-dist', f.entry, again, f.options)
  assert.equal(readFileSync(join(again, 'dist/app.js'), 'utf8'), 'ok')
  f.options.offline = f.root
  writeFileSync(join(f.root, 'admin.tar.gz'), Buffer.alloc(f.entry.size))
  await assert.rejects(f.run(), /SHA-256/)
  writeFileSync(join(f.root, 'admin.tar.gz'), archive())
  await fetchArtifact('admin-dist', f.entry, join(f.root, 'offline'), f.options)
})

test('an artifact built for another contract is refused', async t => {
  const f = fixture(t)
  f.options.offline = f.root
  f.entry.openapi_sha256 = 'b'.repeat(64)
  await assert.rejects(f.run(), /admin-dist.*openapi_sha256/)
  await assert.rejects(fetchArtifact('merqa-render-linux-amd64', { ...f.entry, protocol_version: 999 },
    f.dest, f.options), /merqa-render.*protocol_version/)
  // Exercise the real protocol reader even on a checkout preceding R1.
  const proto = join(f.root, 'packages/go/themeproto')
  mkdirSync(proto, { recursive: true })
  mkdirSync(join(f.root, 'packaging'))
  const script = join(f.root, 'packaging/fetch-artifacts.mjs')
  copyFileSync(new URL('./fetch-artifacts.mjs', import.meta.url), script)
  const render = await import(script)
  const binary = archive('merqa-render')
  writeFileSync(join(f.root, 'admin.tar.gz'), binary)
  const pin = { ...f.entry, protocol_version: 5, size: binary.length, sha256: sha(binary) }
  writeFileSync(join(proto, 'protocol.go'), 'package themeproto\nconst (\n WorkerProtocol = 6\n)\n')
  await assert.rejects(render.fetchArtifact('merqa-render-linux-amd64', pin, f.dest, f.options), /protocol_version mismatch/)
  pin.protocol_version = 6
  await render.fetchArtifact('merqa-render-linux-amd64', pin, f.dest, f.options)
  assert.equal(readFileSync(join(f.dest, 'merqa-render'), 'utf8'), 'ok')
  const entries = loadLock()
  assert.equal(Object.keys(entries).length, 6)
  assert.equal(entries['admin-dist'].openapi_sha256, api)
})

test('all six release artifacts have usable pins', () => {
  for (const [key, pin] of Object.entries(loadLock())) {
    assert.equal(pin.state, undefined, key)
    assert.ok(pin.size > 0)
    assert.match(pin.sha256, /^[a-f0-9]{64}$/)
    assert.ok(pin.url.startsWith('https://downloads.merqa.app/artifacts/' + pin.version + '/'))
  }
})

test('the native installer never follows a redirect to another download source', async t => {
  const requests = []
  const server = createServer((req, res) => {
    requests.push(req.url)
    if (req.url === '/latest') res.writeHead(302, { location: '/other' })
    else res.writeHead(404)
    res.end()
  })
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve))
  t.after(() => server.close())
  const base = 'http://127.0.0.1:' + server.address().port
  await assert.rejects(promisify(execFile)('sh', ['packaging/native/install.sh'],
    { env: { MERQA_DOWNLOAD_BASE: base } }), /HTTP 302/)
  assert.deepEqual(requests, ['/latest'])
})

test('the installer and merchant guides use the official release host', () => {
  for (const file of ['native/install.sh', '../README.md', '../docs/self-hosting/install.md']) {
    const text = readFileSync(new URL(file, import.meta.url), 'utf8')
    assert.ok(text.includes('https://downloads.merqa.app'), file)
    assert.doesNotMatch(text, /downloads\.merqa\.(com|io)\b/)
  }
})

test('both UI archives must match the current Admin contract before download', async t => {
  for (const name of ['admin-dist', 'theme-editor-local']) {
    const f = fixture(t)
    assert.equal(loadLock()[name].openapi_sha256, api)
    const stale = { ...f.entry, openapi_sha256: sha('previous contract') }
    await assert.rejects(fetchArtifact(name, stale, f.dest, {
      ...f.options, request: () => assert.fail('download before contract check'),
    }), new RegExp(name + '.*openapi_sha256'))
    assert.equal(existsSync(f.dest), false)
    await fetchArtifact(name, f.entry, f.dest, f.options)
    assert.equal(readFileSync(join(f.dest, 'dist/app.js'), 'utf8'), 'ok')
  }
})
