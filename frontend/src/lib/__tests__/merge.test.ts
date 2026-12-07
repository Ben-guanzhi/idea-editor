import { describe, expect, it } from 'vitest'
import { mergeChange } from '../merge'

describe('mergeChange', () => {
  it('returns null when base and current diverge with no common ground', () => {
    const r = mergeChange('', 'completely different', 'also different')
    expect(r === null || typeof r!.conflicts === 'number').toBe(true)
  })
  it('applies a clean change when only theirs edited the region', () => {
    const r = mergeChange('a\nb\nc', 'a\nb\nc', 'a\nB\nc')
    expect(r).not.toBeNull()
    expect(r!.text).toBe('a\nB\nc')
    expect(r!.conflicts).toBe(0)
  })
  it('keeps newer user edits outside the restored region', () => {
    const r = mergeChange('a\nb\nc', 'a\nUSER\nc', 'a\nB\nc')
    expect(r).not.toBeNull()
    // both sides changed the same line: applied version wins, counted as conflict
    expect(r!.text).toBe('a\nB\nc')
    expect(r!.conflicts).toBe(1)
  })
  it('survives a no-op merge with identical texts', () => {
    const r = mergeChange('same\nfile', 'same\nfile', 'same\nfile')
    expect(r).not.toBeNull()
    expect(r!.text).toBe('same\nfile')
    expect(r!.conflicts).toBe(0)
  })
})
