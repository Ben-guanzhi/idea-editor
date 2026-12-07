import { describe, expect, it } from 'vitest'
import { fuzzyMatch, rankFiles } from '../fuzzy'

describe('fuzzyMatch', () => {
  it('matches empty query with score 0', () => {
    expect(fuzzyMatch('', 'anything')).toEqual({ score: 0, positions: [] })
  })
  it('returns null when characters are out of order or missing', () => {
    expect(fuzzyMatch('ab', 'ba')).toBeNull()
    expect(fuzzyMatch('z', 'file.txt')).toBeNull()
  })
  it('scores word-boundary hits higher than mid-word hits', () => {
    const boundary = fuzzyMatch('se', 'src/editor.ts')
    const mid = fuzzyMatch('se', 'closure.ts')
    expect(boundary).not.toBeNull()
    expect(mid).not.toBeNull()
    expect(boundary!.score).toBeGreaterThan(mid!.score)
  })
  it('prefers matches inside the file name over the directory', () => {
    const inName = fuzzyMatch('ma', 'src/main.ts')
    const inDir = fuzzyMatch('ma', 'matrix/src/a.ts')
    expect(inName!.score).toBeGreaterThan(inDir!.score)
  })
})

describe('rankFiles', () => {
  const files = ['src/main.ts', 'src/lib/merge.ts', 'docs/main.md', 'readme.txt']

  it('returns first N files unchanged for empty query', () => {
    const ranked = rankFiles(files, '', 2)
    expect(ranked.map((r) => r.path)).toEqual(['src/main.ts', 'src/lib/merge.ts'])
  })
  it('ranks name matches above path matches', () => {
    const ranked = rankFiles(files, 'main')
    expect(ranked[0].path).toBe('src/main.ts')
  })
  it('excludes non-matching files', () => {
    const ranked = rankFiles(files, 'zzz')
    expect(ranked.length).toBe(0)
  })
  it('caps results at limit', () => {
    const ranked = rankFiles(files, 'a', 2)
    expect(ranked.length).toBeLessThanOrEqual(2)
  })
})
