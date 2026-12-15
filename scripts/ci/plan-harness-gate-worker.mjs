import { spawnSync } from 'node:child_process'
import { closeSync, openSync, writeSync } from 'node:fs'
import { parentPort, workerData } from 'node:worker_threads'
import { executeGate } from './plan-harness-lib.mjs'

const { id, registry, repoRoot, reuse, changeBase, path, lock, stopped } = workerData
const fd = openSync(path, 'a', 0o600)
const log = message => {
  writeSync(fd, `${message}\n`)
  parentPort.postMessage({ log: message })
}
let lockFd
try {
  // Serialize lookup, invalidation, execution and store for this gate across
  // invocations. flock locks the inherited open file description until close.
  if (reuse && !Atomics.load(stopped, 0)) {
    lockFd = openSync(lock, 'a', 0o600)
    const held = spawnSync('flock', ['-x', '3'], { stdio: ['ignore', fd, fd, lockFd] })
    if (held.status !== 0) throw new Error('could not acquire gate receipt lock')
  }
  const result = Atomics.load(stopped, 0) ? { command: registry.gates[id].command, status: 'not started', exit_code: null } :
    executeGate(repoRoot, id, registry, reuse, changeBase, ['ignore', fd, fd], log)
  if (result.status !== 'passed') Atomics.store(stopped, 0, 1)
  parentPort.postMessage({ result })
} catch (error) {
  Atomics.store(stopped, 0, 1)
  writeSync(fd, `${error.stack}\n`)
  throw error
} finally {
  if (lockFd !== undefined) closeSync(lockFd)
  closeSync(fd)
}
