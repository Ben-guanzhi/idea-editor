import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import type { KeyboardEvent as ReactKeyboardEvent } from 'react'
import * as IDEService from '../../bindings/github.com/example/idea-editor/ideservice'
import type { HistoryEntry } from '../../bindings/github.com/example/idea-editor/models'
import { diffLineClass, unifiedDiff } from '../lib/diff'
import type { DiffRow } from '../lib/diff'
import { commitHistory, planHistory } from '../lib/historyOps'
import type { Direction, FileState, FileStateCache, HistoryFile, HistoryPlan, RestoredFile } from '../lib/historyOps'
import { mergeChange } from '../lib/merge'
import { storage, subscribeToStacks } from '../lib/storageService'
import type { StackEntry } from '../lib/storageService'

export type { RestoredFile }

/** Extra context for a callback that must not record a new restore entry. */
export interface ApplyOptions {
  /** The entry behind this apply, and the files it actually wrote. */
  replay?: { id: string; direction: Direction; paths: string[] }
  /** Applied entries undone together by a revert-to-here. */
  rewind?: { ids: string[] }
}

interface HistoryPanelProps {
  path: string
  /** Live buffer content: what restoring would replace. */
  currentContent: string
  /** The buffer holds edits that were never written to disk. */
  dirty: boolean
  onRestored: (content: string, restored?: RestoredFile[], options?: ApplyOptions) => void
  onClose: () => void
}

type Mode = 'diff' | 'snapshot'
type EntryState = 'applied' | 'undone'

interface TimelineFile extends HistoryFile {
  title: string
}

interface TimelineEntry {
  id: string
  timestamp: number
  files: TimelineFile[]
  actionKind: string
  title: string
  state: EntryState
}

/** How many of an entry's files no longer match the content it recorded. */
interface EntryCheck {
  conflict: number
  missing: number
  /** Files that already hold the target content, so applying writes nothing. */
  noop: number
}

interface PreviewFile {
  path: string
  rows: DiffRow[]
  /** Live state of the file, when the entry preview knows it. */
  state?: FileState
  /** Content applying this entry would write for the file. */
  target?: string
}

type PreviewBase = 'recorded' | 'current'

/** Consecutive edits to the same file, collapsed until the user opens them. */
const GROUP_WINDOW_MS = 5 * 60 * 1000

/** A plan that conflicts with the files as they are now, waiting on the user. */
interface PendingApply {
  plan: HistoryPlan
  /** Merged content per conflicting path, for the merge action. */
  merged: Map<string, string>
  optionsFor?: (restored: RestoredFile[]) => ApplyOptions | undefined
  /** The entry behind the plan, so re-creating missing files can replan it. */
  files: HistoryFile[]
  direction: Direction
}

/** One row of the sidebar: a snapshot, a change or a group of changes. */
type TimelineRow =
  | { kind: 'snapshot'; id: string; time: number; entry: HistoryEntry }
  | { kind: 'change'; id: string; time: number; entry: TimelineEntry }
  | { kind: 'group'; id: string; time: number; entries: TimelineEntry[] }

const DAY_MS = 86_400_000

const actionKindColors: Record<string, string> = {
  add: 'var(--accent-green)',
  modify: 'var(--accent-blue)',
  delete: 'var(--accent-red)',
  rename: 'var(--accent-orange)',
  move: 'var(--accent-purple)',
  create: 'var(--accent-green)',
  edit: 'var(--accent-blue)',
  restore: 'var(--accent-purple)',
}

function getActionKindColor(kind: string): string {
  return actionKindColors[kind] || 'var(--muted-foreground)'
}

function describe(error: unknown): string {
  return error instanceof Error ? error.message : String(error)
}

function formatBytes(bytes: number): string {
  if (bytes < 1024) return bytes + ' B'
  return (bytes / 1024).toFixed(1) + ' kB'
}

/**
 * Convert persisted stack entries into timeline entries. Each entry records
 * whether it is still applied or has been undone, so the panel never offers a
 * restore that would write the content already on disk.
 */
function toTimeline(entries: StackEntry[], state: EntryState): TimelineEntry[] {
  const seen = new Set<string>()
  const result: TimelineEntry[] = []
  for (const entry of entries) {
    if (!entry || seen.has(entry.id)) continue
    seen.add(entry.id)
    const files =
      'files' in entry
        ? entry.files
        : [
            {
              path: entry.path,
              oldContent: entry.oldContent,
              newContent: entry.newContent,
              title: entry.title,
            },
          ]
    result.push({
      id: entry.id,
      timestamp: entry.timestamp,
      files: files.map(file => ({
        path: file.path,
        oldContent: file.oldContent ?? '',
        newContent: file.newContent ?? '',
        title: file.title || 'Edit',
      })),
      actionKind: entry.actionKind || 'edit',
      title: entry.title || (files.length === 1 ? 'Single-file edit' : files.length + ' files changed'),
      state,
    })
  }
  return result
}

function countChanges(rows: DiffRow[]): { added: number; removed: number } {
  let added = 0
  let removed = 0
  for (const row of rows) {
    if (row.kind === 'add') added += 1
    else if (row.kind === 'del') removed += 1
  }
  return { added, removed }
}

interface InlinePart {
  text: string
  /** The part the two versions of this line disagree on. */
  changed: boolean
}

/**
 * Split one replaced line into an unchanged head, a changed middle and an
 * unchanged tail. Cheap (one pass over both strings) and enough to point at the
 * token that actually changed instead of recoloring the whole line.
 */
function inlineParts(before: string, after: string): { before: InlinePart[]; after: InlinePart[] } {
  let head = 0
  while (head < before.length && head < after.length && before[head] === after[head]) head += 1
  let tail = 0
  while (
    tail < before.length - head &&
    tail < after.length - head &&
    before[before.length - 1 - tail] === after[after.length - 1 - tail]
  ) {
    tail += 1
  }
  const partsOf = (text: string): InlinePart[] => {
    const parts: InlinePart[] = []
    const lead = text.slice(0, head)
    const middle = text.slice(head, text.length - tail)
    const end = text.slice(text.length - tail)
    if (lead) parts.push({ text: lead, changed: false })
    if (middle) parts.push({ text: middle, changed: true })
    if (end) parts.push({ text: end, changed: false })
    return parts.length > 0 ? parts : [{ text, changed: false }]
  }
  return { before: partsOf(before), after: partsOf(after) }
}

