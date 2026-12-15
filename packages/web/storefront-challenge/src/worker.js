import { sha256 } from '@noble/hashes/sha2.js'

const encoder = new TextEncoder()

self.onmessage = ({ data }) => {
  const { token, bits, expires_at: expiration } = data ?? {}
  if (typeof token !== 'string' || token.length === 0 || token.length > 1024 ||
      !Number.isInteger(bits) || bits < 12 || bits > 24 || !Number.isInteger(expiration)) {
    self.postMessage({ error: true })
    return
  }

  const deadline = expiration * 1000
  const prefix = sha256.create().update(encoder.encode(token + ':'))
  const digits = new Uint8Array(10)
  const digest = new Uint8Array(32)
  const result = new DataView(digest.buffer)
  const shift = 32 - bits

  // Hash the signed token once. Only the decimal counter changes per attempt.
  for (let counter = 0; counter <= 0xffffffff; counter++) {
    if (counter % 1024 === 0 && Date.now() >= deadline) break
    const { written } = encoder.encodeInto(String(counter), digits)
    prefix.clone().update(digits.subarray(0, written)).digestInto(digest)
    if ((result.getUint32(0) >>> shift) === 0) {
      self.postMessage(Date.now() < deadline ? { counter } : { error: true })
      return
    }
  }
  self.postMessage({ error: true })
}
