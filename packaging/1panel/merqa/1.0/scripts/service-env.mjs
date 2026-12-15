import { writeFileSync } from 'node:fs'

let json = ''
for await (const chunk of process.stdin) json += chunk
for (const [service, config] of Object.entries(JSON.parse(json).services)) {
  const values = Object.entries(config.environment).map(([key, value]) => key + '=' + value)
  writeFileSync('private/' + service + '.env', values.join('\n') + '\n', { mode: 0o600 })
}
