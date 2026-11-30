import * as IDEService from '../../bindings/github.com/example/idea-editor/ideservice'

/** One file touched by a change transaction. */
export interface HistoryFile {
  path: string
  oldContent: string
  newContent: string
  title?: string
}

/** `undo` writes oldContent back; `redo` re-applies newContent. */
export type Direction = 'undo' | 'redo'

export interface RestoredFile {
  path: string
  /** Content that was in place before this apply. */
  oldContent: string
  /** Content this apply wrote. */
  newContent: string
}

export interface PlannedFile {
  file: HistoryFile
  /** Content currently on disk (or in the open buffer). */
  current: string
  exists: boolean
  target: string
  /** The file moved on since the entry was recorded. */
  conflict: boolean
  /** The file already holds the target content, so there is nothing to write. */
  noop: boolean
}

export interface HistoryPlan {
  direction: Direction
  activePath: string
  files: PlannedFile[]
  conflicts: PlannedFile[]
  /** Referenced by the entry but no longer on disk. */
  missing: PlannedFile[]
  writes: PlannedFile[]
}

/** What a path holds right now, so many entries can be checked with one read. */
export interface FileState {
  current: string
  exists: boolean
}

export type FileStateCache = Map<string, FileState>

export interface PlanOptions {
  /**
   * Files the entry mentions but that no longer exist are written back with the
   * entry's content instead of being skipped. Undoing that write puts the empty
   * pre-image back (the plan engine has no "remove file" step).
   */
  recreateMissing?: boolean
}

export interface CommitResult {
  restored: RestoredFile[]
  errors: string[]
  /** Content the active file ended up with, when it was part of the apply. */
  activeContent: string | null
}

function describe(error: unknown): string {
  return error instanceof Error ? error.message : String(error)
}

/**
 * Work out what an undo/redo would do without touching the disk: read every
 * file, compare it with what the entry expects, and keep files that no longer
 * exist apart from real conflicts so the caller can skip or recreate them.
 */
export async function planHistory(
  files: HistoryFile[],
  direction: Direction,
  context: { activePath: string; activeContent: string },
  /** Shared across calls so a whole timeline costs one read per file. */
  cache?: FileStateCache,
  options?: PlanOptions,
): Promise<HistoryPlan> {
  const planned: PlannedFile[] = []
  for (const file of files) {
    let current = ''
    let exists = true
    if (file.path === context.activePath) {
      // The open buffer is the truth for the active file: it may hold edits
      // that were never written to disk.
      current = context.activeContent
    } else {
      const cached = cache?.get(file.path)
      if (cached) {
        current = cached.current
        exists = cached.exists
      } else {
        try {
          current = await IDEService.ReadFile(file.path)
        } catch {
          exists = false
        }
      }
    }
    cache?.set(file.path, { current, exists })
    const target = (direction === 'undo' ? file.oldContent : file.newContent) ?? ''
    const expected = (direction === 'undo' ? file.newContent : file.oldContent) ?? ''
    planned.push({
      file,
      current,
      exists,
      target,
      conflict: exists && current !== expected,
      noop: exists && current === target,
    })
  }
  const recreate = options?.recreateMissing === true
  return {
    direction,
    activePath: context.activePath,
    files: planned,
    conflicts: planned.filter(item => item.conflict),
    // Re-created files are something the caller asked for, not a skip.
    missing: planned.filter(item => !item.exists && !recreate),
    writes: planned.filter(item => (item.exists || recreate) && !item.noop),
  }
}

/**
 * Snapshot every file first, then write. If any write fails, the files already
 * written are put back, so a failed apply never leaves a half-restored
 * workspace behind.
 */
export async function commitHistory(plan: HistoryPlan): Promise<CommitResult> {
  const errors: string[] = []

  // A file that does not exist yet has no pre-image to snapshot.
  for (const item of plan.writes) {
    if (!item.exists) continue
    try {
      await IDEService.LocalHistorySnapshot(item.file.path)
    } catch (error) {
      errors.push(`Could not snapshot ${item.file.path}: ${describe(error)}`)
    }
  }
  // Without the pre-images the restore would not be recoverable, so stop
  // before the first write rather than after it.
  if (errors.length > 0) return { restored: [], errors, activeContent: null }

  const restored: RestoredFile[] = []
  // Files this apply created: writing their empty pre-image back would leave an
  // empty file behind, so a rollback leaves them as they are instead.
  const created = new Set<string>()
  for (const item of plan.writes) {
    try {
      await IDEService.WriteFile(item.file.path, item.target)
      if (!item.exists) created.add(item.file.path)
      restored.push({
        path: item.file.path,
        oldContent: item.current,
        newContent: item.target,
      })
    } catch (error) {
      errors.push(`Could not write ${item.file.path}: ${describe(error)}`)
      for (const done of restored) {
        if (created.has(done.path)) continue
        try {
          await IDEService.WriteFile(done.path, done.oldContent)
        } catch {
          // Keep the original error; the rollback failure is secondary.
        }
      }
      return { restored: [], errors, activeContent: null }
    }
  }

  const active = restored.find(item => item.path === plan.activePath)
  return { restored, errors, activeContent: active ? active.newContent : null }
}
