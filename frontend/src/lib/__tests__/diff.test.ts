import { describe, expect, it } from 'vitest'
import { diffLineClass, unifiedDiff } from '../diff'

describe('diffLineClass', () => {
  it('classifies hunk headers', () => {
    expect(diffLineClass('@@ -1,3 +1,4 @@')).toBe('diff-hunk')
  })
  it('classifies add and delete lines', () => {
    expect(diffLineClass('+added')).toBe('diff-add')
    expect(diffLineClass('-removed')).toBe('diff-del')
  })
  it('classifies metadata lines', () => {
    expect(diffLineClass('+++ b/file.txt')).toBe('diff-meta')
    expect(diffLineClass('--- a/file.txt')).toBe('diff-meta')
    expect(diffLineClass('diff --git a b')).toBe('diff-meta')
    expect(diffLineClass('new file mode 100644')).toBe('diff-meta')
  })
  it('returns empty for unchanged lines', () => {
    expect(diffLineClass(' plain')).toBe('')
  })
})

describe('unifiedDiff', () => {
  it('returns empty rows for identical texts', () => {
    expect(unifiedDiff('a\nb', 'a\nb')).toEqual([])
  })
  it('marks changed line with context', () => {
    const rows = unifiedDiff('a\nb\nc\nd\ne', 'a\nb\nX\nd\ne', 1)
    const kinds = rows.map((r) => r.kind)
    expect(kinds).toContain('add')
    expect(kinds).toContain('del')
    expect(kinds).toContain('hunk')
    const addRow = rows.find((r) => r.kind === 'add')
    expect(addRow?.text).toBe('+X')
    const delRow = rows.find((r) => r.kind === 'del')
    expect(delRow?.text).toBe('-c')
  })
  it('handles pure insertions', () => {
    const rows = unifiedDiff('a', 'a\nb')
    const adds = rows.filter((r) => r.kind === 'add')
    expect(adds.length).toBe(1)
    expect(adds[0].text).toBe('+b')
  })
  it('normalises CRLF line endings', () => {
    const rows = unifiedDiff('a\r\nb', 'a\nX\r\nb')
    expect(rows.some((r) => r.text === '+X')).toBe(true)
  })
  it('degrades to full replace beyond the cell budget instead of freezing', () => {
    const big = 'x\n'.repeat(2500)
    const big2 = 'y\n'.repeat(2500)
    const rows = unifiedDiff(big, big2)
    const dels = rows.filter((r) => r.kind === 'del')
    const adds = rows.filter((r) => r.kind === 'add')
    expect(dels.length).toBe(2500)
    expect(adds.length).toBe(2500)
    expect(rows.some((r) => r.kind === 'hunk')).toBe(false)
  })
})