/** Split a line at the search term so every hit can be marked. */
function splitByQuery(text: string, query: string): Array<{ text: string; hit: boolean }> {
  const needle = query.trim().toLowerCase()
  if (!needle) return [{ text, hit: false }]
  const haystack = text.toLowerCase()
  const chunks: Array<{ text: string; hit: boolean }> = []
  let from = 0
  let at = haystack.indexOf(needle)
  while (at >= 0) {
    if (at > from) chunks.push({ text: text.slice(from, at), hit: false })
    chunks.push({ text: text.slice(at, at + needle.length), hit: true })
    from = at + needle.length
    at = haystack.indexOf(needle, from)
  }
  if (from < text.length) chunks.push({ text: text.slice(from), hit: false })
  return chunks.length > 0 ? chunks : [{ text, hit: false }]
}

function InlineText({ parts, query }: { parts: InlinePart[]; query: string }) {
  return (
    <>
      {parts.map((part, partIndex) =>
        splitByQuery(part.text, query).map((chunk, chunkIndex) =>
          chunk.hit ? (
            <mark key={partIndex + '-' + chunkIndex} className='diff-hit'>
              {chunk.text}
            </mark>
          ) : (
            <span key={partIndex + '-' + chunkIndex} className={part.changed ? 'diff-word' : undefined}>
              {chunk.text}
            </span>
          ),
        ),
      )}
    </>
  )
}

/**
 * Render a unified diff with the real old/new line numbers taken from the hunk
 * headers, so two hunks forty lines apart no longer both claim to be line 1.
 * Paired removed/added lines also highlight only the words that differ, and a
 * search term is marked inside the diff.
 */
function DiffView({ rows, label, highlight = '' }: { rows: DiffRow[]; label?: string; highlight?: string }) {
  const numbered: Array<{ row: DiffRow; oldNo: string; newNo: string }> = []
  let oldNo = 0
  let newNo = 0
  for (const row of rows) {
    let oldLabel = ''
    let newLabel = ''
    if (row.kind === 'hunk') {
      const match = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/.exec(row.text)
      if (match) {
        oldNo = Number(match[1]) - 1
        newNo = Number(match[2]) - 1
      }
    } else if (row.kind === 'del') {
      oldNo += 1
      oldLabel = String(oldNo)
    } else if (row.kind === 'add') {
      newNo += 1
      newLabel = String(newNo)
    } else {
      oldNo += 1
      newNo += 1
      oldLabel = String(oldNo)
      newLabel = String(newNo)
    }
    numbered.push({ row, oldNo: oldLabel, newNo: newLabel })
  }

  // Pair each removed block with the added block that replaced it, so the two
  // sides of a line can be compared word by word.
  const inline = new Map<number, InlinePart[]>()
  for (let index = 0; index < numbered.length; index += 1) {
    if (numbered[index].row.kind !== 'del') continue
    let delEnd = index
    while (delEnd + 1 < numbered.length && numbered[delEnd + 1].row.kind === 'del') delEnd += 1
    let addEnd = delEnd
    while (addEnd + 1 < numbered.length && numbered[addEnd + 1].row.kind === 'add') addEnd += 1
    const removedCount = delEnd - index + 1
    const addedCount = addEnd - delEnd
    for (let pair = 0; pair < Math.min(removedCount, addedCount); pair += 1) {
      const before = numbered[index + pair].row.text.slice(1)
      const after = numbered[delEnd + 1 + pair].row.text.slice(1)
      const parts = inlineParts(before, after)
      inline.set(index + pair, parts.before)
      inline.set(delEnd + 1 + pair, parts.after)
    }
    index = addEnd
  }

  const { added, removed } = countChanges(rows)
  if (rows.length === 0) return <div className='history-empty'>No differences.</div>

  return (
    <div className='diff-view'>
      {numbered.map((item, index) =>
        item.row.kind === 'hunk' ? (
          <div key={index} className={'diff-row ' + diffLineClass(item.row.text)}>
            <span className='diff-row-text'>{item.row.text}</span>
          </div>
        ) : (
          <div key={index} className={'diff-row ' + diffLineClass(item.row.text)}>
            <span className='diff-line-no'>{item.oldNo}</span>
            <span className='diff-line-no'>{item.newNo}</span>
            <span className='diff-row-text'>
              <span className='diff-prefix'>{item.row.text.slice(0, 1)}</span>
              <InlineText parts={inline.get(index) ?? [{ text: item.row.text.slice(1), changed: false }]} query={highlight} />
            </span>
          </div>
        ),
      )}
      <div className='diff-summary'>
        {label ? label + ' · ' : ''}+{added} / −{removed} lines
      </div>
    </div>
  )
}

/**
 * Visual history: file snapshots on the server side, change transactions on the
 * client side. Selecting an entry previews the exact diff without touching the
 * disk; restoring goes through the shared plan/commit engine so multi-file
 * restores are atomic and always undoable.
 */
