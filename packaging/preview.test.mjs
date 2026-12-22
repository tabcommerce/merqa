import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { fileURLToPath } from 'node:url'
import { load } from 'js-yaml'

const cwd = fileURLToPath(new URL('.', import.meta.url))
test('native installs and trials use one shop origin', () => {
  execFileSync('python3', ['-I', '-c', `
import runpy
env = runpy.run_path("native/merqa")["environment"]
g = env.__globals__
g.update(keys=dict(RUNTIME_PASSWORD="x", PAYMENT_PASSWORD="y"), cfg=dict(shop="shop.test",owner="x@y",proxy=False),local=False)
for proxy in [False, True]:
    g["cfg"].update(proxy=proxy)
    assert env()["PREVIEW_ORIGIN"] == env()["ADMIN_ORIGIN"] == "https://shop.test"
    assert "MERQA_PREVIEW_LISTEN_ADDR" not in env()
g.update(local=True)
g["cfg"].update(port=32101,shop="localhost")
assert env()["PREVIEW_ORIGIN"] == env()["ADMIN_ORIGIN"] == "http://localhost:32101"
assert "PREVIEW_DOMAIN" not in env()
`], { cwd })
})

test('Compose and 1Panel use one upstream', () => {
  const check = service => {
    assert.equal(service.environment.PREVIEW_ORIGIN, service.environment.ADMIN_ORIGIN)
    assert.equal(service.ports.length, 1)
    assert.ok(service.ports[0].endsWith(':8080'))
  }
  check(load(readFileSync(join(cwd, 'compose/compose.yaml'), 'utf8')).services.merqa)
  {
    const dir = mkdtempSync(join(tmpdir(), 'panel-'))
    try {
      execFileSync(process.execPath,['1panel/build.mjs',dir],{cwd})
      check(load(readFileSync(join(dir,'merqa/1.0/docker-compose.yml'),'utf8')).services.merqa)
    } finally { rmSync(dir,{recursive:true,force:true}) }
  }
})
