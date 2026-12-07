import '@testing-library/jest-dom/vitest'

// Minimal Wails runtime stub so component smoke tests can mount without the
// desktop bridge. Kept intentionally tiny (well under the 50-line budget in
// the S3-1 falsification criteria).
const calls: Array<{ name: string; args: unknown[] }> = []

const handler = {
  get(_target: unknown, prop: string) {
    return (...args: unknown[]) => {
      calls.push({ name: prop, args })
      if (prop === 'Environment') {
        return Promise.resolve({ buildType: 'dev', platform: 'windows', arch: 'amd64' })
      }
      return Promise.resolve(null)
    }
  },
}

;(globalThis as Record<string, unknown>).window = (globalThis as Record<string, unknown>).window ?? globalThis
;(globalThis as unknown as { go: unknown }).go = new Proxy({}, handler)
;(globalThis as unknown as { runtime: unknown }).runtime = new Proxy({}, handler)

export { calls }
