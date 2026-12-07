import { describe, expect, it, vi } from 'vitest'

// Wails v3 runtime: Call.ByID / Events talk HTTP to the dev server in dev
// builds, which jsdom has no counterpart for. Mock the whole runtime module so
// the App mounts headlessly. This stub stays well under the 50-line budget
// defined by the S3-1 falsification criteria.
vi.mock('@wailsio/runtime', () => {
  const nullPromise = <T,>(v: T = null as unknown as T) =>
    Promise.resolve(v) as unknown as { cancel: () => void; then: (fn: (v: unknown) => unknown) => Promise<unknown> }
  return {
    Call: { ByID: () => nullPromise(), ByName: () => nullPromise() },
    Events: {
      On: () => () => {},
      OnMultiple: () => () => {},
      Emit: () => {},
    },
    Browser: {},
    Window: {},
    System: {},
  }
})

import { render, screen } from '@testing-library/react'
import App from '../App'

describe('App smoke', () => {
  it('mounts without crashing and renders an app shell', async () => {
    const { container } = render(<App />)
    await new Promise((r) => setTimeout(r, 300))
    // testing-library mounts into its own container; assert on structure, not copy.
    expect(container.firstElementChild).toBeTruthy()
  }, 15000)

  it('renders at least one interactive surface (editor / tree / palette)', async () => {
    const { container } = render(<App />)
    await new Promise((r) => setTimeout(r, 300))
    const hasSurface =
      container.querySelector('.cm-editor') ||
      container.querySelector('[class*="editor"]') ||
      container.querySelector('[class*="tree"]') ||
      container.querySelector('[class*="sidebar"]')
    expect(hasSurface).toBeTruthy()
  }, 15000)
})
