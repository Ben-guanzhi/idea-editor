/**
 * Three-way merge for history applies.
 *
 * `base` is the content the entry expects to find, `ours` is what the file
 * holds now, `theirs` is what the entry would write. Regions only one side
 * changed are kept from that side, so newer edits that do not overlap the
 * restored lines survive; where both sides changed the same region the applied
 * (`theirs`) version wins, so merging can never resurrect a line the user is
 * deliberately restoring away. Every such region is counted as a conflict.
 */

export interface MergeResult {
  text: string
  /** Regions where the current content and the applied content disagreed. */
  conflicts: number
}

interface Region {
  /** First base line replaced (insert only regions have start === end). */
  start: number
  /** One past the last base line replaced. */
  end: number
  /** Lines the other side put in its place. */
  lines: string[]
}

interface Cluster {
  start: number
  end: number
  ours: Region[]
  theirs: Region[]
}

// Above this many LCS cells the merge gives up and the caller falls back to
// writing the entry content, instead of freezing the webview on a huge file.
const mergeCellBudget = 4_000_000

function split(text: string): string[] {
  const normalised = text.replace(/\r\n/g, '\n')
  if (normalised === '') return []
  // Keep the trailing empty element: joining the result back is lossless then.
  return normalised.split('\n')
}

/**
 * Regions of `base` that `other` replaced, computed from an LCS table. Returns
 * null when the texts are too large to align cheaply.
 */
function changedRegions(base: string[], other: string[]): Region[] | null {
  if (base.length * other.length > mergeCellBudget) return null

  const width = other.length + 1
  const table = new Uint32Array((base.length + 1) * width)
  for (let i = base.length - 1; i >= 0; i -= 1) {
    for (let j = other.length - 1; j >= 0; j -= 1) {
      table[i * width + j] =
        base[i] === other[j]
          ? table[(i + 1) * width + j + 1] + 1
          : Math.max(table[(i + 1) * width + j], table[i * width + j + 1])
    }
  }

  const regions: Region[] = []
  let current: Region | null = null
  const flush = () => {
    if (current) regions.push(current)
    current = null
  }

  let i = 0
  let j = 0
  while (i < base.length && j < other.length) {
    if (base[i] === other[j]) {
      flush()
      i += 1
      j += 1
    } else if (table[(i + 1) * width + j] >= table[i * width + j + 1]) {
      // Line deleted from base; the region keeps growing until a match resumes.
      if (!current) current = { start: i, end: i, lines: [] }
      current.end = i + 1
      i += 1
    } else {
      // Line inserted in other.
      if (!current) current = { start: i, end: i, lines: [] }
      current.lines.push(other[j])
      j += 1
    }
  }
  if (i < base.length || j < other.length) {
    if (!current) current = { start: i, end: i, lines: [] }
    current.end = base.length
    while (j < other.length) {
      current.lines.push(other[j])
      j += 1
    }
  }
  flush()
  return regions
}

/**
 * The text one side produces for a cluster spanning `base[from, to)`, given
 * that side's regions in the cluster (already sorted and confined to it).
 * Insertions are zero-width, so the regions themselves decide what is emitted:
 * filtering them by the span would silently drop an insertion at a boundary.
 */
function regionOutput(base: string[], regions: Region[], from: number, to: number): string[] {
  const out: string[] = []
  let pos = from
  for (const region of regions) {
    if (region.start > pos) out.push(...base.slice(pos, region.start))
    out.push(...region.lines)
    if (region.end > pos) pos = region.end
  }
  if (pos < to) out.push(...base.slice(pos, to))
  return out
}

/** Two edits compete for the same base lines (touching is not overlapping). */
function overlaps(start: number, end: number, region: Region): boolean {
  // Insertions have no width: only an insertion at the same point competes.
  if (start === end && region.start === region.end) return start === region.start
  return region.start < end && start < region.end
}

function sameLines(a: string[], b: string[]): boolean {
  if (a.length !== b.length) return false
  for (let index = 0; index < a.length; index += 1) {
    if (a[index] !== b[index]) return false
  }
  return true
}

/**
 * Group both sides' change regions into clusters of overlapping or adjacent
 * edits, so a conflict is judged over the whole touched span instead of one
 * region at a time.
 */
function cluster(ours: Region[], theirs: Region[]): Cluster[] {
  const all: Array<{ region: Region; side: 'ours' | 'theirs' }> = [
    ...ours.map(region => ({ region, side: 'ours' as const })),
    ...theirs.map(region => ({ region, side: 'theirs' as const })),
  ].sort((a, b) => a.region.start - b.region.start || a.region.end - b.region.end)

  const clusters: Cluster[] = []
  for (const item of all) {
    const last = clusters[clusters.length - 1]
    // Only genuinely competing edits share a cluster: two edits that merely
    // touch (one ends where the next begins) are independent and both apply.
    if (last && overlaps(last.start, last.end, item.region)) {
      last.end = Math.max(last.end, item.region.end)
      last[item.side].push(item.region)
    } else {
      clusters.push({ start: item.region.start, end: item.region.end, ours: [], theirs: [] })
      clusters[clusters.length - 1][item.side].push(item.region)
    }
  }
  return clusters
}

export function mergeChange(baseText: string, currentText: string, targetText: string): MergeResult | null {
  const eol = targetText.includes('\r\n') ? '\r\n' : '\n'
  const base = split(baseText)
  const ours = split(currentText)
  const theirs = split(targetText)

  const oursRegions = changedRegions(base, ours)
  const theirsRegions = changedRegions(base, theirs)
  if (!oursRegions || !theirsRegions) return null
  if (oursRegions.length === 0) return { text: targetText, conflicts: 0 }

  const out: string[] = []
  let conflicts = 0
  let pos = 0

  for (const item of cluster(oursRegions, theirsRegions)) {
    if (item.start > pos) out.push(...base.slice(pos, item.start))
    if (item.ours.length === 0) {
      // Only the entry changed this span: take it as-is.
      out.push(...regionOutput(base, item.theirs, item.start, item.end))
    } else if (item.theirs.length === 0) {
      // Only the current file changed here: keep the newer content.
      out.push(...regionOutput(base, item.ours, item.start, item.end))
    } else {
      const mine = regionOutput(base, item.ours, item.start, item.end)
      const applied = regionOutput(base, item.theirs, item.start, item.end)
      if (!sameLines(mine, applied)) conflicts += 1
      out.push(...applied)
    }
    pos = item.end
  }
  if (pos < base.length) out.push(...base.slice(pos))

  return { text: out.join(eol), conflicts }
}
