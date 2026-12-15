import { chmodSync, copyFileSync, cpSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { dump, load } from 'js-yaml'

const source = fileURLToPath(new URL('../compose/', import.meta.url))
const [destination, mode = 'subdomains'] = process.argv.slice(2)
if (!destination || !['subdomains', 'port'].includes(mode)) throw new Error('usage: build.mjs DIRECTORY [subdomains|port]')
const app = resolve(destination, 'merqa')
mkdirSync(destination, { recursive: true })
mkdirSync(app)
cpSync(new URL('./merqa/', import.meta.url), app, { recursive: true })
for (const name of ['LICENSE', 'LICENSE-BINARIES', 'packaging/THIRD_PARTY_NOTICES.md', 'packaging/artifacts.lock.json']) {
  copyFileSync(new URL('../../' + name, import.meta.url), join(app, name.split('/').at(-1)))
}
const version = join(app, '1.0')
mkdirSync(join(version, 'base'))
for (const file of ['compose.yaml', 'provision.sh', 'roles.sql']) {
  copyFileSync(join(source, file), join(version, 'base', file))
}
copyFileSync(join(source, 'roles.sql'), join(version, 'roles.sql'))
chmodSync(join(version, 'roles.sql'), 0o644)
const compose = load(readFileSync(join(source, 'compose.yaml'), 'utf8'))
delete compose['x-image']
delete compose['x-database']
for (const [service, spec] of Object.entries(compose.services)) {
  // Per-instance secrets come from files created by the install hook.
  spec.env_file = ['./private/' + service + '.env']
  for (const [key, value] of Object.entries(spec.environment)) {
    if (typeof value !== 'string' || !value.includes('${')) continue
    const formSetting = /\$\{(SHOP_HOST|ADMIN_HOST|ADMIN_ORIGIN|ADMIN_LISTEN_ADDR)[:}]/.test(value)
    if (!formSetting) delete spec.environment[key]
  }
  spec.container_name = service === 'merqa' ? '${CONTAINER_NAME}' : '${CONTAINER_NAME}-' + service
  spec.labels = { createdBy: 'Apps' }
}
const runtime = compose.services.merqa
runtime.ports = ['127.0.0.1:${PANEL_APP_PORT_HTTP}:8080', '127.0.0.1:${PANEL_APP_PORT_PREVIEW}:9080']
runtime.environment.PREVIEW_ORIGIN = 'https://${SHOP_HOST}:9443'
runtime.environment.ADMIN_ORIGIN = mode === 'port' ? 'https://${SHOP_HOST}:${PUBLIC_ADMIN_PORT:-8443}' : 'https://${ADMIN_HOST}'
runtime.environment.CUSTOMER_CODE_API_ORIGIN = runtime.environment.ADMIN_ORIGIN
runtime.environment.MERQA_ADMIN_HOSTS = mode === 'port' ? '${SHOP_HOST}' : '${ADMIN_HOST}'
runtime.environment.MERQA_ADMIN_LISTEN_ADDR = mode === 'port' ? ':8443' : ''
if (mode === 'port') runtime.ports.push('127.0.0.1:${PANEL_APP_PORT_ADMIN}:8443')
const fields = [
  ['SHOP_HOST', 'Shop host', 'shop.example.com'],
  ['PANEL_APP_PORT_HTTP', 'Loopback HTTP port', 8080],
  ['PANEL_APP_PORT_PREVIEW', 'Loopback preview port', 9080],
  mode === 'port' ? ['PANEL_APP_PORT_ADMIN', 'Loopback admin port', 18443] : ['ADMIN_HOST', 'Admin host', 'admin.example.com'],
]
if (mode === 'port') fields.push(['PUBLIC_ADMIN_PORT', 'Public HTTPS admin port', 8443])
for (const spec of [runtime, compose.services.maintenance]) spec.image = 'merqa:local'
writeFileSync(join(version, 'docker-compose.yml'), dump(compose, { noRefs: true }))
writeFileSync(join(version, 'data.yml'), dump({ additionalProperties: { formFields: fields.map(([envKey, label, value]) => ({
  envKey, labelEn: label, labelZh: label, default: value, required: true,
  ...(typeof value === 'number' ? { type: 'number', rule: 'paramPort' } : { type: 'text' }),
})) } }))
