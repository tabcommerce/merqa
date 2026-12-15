import { execFileSync } from 'node:child_process'
import { test } from 'node:test'
import { fileURLToPath } from 'node:url'

test('signed update lifecycle', () => {
  execFileSync('python3', ['-I', 'test_updates.py'], {
    cwd: fileURLToPath(new URL('./native/', import.meta.url)),
    stdio: 'inherit',
  })
})
