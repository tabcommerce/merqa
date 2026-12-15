import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { pathToFileURL } from 'node:url'
import { load } from 'js-yaml'
import { loadLock } from '../../packaging/fetch-artifacts.mjs'

export function check(dockerfile, composeText) {
  const stages = dockerfile.split(/^FROM /m).slice(1)
  assert.ok(stages.some(stage => / AS server$/im.test(stage)), 'missing server build')
  assert.doesNotMatch(dockerfile, /cmd\/merqa-render|loom-ui|apps\/admin|pnpm/)
  for (const instruction of [
    'COPY components/admin admin', 'COPY components/merqa-render /usr/local/bin/',
    'COPY components/LICENSE components/LICENSE-BINARIES components/THIRD_PARTY_NOTICES.md components/components.json ./',
    'COPY components/notices notices',
  ]) assert.ok(dockerfile.split('\n').includes(instruction), instruction)
  for (const stage of stages) assert.match(stage.split('\n')[0], /@sha256:[0-9a-f]{64}(?: AS \w+)?$/i)
  const runtime = stages.at(-1)
  assert.match(runtime, /^HEALTHCHECK .* CMD \["merqa-server", "healthcheck"\]$/m, 'use the listener-aware healthcheck')
  assert.match(runtime, /\bqpdf=\d[^\s]+/)
  assert.match(runtime, /\bimagemagick-6\.q16=\d[^\s]+/)
  assert.match([...runtime.matchAll(/^USER (.+)$/gm)].at(-1)?.[1] || '', /^[1-9]\d*:[1-9]\d*$/)
  for (const path of ['ADMIN_DIST_DIR=/opt/merqa/admin', 'MIGRATIONS_DIR=/opt/merqa/db/migrations']) {
    assert.ok(runtime.includes(path), path)
  }
  const { postgres, merqa } = load(composeText).services
  assert.match(postgres.image, /^postgres:18@sha256:[a-f0-9]{64}$/)
  assert.ok(!postgres.ports && !postgres.network_mode && !postgres.privileged, 'Postgres must remain private')
  for (const service of [postgres, merqa]) assert.equal(service.restart, 'unless-stopped', 'restart policy must recover after a reboot')
  // O-3: Compose shows readiness, which follows the database; the image keeps liveness for platforms that restart on it.
  assert.deepEqual(merqa.healthcheck?.test, ['CMD', 'merqa-server', 'healthcheck', '--ready'], 'Compose reports readiness')
  assert.ok(!merqa.environment.DB_OWNER_PASSWORD)
  assert.match(merqa.environment.POSTGRES_DSN, /^postgres:\/\/mq_runtime:/)
}

export function checkRepositoryPackaging() {
  loadLock()
  const read = path => readFileSync(new URL('../../' + path, import.meta.url), 'utf8')
  for (const method of ['docker', 'native']) {
    const build = read('packaging/' + method + '/build.sh')
    assert.match(build, /packaging\/stage-components\.mjs/)
    assert.doesNotMatch(build, /loom-ui|cmd\/merqa-render|pnpm/)
  }
  check(read('packaging/docker/Dockerfile'), read('packaging/compose/compose.yaml'))
}

if (process.argv[1] && pathToFileURL(process.argv[1]).href === import.meta.url) checkRepositoryPackaging()
