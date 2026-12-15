import { availableParallelism } from 'node:os'

function parallelism(name, fallback) {
  const value = process.env[name] ?? String(Math.min(availableParallelism(), fallback))
  if (!/^[1-9][0-9]*$/.test(value) || !Number.isSafeInteger(Number(value))) {
    throw new Error(`${name} must be a positive integer`)
  }
  return value
}

export const goParallelism = () => parallelism('PW_VERIFY_GO_P', 12)
export const webConcurrency = () => parallelism('PW_VERIFY_WEB_CONCURRENCY', 6)
