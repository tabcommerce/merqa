import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { load, dump } from 'js-yaml'
import { check, checkRepositoryPackaging } from './check-packaging.mjs'

const read = path => readFileSync(new URL('../../' + path, import.meta.url), 'utf8')
const docker = read('packaging/docker/Dockerfile')
const compose = read('packaging/compose/compose.yaml')

test('packaging files pin versions, run as non-root and keep postgres private', () => {
  check(docker, compose)
  for (const [pattern, replacement] of [[/@sha256:[a-f0-9]{64}/, ''], [/USER .*/, 'USER 0'], [/qpdf=[^ ]+/, 'qpdf'], [/imagemagick-6\.q16=[^ ]+/, 'imagemagick-6.q16']]) {
    assert.throws(() => check(docker.replace(pattern, replacement), compose))
  }
  assert.throws(() => check(docker.replace('"merqa-server", "healthcheck"', '"curl", "http://localhost:8080/healthz"'), compose), /listener-aware/)
  for (const service of ['postgres', 'merqa']) {
    const changed = load(compose)
    changed.services[service].restart = 'on-failure'
    assert.throws(() => check(docker, dump(changed)), /restart policy/)
  }
  assert.throws(() => check(docker, compose.replace('services:\n  postgres:', 'services:\n  postgres:\n    ports: ["5432:5432"]')))
  assert.throws(() => check(docker, compose.replace(', "--ready"]', ']')), /readiness/)
})

test('store cgroup bounds process and thread count', () => {
  assert.equal(load(compose).services.merqa.pids_limit, 320)
})

test('store image and Compose probe once per minute after startup', () => {
  const instruction = docker.match(/^HEALTHCHECK (.+?) CMD /m)?.[1]
  assert.deepEqual(instruction?.split(/\s+/).sort(), [
    '--interval=60s', '--retries=3', '--start-period=30s', '--timeout=5s',
  ])
  const { postgres, merqa } = load(compose).services
  assert.equal(postgres.healthcheck.start_interval, '1s')
  const { healthcheck } = merqa
  assert.deepEqual(healthcheck, { test: ['CMD', 'merqa-server', 'healthcheck', '--ready'], interval: '60s', retries: 3, start_interval: '1s', start_period: '60s', timeout: '5s' })
})

test('release builds require verified components without private checkouts', () => {
  checkRepositoryPackaging()
  for (const from of ['COPY components/admin admin', 'COPY components/merqa-render /usr/local/bin/', 'COPY components/LICENSE ']) {
    assert.throws(() => check(docker.replace(from, ''), compose))
  }
  assert.throws(() => check(docker + '\nRUN go build ./services/server/cmd/merqa-render', compose))
})