export function HistoryPanel({ path, currentContent, dirty, onRestored, onClose }: HistoryPanelProps) {
  // Server-side file snapshots (per-file local history)
  const [fileEntries, setFileEntries] = useState<HistoryEntry[]>([])
  const [selectedFileId, setSelectedFileId] = useState('')
  // Client-side change transactions, tagged with their applied/undone state
  const [entries, setEntries] = useState<TimelineEntry[]>([])
  const [selectedEntryId, setSelectedEntryId] = useState('')
  const [compareEntryId, setCompareEntryId] = useState('')

  // Selected snapshot payload, plus the mode used to render it.
  const [snapshot, setSnapshot] = useState<{ text: string; loading: boolean; error: string }>({
    text: '',
    loading: false,
    error: '',
  })
  const [mode, setMode] = useState<Mode>('diff')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  // Per-entry view of the files as they are now, filled by one planHistory run
  // per entry over a shared read cache.
  const [checks, setChecks] = useState<Map<string, EntryCheck>>(new Map())
  const [currentByPath, setCurrentByPath] = useState<FileStateCache>(new Map())
  // Recorded change (old→new) or what applying this entry would do right now.
  const [previewBase, setPreviewBase] = useState<PreviewBase>('recorded')

  // Search/filter state
  const [searchQuery, setSearchQuery] = useState('')
  const [dateRange, setDateRange] = useState<'all' | 'today' | 'this-week' | 'this-month' | 'custom'>('all')
  const [dateStart, setDateStart] = useState<Date | null>(null)
  const [dateEnd, setDateEnd] = useState<Date | null>(null)

  // One timeline for the file on screen (its snapshots plus the changes that
  // touched it), or every change in the project.
  const [scope, setScope] = useState<'file' | 'all'>('file')
  // Runs of consecutive edits stay collapsed until opened.
  const [expandedGroups, setExpandedGroups] = useState<Set<string>>(new Set())
  // A plan that conflicts with newer content, waiting on merge/overwrite.
  const [pending, setPending] = useState<PendingApply | null>(null)
  // Two snapshots marked for comparison (Ctrl/Cmd+Click), like entries.
  const [compareFileId, setCompareFileId] = useState('')
  const [compareSnapshot, setCompareSnapshot] = useState<{ text: string; loading: boolean; error: string }>({
    text: '',
    loading: false,
    error: '',
  })
  // Snapshot ids whose content matches the search term. Reading happens in a
  // debounced pass, since the list only knows paths and ids up front.
  const [snapshotMatches, setSnapshotMatches] = useState<Set<string> | null>(null)
  // Which search hit the diff is scrolled to, and how many there are.
  const [hitIndex, setHitIndex] = useState(0)
  const [hitCount, setHitCount] = useState(0)

  // Panel-scoped keyboard handling instead of window-wide listeners, so the
  // shortcuts cannot swallow the browser's Ctrl+T or fire while typing.
  const dialogRef = useRef<HTMLDivElement | null>(null)
  const listRef = useRef<HTMLDivElement | null>(null)
  const detailRef = useRef<HTMLDivElement | null>(null)

  useEffect(() => {
    listRef.current?.focus()
  }, [])

  // A new target starts from its first hit, so the counter never points at a
  // position that the diff no longer has.
  useEffect(() => {
    setHitIndex(0)
  }, [searchQuery, selectedEntryId, selectedFileId, compareEntryId, compareFileId, previewBase])

  // Load server-side file history
  useEffect(() => {
    let cancelled = false
    void (async () => {
      try {
        const list = await IDEService.LocalHistoryList(path)
        if (cancelled) return
        setFileEntries(list ?? [])
        setSelectedFileId(list?.[0]?.id ?? '')
        setCompareFileId('')
      } catch (e) {
        if (!cancelled) setSnapshot({ text: '', loading: false, error: describe(e) })
      }
    })()
    return () => {
      cancelled = true
    }
  }, [path])

  // Load the change history from the storage backend the editor writes to
  // (IndexedDB, with a localStorage fallback), keeping the two stacks apart so
  // undone entries can be tagged and redone instead of restored again.
  const loadTransactions = useCallback(async () => {
    try {
      const [applied, undone] = await Promise.all([storage.getChangeStack(), storage.getUndoneStack()])
      setEntries([...toTimeline(undone, 'undone'), ...toTimeline(applied, 'applied')])
    } catch {
      setEntries([])
    }
  }, [])

  // Load once, then stay in sync: history can change while the panel is open
  // (undo, restore, another window), and a stale list lets the user restore an
  // entry that no longer applies.
  useEffect(() => {
    void loadTransactions()
    const unsubscribe = subscribeToStacks(() => void loadTransactions())
    const onFocus = () => void loadTransactions()
    window.addEventListener('focus', onFocus)
    return () => {
      unsubscribe()
      window.removeEventListener('focus', onFocus)
    }
  }, [loadTransactions])

  // Snapshots only carry a path and an id, so "where was that method" needs the
  // stored content to be searched too. One debounced pass reads each snapshot
  // and keeps the ids that match; anything still unread simply does not match
  // until the pass finishes.
  useEffect(() => {
    const needle = searchQuery.trim().toLowerCase()
    if (!needle || fileEntries.length === 0) {
      setSnapshotMatches(null)
      return
    }
    let cancelled = false
    // Do not keep matches from the previous term while this pass runs.
    setSnapshotMatches(null)
    const timer = setTimeout(() => {
      void (async () => {
        const matches = new Set<string>()
        for (const entry of fileEntries) {
          if (cancelled) return
          try {
            const text = await IDEService.LocalHistoryRead(path, entry.id)
            if (text.toLowerCase().includes(needle)) matches.add(entry.id)
          } catch {
            // An unreadable snapshot is not a match.
          }
        }
        if (!cancelled) setSnapshotMatches(matches)
      })()
    }, 200)
    return () => {
      cancelled = true
      clearTimeout(timer)
    }
  }, [searchQuery, fileEntries, path])

  const filteredFileEntries = useMemo(() => {
    if (!searchQuery) return fileEntries
    const lower = searchQuery.toLowerCase()
    return fileEntries.filter(
      entry =>
        entry.path.toLowerCase().includes(lower) ||
        entry.id.toLowerCase().includes(lower) ||
        Boolean(snapshotMatches?.has(entry.id)),
    )
  }, [fileEntries, searchQuery, snapshotMatches])

  // Search covers titles, action kinds, paths and the changed content itself,
  // so "where did I delete that method" works without opening each entry.
  const dateFilteredEntries = useMemo(() => {
    const lower = searchQuery.toLowerCase()
    const now = new Date()
    const todayMidnight = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime()
    const weekAgo = todayMidnight - 6 * DAY_MS
    const monthAgo = todayMidnight - 29 * DAY_MS

    const matchesQuery = (entry: TimelineEntry) => {
      if (!lower) return true
      if (entry.title.toLowerCase().includes(lower)) return true
      if (entry.actionKind.toLowerCase().includes(lower)) return true
      return entry.files.some(
        file =>
          file.path.toLowerCase().includes(lower) ||
          file.oldContent.toLowerCase().includes(lower) ||
          file.newContent.toLowerCase().includes(lower),
      )
    }

    return entries
      .filter(matchesQuery)
      .filter(entry => {
        // Ranges are inclusive of the current day/week/month; the old
        // implementation cut everything from midnight onward.
        if (dateRange === 'today') return entry.timestamp >= todayMidnight
        if (dateRange === 'this-week') return entry.timestamp >= weekAgo
        if (dateRange === 'this-month') return entry.timestamp >= monthAgo
        if (dateRange === 'custom') {
          if (dateStart && entry.timestamp < dateStart.getTime()) return false
          if (dateEnd) {
            const end = new Date(dateEnd)
            end.setHours(23, 59, 59, 999)
            if (entry.timestamp > end.getTime()) return false
          }
          return true
        }
        return true
      })
      .sort((a, b) => b.timestamp - a.timestamp)
  }, [entries, searchQuery, dateRange, dateStart, dateEnd])

  // The current file's own history: snapshots are already per file, and a
  // multi-file entry only belongs here when it touched this path.
  const scopedEntries = useMemo(
    () =>
      scope === 'file'
        ? dateFilteredEntries.filter(entry => entry.files.some(file => file.path === path))
        : dateFilteredEntries,
    [dateFilteredEntries, scope, path],
  )

  /**
   * Interleave snapshots and changes on one time axis, and fold runs of
   * consecutive edits to the same file into a group so a burst of small edits
   * does not bury the checkpoints around it. Grouping is display only: every
   * entry keeps its state and stays individually applicable.
   */
  const timelineRows = useMemo(() => {
    const rows: TimelineRow[] = []
    let run: TimelineEntry[] = []
    const flush = () => {
      if (run.length === 0) return
      if (run.length === 1) {
        rows.push({ kind: 'change', id: run[0].id, time: run[0].timestamp, entry: run[0] })
      } else {
        rows.push({ kind: 'group', id: 'group:' + run[run.length - 1].id, time: run[0].timestamp, entries: [...run] })
      }
      run = []
    }
    for (const entry of scopedEntries) {
      const previous = run[run.length - 1]
      const single = entry.files.length === 1
      const samePath = Boolean(previous) && single && previous.files.length === 1 && previous.files[0].path === entry.files[0].path
      const close = previous ? previous.timestamp - entry.timestamp <= GROUP_WINDOW_MS : false
      if (previous && samePath && close) run.push(entry)
      else {
        flush()
        run = [entry]
      }
    }
    flush()
    for (const entry of filteredFileEntries) {
      rows.push({ kind: 'snapshot', id: entry.id, time: entry.millis, entry })
    }
    return rows.sort((a, b) => b.time - a.time)
  }, [scopedEntries, filteredFileEntries])

  /**
   * The rows the keyboard can reach, in the order they are drawn: collapsed
   * groups hide their entries, snapshots are rows too. Navigating the raw
   * entry list instead used to skip every snapshot and land on entries folded
   * inside a group.
   */
  const selectableRows = useMemo(() => {
    const rows: Array<{ kind: 'snapshot' | 'change'; id: string }> = []
    for (const item of timelineRows) {
      if (item.kind === 'snapshot') rows.push({ kind: 'snapshot', id: item.id })
      else if (item.kind === 'change') rows.push({ kind: 'change', id: item.id })
      else if (expandedGroups.has(item.id)) {
        for (const entry of item.entries) rows.push({ kind: 'change', id: entry.id })
      }
    }
    return rows
  }, [timelineRows, expandedGroups])

  // Check every entry against the files as they are now, so a stale entry is
  // flagged in the list instead of surprising the user with a confirm after the
  // click. The cache makes the whole timeline cost one read per distinct file.
  useEffect(() => {
    let cancelled = false
    // Every keystroke changes currentContent; re-planning the entire timeline at
    // that rate is wasted work, so wait for a short pause and drop the run when
    // another edit arrives first.
    const timer = setTimeout(() => void (async () => {
      const cache: FileStateCache = new Map()
      const nextChecks = new Map<string, EntryCheck>()
      for (const entry of entries) {
        const direction: Direction = entry.state === 'applied' ? 'undo' : 'redo'
        const plan = await planHistory(
          entry.files,
          direction,
          { activePath: path, activeContent: currentContent },
          cache,
        )
        if (cancelled) return
        nextChecks.set(entry.id, {
          conflict: plan.conflicts.length,
          missing: plan.missing.length,
          noop: plan.files.filter(item => item.noop).length,
        })
      }
      setChecks(nextChecks)
      setCurrentByPath(cache)
    })(), 250)
    return () => {
      cancelled = true
      clearTimeout(timer)
    }
  }, [entries, path, currentContent])

  const selectedEntry = useMemo(
    () => entries.find(entry => entry.id === selectedEntryId) ?? null,
    [entries, selectedEntryId],
  )
  const compareEntry = useMemo(
    () => entries.find(entry => entry.id === compareEntryId) ?? null,
    [entries, compareEntryId],
  )

  // Load snapshot content when file selection changes
  useEffect(() => {
    if (!selectedFileId || selectedEntryId) {
      if (!selectedFileId) setSnapshot({ text: '', loading: false, error: '' })
      return
    }
    let cancelled = false
    setSnapshot({ text: '', loading: true, error: '' })
    void (async () => {
      try {
        const text = await IDEService.LocalHistoryRead(path, selectedFileId)
        if (!cancelled) setSnapshot({ text, loading: false, error: '' })
      } catch (e) {
        if (!cancelled) setSnapshot({ text: '', loading: false, error: describe(e) })
      }
    })()
    return () => {
      cancelled = true
    }
  }, [path, selectedFileId, selectedEntryId])

  // Content of the snapshot marked as the comparison base.
  useEffect(() => {
    if (!compareFileId) {
      setCompareSnapshot({ text: '', loading: false, error: '' })
      return
    }
    let cancelled = false
    setCompareSnapshot({ text: '', loading: true, error: '' })
    void (async () => {
      try {
        const text = await IDEService.LocalHistoryRead(path, compareFileId)
        if (!cancelled) setCompareSnapshot({ text, loading: false, error: '' })
      } catch (e) {
        if (!cancelled) setCompareSnapshot({ text: '', loading: false, error: describe(e) })
      }
    })()
    return () => {
      cancelled = true
    }
  }, [path, compareFileId])

  // Preview of the selected entry, or of the A→B comparison when a second
  // entry is marked. "With current" diffs the file as it is now against the
  // content this entry would write, which is what a restore actually changes.
  const preview = useMemo(() => {
    if (!selectedEntry) return null
    const direction: Direction = selectedEntry.state === 'applied' ? 'undo' : 'redo'
    const targetOf = (file: TimelineFile) => (direction === 'undo' ? file.oldContent : file.newContent)
    if (compareEntry) {
      const files: PreviewFile[] = selectedEntry.files.map(file => {
        const base = compareEntry.files.find(candidate => candidate.path === file.path)
        return {
          path: file.path,
          rows: unifiedDiff(base?.newContent ?? '', file.newContent),
        }
      })
      return {
        kind: 'compare' as const,
        title: compareEntry.title + '  →  ' + selectedEntry.title,
        files,
      }
    }
    const files: PreviewFile[] = selectedEntry.files.map(file => {
      const state = currentByPath.get(file.path)
      const target = targetOf(file)
      // A file that is gone has no live side to compare with: keep the
      // recorded diff and let the badge say the file is missing.
      const live = previewBase === 'current' && state?.exists === true
      return {
        path: file.path,
        rows: unifiedDiff(live ? state.current : file.oldContent ?? '', live ? target : file.newContent ?? ''),
        state,
        target,
      }
    })
    return {
      kind: 'entry' as const,
      title: selectedEntry.title,
      files,
    }
  }, [selectedEntry, compareEntry, previewBase, currentByPath])

  const rows = useMemo<DiffRow[]>(() => {
    // Two snapshots: the marked one is the old side, the selected one the new.
    if (compareFileId && selectedFileId) return unifiedDiff(compareSnapshot.text, snapshot.text)
    if (mode === 'snapshot') {
      if (!snapshot.text) return []
      return snapshot.text.replace(/\r\n/g, '\n').split('\n').map(text => ({ kind: 'same' as const, text }))
    }
    return unifiedDiff(snapshot.text, currentContent)
  }, [compareFileId, selectedFileId, compareSnapshot.text, mode, snapshot.text, currentContent])

  // Hits are marked inside the diff; the counter and arrows walk all of them
  // instead of only the first being reachable. The count is measured after the
  // preview has rendered.
  useEffect(() => {
    const container = detailRef.current
    const hits = container ? container.querySelectorAll('.diff-hit') : []
    setHitCount(hits.length)
    if (!container || !searchQuery.trim() || hits.length === 0) return
    const target = hits[Math.min(Math.max(hitIndex, 0), hits.length - 1)]
    if (target instanceof HTMLElement) target.scrollIntoView({ block: 'center' })
  }, [searchQuery, hitIndex, preview, rows, snapshot.text, compareSnapshot.text])

  /**
   * Write a planned apply and report what it did. `merged` replaces the target
   * of the files whose newer content the user chose to merge around.
   */
  const commitPlan = async (
    plan: HistoryPlan,
    optionsFor?: (restored: RestoredFile[]) => ApplyOptions | undefined,
    merged?: Map<string, string>,
  ) => {
    const writes = merged
      ? plan.writes.flatMap(item => {
          const text = merged.get(item.file.path)
          // A merge that ended up matching the file is not a write.
          if (text === undefined || text === item.current) return []
          return [{ ...item, target: text }]
        })
      : plan.writes
    if (writes.length === 0) {
      setPending(null)
      setError('Nothing to write: the merged result already matches what is on disk.')
      return
    }
    setBusy(true)
    setError('')
    try {
      const result = await commitHistory({ ...plan, writes })
      if (result.errors.length > 0) {
        setError(result.errors.join('\n'))
        return
      }
      setPending(null)
      // Report the files that were actually written, not the ones the entry
      // mentions: the caller moves (or splits) the entry from that list, so a
      // skipped file keeps its state instead of being marked applied.
      onRestored(result.activeContent ?? currentContent, result.restored, optionsFor?.(result.restored))
      onClose()
    } catch (e) {
      setError(describe(e))
    } finally {
      setBusy(false)
    }
  }

  const applyFiles = async (
    files: HistoryFile[],
    direction: Direction,
    optionsFor?: (restored: RestoredFile[]) => ApplyOptions | undefined,
    /** When set, asked before the plan so a large revert is explained up front. */
    intro?: string,
    /** Write files that no longer exist back, instead of skipping them. */
    recreateMissing = false,
  ) => {
    if (intro && !window.confirm(intro)) return
    setBusy(true)
    setError('')
    try {
      const plan = await planHistory(
        files,
        direction,
        { activePath: path, activeContent: currentContent },
        undefined,
        { recreateMissing },
      )
      // A conflict is a decision, not a yes/no: newer content can be merged
      // around the restored lines, so the choice is shown inline next to the
      // diff (with the file list) instead of in a confirm dialog.
      if (plan.conflicts.length > 0 || plan.missing.length > 0) {
        const merged = new Map<string, string>()
        for (const item of plan.conflicts) {
          const base = direction === 'undo' ? item.file.newContent : item.file.oldContent
          const result = mergeChange(base ?? '', item.current, item.target)
          if (result) merged.set(item.file.path, result.text)
        }
        setPending({ plan, merged, optionsFor, files, direction })
        return
      }
      await commitPlan(plan, optionsFor)
    } catch (e) {
      setError(describe(e))
    } finally {
      setBusy(false)
    }
  }

  /** Resolve a conflicting apply: merge the newer edits or overwrite them. */
  const commitPending = (mode: 'merge' | 'overwrite') => {
    if (!pending) return
    const { plan, merged, optionsFor } = pending
    void commitPlan(plan, optionsFor, mode === 'merge' ? merged : undefined)
  }

  const replayOptions = (entry: TimelineEntry, direction: Direction) => (restored: RestoredFile[]) => ({
    replay: { id: entry.id, direction, paths: restored.map(file => file.path) },
  })

  const applyEntry = (entry: TimelineEntry) => {
    const direction: Direction = entry.state === 'applied' ? 'undo' : 'redo'
    void applyFiles(entry.files, direction, replayOptions(entry, direction))
  }

  const applySingleFile = (entry: TimelineEntry, file: TimelineFile, recreateMissing = false) => {
    const direction: Direction = entry.state === 'applied' ? 'undo' : 'redo'
    void applyFiles([file], direction, replayOptions(entry, direction), undefined, recreateMissing)
  }

  /** Applied entries newer than the selected point, oldest first. */
  const rewindable = useMemo(() => {
    if (!selectedEntry || selectedEntry.state !== 'applied') return []
    return entries
      .filter(entry => entry.state === 'applied' && entry.timestamp > selectedEntry.timestamp)
      .sort((a, b) => a.timestamp - b.timestamp)
  }, [entries, selectedEntry])

  /**
   * Revert to a point: undo every later applied entry at once. The per-path
   * files are merged so each path is written once, from the oldest pre-image
   * to the newest post-image, and the whole thing goes through the same
   * snapshot-then-write engine as any other restore.
   */
  const rewindTo = (entry: TimelineEntry) => {
    if (rewindable.length === 0) return
    const merged = new Map<string, HistoryFile>()
    for (const candidate of rewindable) {
      for (const file of candidate.files) {
        const existing = merged.get(file.path)
        merged.set(
          file.path,
          existing
            ? // Undoing oldest→newest ends at the oldest pre-image, while the
              // disk holds the newest post-image, which is what planHistory
              // checks against.
              { path: file.path, oldContent: existing.oldContent, newContent: file.newContent }
            : { path: file.path, oldContent: file.oldContent, newContent: file.newContent },
        )
      }
    }
    const files = [...merged.values()]
    const listed = files.slice(0, 12).map(file => file.path).join('\n')
    const more = files.length > 12 ? '\n…and ' + (files.length - 12) + ' more file(s)' : ''
    void applyFiles(
      files,
      'undo',
      () => ({ rewind: { ids: rewindable.map(candidate => candidate.id) } }),
      'Revert ' +
        rewindable.length +
        ' change' +
        (rewindable.length === 1 ? '' : 's') +
        ' applied after ' +
        new Date(entry.timestamp).toLocaleString() +
        '?\n\n' +
        listed +
        more +
        '\n\nEach file is snapshotted before it is written, and the revert is recorded as one step: Ctrl+Z brings all of it back.\n\nContinue?',
    )
  }

  const restoreSnapshot = async () => {
    if (!selectedFileId) return
    const unsaved = dirty ? '\n\nThis file has unsaved changes; they are replaced by the snapshot.' : ''
    if (
      !window.confirm(
        'Restore the version from ' + selectedFileId + '?' + unsaved + '\n\nThe current file content is kept in local history.',
      )
    ) {
      return
    }
    setBusy(true)
    setError('')
    try {
      const target = await IDEService.LocalHistoryRead(path, selectedFileId)
      // Same plan/commit engine as undo and redo: the content being replaced is
      // snapshotted before the write, a failed write rolls back, and the buffer
      // is what gets overwritten, not the disk quietly behind it.
      const plan = await planHistory(
        [{ path, oldContent: target, newContent: currentContent }],
        'undo',
        { activePath: path, activeContent: currentContent },
      )
      const result = await commitHistory(plan)
      if (result.errors.length > 0) {
        setError(result.errors.join('\n'))
        return
      }
      onRestored(result.activeContent ?? currentContent, result.restored)
      onClose()
    } catch (e) {
      setError(describe(e))
    } finally {
      setBusy(false)
    }
  }

  const selectEntry = (id: string) => {
    setSelectedFileId('')
    setSelectedEntryId(id)
  }

  const handleListKeyDown = (event: ReactKeyboardEvent<HTMLDivElement>) => {
    const key = event.key
    const navigate = key === 'ArrowDown' || key === 'ArrowUp' || key === 'Home' || key === 'End'
    if (!navigate && key !== 'Enter') return
    if (selectableRows.length === 0) return
    event.preventDefault()
    if (key === 'Enter') {
      if (selectedEntry) applyEntry(selectedEntry)
      return
    }
    const currentId = selectedEntryId || selectedFileId
    const currentIndex = selectableRows.findIndex(row => row.id === currentId)
    let next: number
    if (key === 'Home') next = 0
    else if (key === 'End') next = selectableRows.length - 1
    else {
      const step = key === 'ArrowDown' ? 1 : -1
      next = currentIndex < 0 ? 0 : Math.min(selectableRows.length - 1, Math.max(0, currentIndex + step))
    }
    const row = selectableRows[next]
    if (row.kind === 'snapshot') {
      setSelectedEntryId('')
      setSelectedFileId(row.id)
    } else {
      selectEntry(row.id)
    }
  }

  const handleDialogKeyDown = (event: ReactKeyboardEvent<HTMLDivElement>) => {
    if (event.key !== 'Escape') return
    event.preventDefault()
    event.stopPropagation()
    if (compareEntryId) {
      setCompareEntryId('')
      return
    }
    onClose()
  }

  // Badges that answer "can I still apply this entry?" before the click.
  const checkBadges = (entry: TimelineEntry) => {
    const check = checks.get(entry.id)
    if (!check) return null
    const quiet = check.conflict === 0 && check.missing === 0
    return (
      <>
        {check.conflict > 0 && (
          <span
            className='history-badge conflict'
            title={check.conflict + ' of ' + entry.files.length + ' file(s) changed after this entry: applying overwrites them'}
          >
            {check.conflict} changed
          </span>
        )}
        {check.missing > 0 && (
          <span
            className='history-badge missing'
            title={
              check.missing +
              ' file(s) no longer exist: they are skipped, or written back with this entry\'s content by Recreate'
            }
          >
            {check.missing} missing
          </span>
        )}
        {quiet && check.noop === entry.files.length && (
          <span className='history-badge clean' title='The files already hold this content, nothing would be written'>
            no change
          </span>
        )}
      </>
    )
  }

  const renderSnapshot = (entry: HistoryEntry) => (
    <div
      key={entry.id}
      className={
        'history-row' +
        (entry.id === selectedFileId ? ' active' : '') +
        (entry.id === compareFileId ? ' compare' : '')
      }
      onClick={event => {
        // Ctrl/Cmd+Click marks the comparison base, mirroring change entries.
        if (event.ctrlKey || event.metaKey) {
          event.preventDefault()
          setCompareFileId(prev => (prev === entry.id ? '' : entry.id))
          return
        }
        setSelectedEntryId('')
        setSelectedFileId(entry.id)
        // Selecting the comparison base itself would diff it against nothing.
        if (entry.id === compareFileId) setCompareFileId('')
      }}
      onDoubleClick={() => {
        setSelectedFileId(entry.id)
        void restoreSnapshot()
      }}
      title={'Snapshot taken ' + entry.savedAt + '\nCtrl/Cmd+Click to compare'}
    >
      <div className='history-row-head'>
        <span className='history-row-title'>{entry.path.split(/[\\/]/).pop() || entry.path}</span>
        <span className='history-badge clean'>snapshot</span>
        <span className='history-row-meta'>{formatBytes(entry.size)}</span>
      </div>
      <span className='history-row-meta'>{entry.savedAt}</span>
    </div>
  )

  const renderChange = (entry: TimelineEntry, child = false) => (
    <div
      key={entry.id}
      className={
        'history-row' +
        (child ? ' child' : '') +
        (entry.id === selectedEntryId ? ' active' : '') +
        (entry.id === compareEntryId ? ' compare' : '') +
        (entry.state === 'undone' ? ' undone' : '')
      }
      onClick={event => {
        // Ctrl/Cmd+Click marks the comparison base instead of selecting, so two
        // entries can be diffed against each other.
        if (event.ctrlKey || event.metaKey) {
          event.preventDefault()
          setCompareEntryId(prev => (prev === entry.id ? '' : entry.id))
          return
        }
        selectEntry(entry.id)
      }}
      onDoubleClick={() => applyEntry(entry)}
      title={
        entry.title +
        ' • ' +
        new Date(entry.timestamp).toLocaleString() +
        ' • ' +
        entry.files.length +
        ' file(s) • ' +
        entry.actionKind +
        '\nCtrl/Cmd+Click to compare'
      }
    >
      <div className='history-row-head'>
        <span className='history-row-title' style={{ color: getActionKindColor(entry.actionKind) }}>
          {entry.title}
        </span>
        {checkBadges(entry)}
        <span className={'history-badge ' + entry.state}>{entry.state}</span>
      </div>
      <span className='history-row-meta'>
        {new Date(entry.timestamp).toLocaleString()} · {entry.actionKind} · {entry.files.length} file
        {entry.files.length === 1 ? '' : 's'}
      </span>
    </div>
  )

  const hasSelection = Boolean(selectedEntry || selectedFileId)

  return (
    <div className='modal-backdrop' onClick={onClose}>
      <div
        className='history-modal'
        ref={dialogRef}
        tabIndex={-1}
        role='dialog'
        aria-modal='true'
        aria-label='Local history'
        onKeyDown={handleDialogKeyDown}
        onClick={event => event.stopPropagation()}
      >
        <div className='diff-header'>
          <span className='diff-path' title={path}>Visual history · {path}</span>
          <div className='diff-actions'>
            {selectedEntry && (
              <button onClick={() => applyEntry(selectedEntry)} disabled={busy}>
                {busy ? 'Applying…' : selectedEntry.state === 'applied' ? 'Restore' : 'Redo'}
              </button>
            )}
            {selectedEntry && rewindable.length > 0 && (
              <button
                onClick={() => rewindTo(selectedEntry)}
                disabled={busy}
                title={
                  'Undo the ' +
                  rewindable.length +
                  ' change(s) applied after this point as one restore step'
                }
              >
                {busy ? 'Reverting…' : 'Revert to here'}
              </button>
            )}
            {selectedFileId && (
              <button onClick={() => void restoreSnapshot()} disabled={busy}>
                {busy ? 'Restoring…' : 'Restore snapshot'}
              </button>
            )}
            <button onClick={onClose}>Close</button>
          </div>
        </div>

        <div className='history-body'>
          <div className='history-sidebar'>
            <div className='history-sidebar-head'>
              <input
                type='text'
                placeholder='Search titles, paths or code…'
                value={searchQuery}
                onChange={e => setSearchQuery(e.target.value)}
                className='history-search-input'
                aria-label='Search history'
              />
              <div className='history-toolbar' style={{ display: 'flex', flexWrap: 'wrap', gap: 4, alignItems: 'center' }}>
                <button
                  className={'history-show-all' + (scope === 'file' ? ' active' : '')}
                  onClick={() => setScope('file')}
                  title='This file: its snapshots and the changes that touched it'
                >
                  This file
                </button>
                <button
                  className={'history-show-all' + (scope === 'all' ? ' active' : '')}
                  onClick={() => setScope('all')}
                  title='Every change in the project'
                >
                  All files
                </button>
                <button className='history-show-all' onClick={() => { setDateRange('all'); setDateStart(null); setDateEnd(null) }}>All</button>
                <button className='history-show-all' onClick={() => { setDateRange('today'); setDateStart(null); setDateEnd(null) }}>Today</button>
                <button className='history-show-all' onClick={() => { setDateRange('this-week'); setDateStart(null); setDateEnd(null) }}>7 days</button>
                <button className='history-show-all' onClick={() => { setDateRange('this-month'); setDateStart(null); setDateEnd(null) }}>30 days</button>
                <input
                  type='date'
                  style={{ width: 110 }}
                  aria-label='History from date'
                  onChange={e => { setDateRange('custom'); setDateStart(e.target.value ? new Date(e.target.value) : null) }}
                  value={dateStart ? dateStart.toISOString().slice(0, 10) : ''}
                />
                <input
                  type='date'
                  style={{ width: 110 }}
                  aria-label='History to date'
                  onChange={e => { setDateRange('custom'); setDateEnd(e.target.value ? new Date(e.target.value) : null) }}
                  value={dateEnd ? dateEnd.toISOString().slice(0, 10) : ''}
                />
              </div>
            </div>

            <div
              className='history-rows'
              ref={listRef}
              tabIndex={0}
              onKeyDown={handleListKeyDown}
              aria-label='History entries'
            >
              <div className='history-group-title'>
                {scope === 'file' ? 'This file' : 'All files'} · {timelineRows.length}
              </div>
              {timelineRows.length === 0 ? (
                <div className='history-empty'>
                  {searchQuery || dateRange !== 'all'
                    ? 'No history matches this filter.'
                    : scope === 'file'
                      ? 'No history for this file yet.'
                      : 'No changes recorded yet.'}
                </div>
              ) : (
                timelineRows.map(item => {
                  if (item.kind === 'snapshot') return renderSnapshot(item.entry)
                  if (item.kind === 'change') return renderChange(item.entry)
                  const open = expandedGroups.has(item.id)
                  const newest = item.entries[0]
                  const oldest = item.entries[item.entries.length - 1]
                  return (
                    <div key={item.id}>
                      <div
                        className={'history-row group-head' + (open ? ' open' : '')}
                        onClick={() =>
                          setExpandedGroups(prev => {
                            const next = new Set(prev)
                            if (next.has(item.id)) next.delete(item.id)
                            else next.add(item.id)
                            return next
                          })
                        }
                        title='Consecutive edits to one file, grouped. Open to preview and apply them one by one.'
                      >
                        <div className='history-row-head'>
                          <span className='history-row-title'>
                            {item.entries.length} edits · {oldest.files[0].path.split(/[\\/]/).pop() || oldest.files[0].path}
                          </span>
                          <span className='history-badge'>{open ? '−' : '+'}</span>
                        </div>
                        <span className='history-row-meta'>
                          {new Date(oldest.timestamp).toLocaleTimeString()} – {new Date(newest.timestamp).toLocaleTimeString()}
                        </span>
                      </div>
                      {open && item.entries.map(entry => renderChange(entry, true))}
                    </div>
                  )
                })
              )}
            </div>
          </div>

          <div className='history-detail'>
            <div className='history-detail-head'>
              <span className='diff-path'>
                {preview
                  ? preview.title
                  : selectedFileId
                    ? compareFileId
                      ? 'Snapshot ' + compareFileId + '  →  ' + selectedFileId
                      : 'Snapshot ' + selectedFileId
                    : 'Select an entry to preview'}
              </span>
              {searchQuery.trim() && (
                <span className='history-hits'>
                  <button
                    onClick={() => setHitIndex(index => Math.max(0, index - 1))}
                    disabled={hitCount === 0}
                    title='Previous match in the diff'
                  >
                    ↑
                  </button>
                  <span>{hitCount === 0 ? 'no hits' : Math.min(hitIndex + 1, hitCount) + ' / ' + hitCount}</span>
                  <button
                    onClick={() => setHitIndex(index => Math.min(hitCount - 1, index + 1))}
                    disabled={hitCount === 0}
                    title='Next match in the diff'
                  >
                    ↓
                  </button>
                </span>
              )}
              {preview?.kind === 'entry' && (
                <>
                  <button onClick={() => setPreviewBase('recorded')} className={previewBase === 'recorded' ? 'active' : ''}>
                    Recorded
                  </button>
                  <button onClick={() => setPreviewBase('current')} className={previewBase === 'current' ? 'active' : ''}>
                    With current
                  </button>
                </>
              )}
              {compareEntry && <button onClick={() => setCompareEntryId('')}>Clear compare</button>}
              {compareFileId && (
                <button onClick={() => setCompareFileId('')} title='Stop comparing the marked snapshot'>
                  Clear snapshot compare
                </button>
              )}
              {!preview && selectedFileId && !compareFileId && (
                <>
                  <button onClick={() => setMode('diff')} className={mode === 'diff' ? 'active' : ''}>Diff with current</button>
                  <button onClick={() => setMode('snapshot')} className={mode === 'snapshot' ? 'active' : ''}>Snapshot</button>
                </>
              )}
            </div>

            {pending && (
              <div className='history-pending'>
                <span className='history-pending-text'>
                  {pending.plan.conflicts.length > 0 &&
                    pending.plan.conflicts.length +
                      ' file(s) changed after this entry: ' +
                      pending.plan.conflicts.map(item => item.file.path).join(', ')}
                  {pending.plan.conflicts.length > 0 && pending.plan.missing.length > 0 && ' · '}
                  {pending.plan.missing.length > 0 &&
                    pending.plan.missing.length + ' no longer exist; Recreate writes them back'}
                </span>
                <span className='history-pending-actions'>
                  {pending.plan.missing.length > 0 && (
                    <button
                      onClick={() =>
                        void applyFiles(
                          pending.files,
                          pending.direction,
                          pending.optionsFor,
                          undefined,
                          true,
                        )
                      }
                      disabled={busy}
                      title='Write these files back with the content this entry records'
                    >
                      {busy ? 'Applying…' : 'Recreate ' + pending.plan.missing.length}
                    </button>
                  )}
                  {pending.plan.conflicts.length > 0 && (
                    <button
                      onClick={() => commitPending('merge')}
                      disabled={busy}
                      title={"Keep the newer changes outside the restored lines; lines both sides touched take this entry's content"}
                    >
                      {busy ? 'Applying…' : 'Merge'}
                    </button>
                  )}
                  {(pending.plan.writes.length > 0 || pending.plan.conflicts.length > 0) && (
                    <button
                      onClick={() => commitPending('overwrite')}
                      disabled={busy}
                      title='Write the entry content over the files; each file is snapshotted first'
                    >
                      {pending.plan.conflicts.length > 0 ? 'Overwrite' : 'Apply'}
                    </button>
                  )}
                  <button onClick={() => setPending(null)} disabled={busy}>
                    Cancel
                  </button>
                </span>
              </div>
            )}

            <div className='history-detail-scroll' ref={detailRef}>
              {error && (
                <div className='history-empty' style={{ color: '#f48771', whiteSpace: 'pre-wrap' }}>{error}</div>
              )}

              {preview ? (
                preview.files.length === 0 ? (
                  <div className='history-empty'>No content available.</div>
                ) : (
                  preview.files.map(file => {
                    const timelineFile = selectedEntry?.files.find(candidate => candidate.path === file.path)
                    return (
                      <div key={file.path}>
                        <div className='history-file-head'>
                          <span className='diff-path' title={file.path}>{file.path}</span>
                          {preview.kind === 'entry' && file.state && (
                            <span
                              className={
                                'history-badge ' +
                                (!file.state.exists
                                  ? 'missing'
                                  : file.state.current === file.target
                                    ? 'clean'
                                    : 'conflict')
                              }
                              title={
                                !file.state.exists
                                  ? 'This file no longer exists; applying this entry skips it'
                                  : file.state.current === file.target
                                    ? 'The file already holds this content'
                                    : 'This file changed after the entry: applying replaces the newer content (it is snapshotted first)'
                              }
                            >
                              {!file.state.exists
                                ? 'missing'
                                : file.state.current === file.target
                                  ? 'no change'
                                  : 'diverged'}
                            </span>
                          )}
                          {preview.kind === 'entry' && timelineFile && (
                            <button
                              className='history-show-all'
                              disabled={busy}
                              onClick={() =>
                                applySingleFile(
                                  selectedEntry as TimelineEntry,
                                  timelineFile,
                                  Boolean(file.state && !file.state.exists),
                                )
                              }
                              title={
                                file.state && !file.state.exists
                                  ? 'Write this deleted file back with the content this entry records'
                                  : 'Restore only ' + file.path
                              }
                            >
                              {file.state && !file.state.exists ? 'Recreate file' : 'Apply this file'}
                            </button>
                          )}
                        </div>
                        <DiffView rows={file.rows} highlight={searchQuery} />
                      </div>
                    )
                  })
                )
              ) : selectedFileId ? (
                <>
                  {snapshot.loading && <div className='history-empty'>Loading snapshot…</div>}
                  {snapshot.error && <div className='history-empty' style={{ color: '#f48771' }}>{snapshot.error}</div>}
                  {compareFileId && compareSnapshot.loading && (
                    <div className='history-empty'>Loading the comparison snapshot…</div>
                  )}
                  {compareFileId && compareSnapshot.error && (
                    <div className='history-empty' style={{ color: '#f48771' }}>{compareSnapshot.error}</div>
                  )}
                  {!snapshot.loading &&
                    !snapshot.error &&
                    (!compareFileId || (!compareSnapshot.loading && !compareSnapshot.error)) && (
                      <DiffView rows={rows} highlight={searchQuery} />
                    )}
                  <p className='panel-hint history-footer'>
                    {compareFileId
                      ? '− lines are in ' + compareFileId + ', + lines are in ' + selectedFileId + '.'
                      : mode === 'diff'
                        ? '− lines existed in the snapshot, + lines are in the current buffer.'
                        : 'Read-only view of the selected snapshot.'}
                  </p>
                </>
              ) : (
                <div className='history-empty'>
                  {entries.length === 0 && fileEntries.length === 0
                    ? 'No local history yet. Edits are recorded here as you work.'
                    : 'Click an entry to preview its diff. Ctrl/Cmd+Click a second entry to compare the two.'}
                </div>
              )}

              {hasSelection && !preview && !selectedFileId && (
                <p className='panel-hint'>Press Enter to apply, Escape to close.</p>
              )}
            </div>
          </div>
        </div>
      </div>
    </div>
  )
}
