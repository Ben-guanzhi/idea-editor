export interface FuzzyMatch {
  score: number
  positions: number[]
}

/**
 * Subsequence matcher for Quick Open. Every query character must appear in
 * order; consecutive hits, word boundaries and matches inside the file name
 * score higher, longer paths score slightly lower.
 */
export function fuzzyMatch(query: string, target: string): FuzzyMatch | null {
  if (!query) {
    return { score: 0, positions: [] }
  }
  const q = query.toLowerCase()
  const t = target.toLowerCase()
  const positions: number[] = []
  let cursor = 0
  let score = 0

  for (let i = 0; i < q.length; i++) {
    const index = t.indexOf(q[i], cursor)
    if (index === -1) return null
    const previous = index === 0 ? '/' : t[index - 1]
    const isBoundary =
      previous === '/' || previous === '.' || previous === '-' || previous === '_' || previous === ' '
    if (isBoundary) score += 6
    if (positions.length > 0 && index === positions[positions.length - 1] + 1) score += 3
    positions.push(index)
    cursor = index + 1
  }

  const baseStart = target.lastIndexOf('/') + 1
  if (positions[0] >= baseStart) score += 8
  score -= target.length * 0.05
  return { score, positions }
}

export interface RankedFile {
  path: string
  positions: number[]
}

/** Ranks indexed files against a query, best first, capped at `limit`. */
export function rankFiles(files: string[], query: string, limit = 50): RankedFile[] {
  const trimmed = query.trim()
  if (!trimmed) {
    return files.slice(0, limit).map(path => ({ path, positions: [] }))
  }
  const ranked: Array<RankedFile & { score: number }> = []
  for (const path of files) {
    const match = fuzzyMatch(trimmed, path)
    if (!match) continue
    ranked.push({ path, positions: match.positions, score: match.score })
  }
  ranked.sort((a, b) => {
    if (b.score !== a.score) return b.score - a.score
    if (a.path.length !== b.path.length) return a.path.length - b.path.length
    return a.path.localeCompare(b.path)
  })
  return ranked.slice(0, limit).map(({ path, positions }) => ({ path, positions }))
}
