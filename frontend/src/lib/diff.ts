/** A line of a unified diff, already prefixed for display. */
export interface DiffRow {
  kind: 'hunk' | 'same' | 'add' | 'del'
  text: string
}

/** Coloring shared by the git diff viewer and local history. */
export function diffLineClass(line: string): string {
  if (line.startsWith('+++') || line.startsWith('---')) return 'diff-meta'
  if (line.startsWith('@@')) return 'diff-hunk'
  if (line.startsWith('+')) return 'diff-add'
  if (line.startsWith('-')) return 'diff-del'
  if (line.startsWith('diff ') || line.startsWith('index ') || line.startsWith('new file')) return 'diff-meta'
  return ''
}

// Above this many LCS cells the diff degrades to "everything replaced" instead
// of freezing the webview on a huge file.
const diffCellBudget = 4_000_000

interface Step {
  kind: 'same' | 'add' | 'del'
  text: string
  oldNo: number
  newNo: number
}

function splitLines(text: string): string[] {
  const normalised = text.replace(/\r\n/g, '\n')
  if (normalised === '') return []
  const lines = normalised.split('\n')
  if (lines[lines.length - 1] === '') lines.pop()
  return lines
}

function prefixOf(kind: Step['kind']): string {
  if (kind === 'add') return '+'
  if (kind === 'del') return '-'
  return ' '
}

function hunkHeader(steps: Step[], start: number, end: number): string {
  const run = steps.slice(start, end + 1)
  const oldFirst = run.find(step => step.kind !== 'add')
  const newFirst = run.find(step => step.kind !== 'del')
  const oldCount = run.filter(step => step.kind !== 'add').length
  const newCount = run.filter(step => step.kind !== 'del').length
  return `@@ -${oldFirst ? oldFirst.oldNo : 0},${oldCount} +${newFirst ? newFirst.newNo : 0},${newCount} @@`
}

/**
 * Line diff of two texts as a unified diff with `context` unchanged lines around
 * each change. Returns an empty list when the texts are identical.
 */
export function unifiedDiff(oldText: string, newText: string, context = 3): DiffRow[] {
  const before = splitLines(oldText)
  const after = splitLines(newText)

  if (before.length * after.length > diffCellBudget) {
    return [
      ...before.map<DiffRow>(text => ({ kind: 'del', text: `-${text}` })),
      ...after.map<DiffRow>(text => ({ kind: 'add', text: `+${text}` })),
    ]
  }

  const width = after.length + 1
  const table = new Uint32Array((before.length + 1) * width)
  for (let i = before.length - 1; i >= 0; i -= 1) {
    for (let j = after.length - 1; j >= 0; j -= 1) {
      table[i * width + j] =
        before[i] === after[j]
          ? table[(i + 1) * width + j + 1] + 1
          : Math.max(table[(i + 1) * width + j], table[i * width + j + 1])
    }
  }

  const steps: Step[] = []
  let i = 0
  let j = 0
  while (i < before.length && j < after.length) {
    if (before[i] === after[j]) {
      steps.push({ kind: 'same', text: before[i], oldNo: i + 1, newNo: j + 1 })
      i += 1
      j += 1
    } else if (table[(i + 1) * width + j] >= table[i * width + j + 1]) {
      steps.push({ kind: 'del', text: before[i], oldNo: i + 1, newNo: 0 })
      i += 1
    } else {
      steps.push({ kind: 'add', text: after[j], oldNo: 0, newNo: j + 1 })
      j += 1
    }
  }
  while (i < before.length) {
    steps.push({ kind: 'del', text: before[i], oldNo: i + 1, newNo: 0 })
    i += 1
  }
  while (j < after.length) {
    steps.push({ kind: 'add', text: after[j], oldNo: 0, newNo: j + 1 })
    j += 1
  }

  // Keep changed lines plus a few unchanged neighbours.
  const keep = new Array<boolean>(steps.length).fill(false)
  steps.forEach((step, index) => {
    if (step.kind === 'same') return
    const from = Math.max(0, index - context)
    const to = Math.min(steps.length - 1, index + context)
    for (let k = from; k <= to; k += 1) keep[k] = true
  })

  const rows: DiffRow[] = []
  let index = 0
  while (index < steps.length) {
    if (!keep[index]) {
      index += 1
      continue
    }
    let end = index
    while (end + 1 < steps.length && keep[end + 1]) end += 1
    rows.push({ kind: 'hunk', text: hunkHeader(steps, index, end) })
    for (let k = index; k <= end; k += 1) {
      rows.push({ kind: steps[k].kind, text: `${prefixOf(steps[k].kind)}${steps[k].text}` })
    }
    index = end + 1
  }
  return rows
}
