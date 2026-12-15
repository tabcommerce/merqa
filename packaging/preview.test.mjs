import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { fileURLToPath } from 'node:url'
import { load } from 'js-yaml'

const cwd = fileURLToPath(new URL('.', import.meta.url))
test('native installs and trials expose only a fixed third origin', () => {
  execFileSync('python3', ['-I', '-c', `
import runpy
env = runpy.run_path("native/merqa")["environment"]
g = env.__globals__
g.update(keys=dict(RUNTIME_PASSWORD="x", PAYMENT_PASSWORD="y"), cfg=dict(shop="shop.test",admin="shop.test",owner="x@y",proxy=False),local=False)
assert env()["PREVIEW_ORIGIN"] == "https://shop.test:9443"
assert env()["MERQA_PREVIEW_LISTEN_ADDR"] == ":9443"
g["cfg"].update(proxy=True)
assert env()["MERQA_PREVIEW_LISTEN_ADDR"] == "127.0.0.1:9080"
g.update(local=True)
g["cfg"].update(port=32101,preview_port=32102,shop="localhost",admin="127.0.0.1")
assert env()["PREVIEW_ORIGIN"] == "http://localhost:32102"
assert env()["MERQA_PREVIEW_LISTEN_ADDR"] == "127.0.0.1:32102"
assert env()["ADMIN_ORIGIN"] == "http://127.0.0.1:32101"
assert "PREVIEW_DOMAIN" not in env()
`], { cwd })
})

test('Compose and both 1Panel layouts publish the preview upstream on loopback', () => {
  const check = service => {
    assert.equal(service.environment.MERQA_PREVIEW_LISTEN_ADDR, ':9080')
    assert.ok(service.ports.some(port => port.startsWith('127.0.0.1:') && port.endsWith(':9080')))
    assert.ok(!service.environment.PREVIEW_ORIGIN.includes('{token}'))
  }
  check(load(readFileSync(join(cwd, 'compose/compose.yaml'), 'utf8')).services.merqa)
  for (const mode of ['port','subdomains']) {
    const dir = mkdtempSync(join(tmpdir(), 'panel-'))
    try {
      execFileSync(process.execPath,['1panel/build.mjs',dir,mode],{cwd})
      check(load(readFileSync(join(dir,'merqa/1.0/docker-compose.yml'),'utf8')).services.merqa)
    } finally { rmSync(dir,{recursive:true,force:true}) }
  }
})
