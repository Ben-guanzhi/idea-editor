import { describe, expect, it } from 'vitest'
import { parseKeybinding, isAvailable } from '../actions'
import type { ActionDef } from '../actions'

describe('parseKeybinding', () => {
  it('parses plain keys', () => {
    const p = parseKeybinding('F5')
    expect(p.key).toBe('f5')
    expect(p.ctrl).toBe(false)
    expect(p.shift).toBe(false)
  })
  it('parses modifiers with aliases', () => {
    const p = parseKeybinding('Ctrl+Shift+P')
    expect(p.ctrl).toBe(true)
    expect(p.shift).toBe(true)
    expect(p.key).toBe('p')
  })
  it('maps arrow keys and escape to DOM names', () => {
    expect(parseKeybinding('Left').key).toBe('arrowleft')
    expect(parseKeybinding('Esc').key).toBe('escape')
    expect(parseKeybinding('Del').key).toBe('delete')
  })
  it('accepts cmd/meta/option aliases', () => {
    expect(parseKeybinding('Cmd+K').ctrl).toBe(true)
    expect(parseKeybinding('Alt+Option+X').alt).toBe(true)
  })
})

describe('isAvailable', () => {
  const base: ActionDef = { id: 'x', title: 'X', run: () => {} }
  it('defaults to available when no when() given', () => {
    expect(isAvailable(base)).toBe(true)
  })
  it('reflects the when() predicate', () => {
    expect(isAvailable({ ...base, when: () => false })).toBe(false)
    expect(isAvailable({ ...base, when: () => true })).toBe(true)
  })
})
