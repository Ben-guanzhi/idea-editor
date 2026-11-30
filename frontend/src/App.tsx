import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import './App.css'
import { useIDE } from './hooks/useIDE'
import type { SaveDelta } from './hooks/useIDE'
import { UsagesDialog } from './components/UsagesDialog'
import { SearchEverywhere } from './components/SearchEverywhere'
import type { SearchTarget } from './components/SearchEverywhere'
import * as IDEService from '../bindings/github.com/example/idea-editor/ideservice'
import type { Location } from '../bindings/github.com/example/idea-editor/models'
import { ProjectTree } from './components/ProjectTree'
import { EditorTabs } from './components/EditorTabs'
import { EditorPane } from './components/EditorPane'
import { GitPanel } from './components/GitPanel'
import { DebugPanel } from './components/DebugPanel'
import { QuickOpen } from './components/QuickOpen'
import { PromptDialog } from './components/PromptDialog'
import { CommandPalette } from './components/CommandPalette'
import { HistoryPanel } from './components/HistoryPanel'
import type { RestoredFile } from './components/HistoryPanel'
import { commitHistory, planHistory } from './lib/historyOps'
import type { HistoryFile } from './lib/historyOps'
import { ProblemsPanel } from './components/ProblemsPanel'
import { CodeActionMenu } from './components/CodeActionMenu'
import { useKeybindings } from './lib/actions'
import type { ActionDef } from './lib/actions'
import { ensureInitialized, normalizeStackLimits, storage, subscribeToStorageErrors } from './lib/storageService'
import type { StackLimits } from './lib/storageService'
import type { CodeAction, FileNode, WorkspaceEdit } from '../bindings/github.com/example/idea-editor/models'
import type { Problem } from './hooks/useIDE'
import type { EditorCursor } from './components/EditorPane'

type Panel = 'git' | 'problems' | 'terminal' | 'debug'

// F2 walks problems in the open file first (top to bottom), then the rest of
// the project grouped by file; one entry per line so a line that carries
// several diagnostics is not visited repeatedly.
function orderedProblemLines(problems: Problem[], activePath: string) {
  const sorted = [...problems].sort((a, b) => {
    if (a.path !== b.path) return a.path.localeCompare(b.path)
    if (a.line !== b.line) return a.line - b.line
    return a.severity - b.severity || a.column - b.column
  })
  const ordered = [
    ...sorted.filter(problem => problem.path === activePath),
    ...sorted.filter(problem => problem.path !== activePath),
  ]
  const seen = new Set<string>()
  const lines: { path: string; line: number }[] = []
  for (const problem of ordered) {
    const key = `${problem.path}:${problem.line}`
    if (seen.has(key)) continue
    seen.add(key)
    lines.push({ path: problem.path, line: problem.line })
  }
  return lines
}

// F2 has no previous jump yet: start from the caret. Forward goes to the first
// problem below it in the open file (then into other files), backward to the
// last one above it (falling back to the end of the list).
function problemStartIndex(
  lines: { path: string; line: number }[],
  activePath: string,
  caretLine: number,
  direction: 1 | -1,
): number {
  if (direction > 0) {
    const below = lines.findIndex(item => item.path === activePath && item.line > caretLine)
    if (below >= 0) return below
    const other = lines.findIndex(item => item.path !== activePath)
    return other >= 0 ? other : 0
  }
  let above = -1
  for (let index = 0; index < lines.length; index += 1) {
    if (lines[index].path === activePath && lines[index].line < caretLine) above = index
  }
  return above >= 0 ? above : lines.length - 1
}

// LSP positions count UTF-16 units, which is exactly a JS string index, so the
// identifier under the caret can be found on the buffer text itself. A word
// range (not an empty one) is what lets jdtls offer refactors as well as quick
// fixes: a position covering no AST node fails with "coveringNode is null".
function wordAround(content: string, line: number, character: number) {
  const lines = content.split(/\r\n|\n|\r/)
  const index = Math.min(Math.max(line, 0), Math.max(lines.length - 1, 0))
  const text = lines[index] ?? ''
  const isWord = (char: string) => /[\w$]/.test(char)
  let start = Math.min(Math.max(character, 0), text.length)
  let end = start
  while (start > 0 && isWord(text[start - 1] ?? '')) start -= 1
  while (end < text.length && isWord(text[end] ?? '')) end += 1
  return { line: index, start, end, word: text.slice(start, end) }
}

// Every file a workspace edit will touch, so the dirty ones can be saved before
// the server's ranges are applied to them.
function editFilePaths(edit: WorkspaceEdit | undefined | null): string[] {
  if (!edit) return []
  const uris = new Set<string>(Object.keys(edit.changes ?? {}))
  for (const change of edit.documentChanges ?? []) {
    for (const uri of [change.textDocument?.uri, change.uri, change.oldUri, change.newUri]) {
      if (uri) uris.add(uri)
    }
  }
  return [...uris].map(uri => {
    const withoutScheme = uri.startsWith('file://') ? uri.slice('file://'.length) : uri
    let path = withoutScheme
    try {
      path = decodeURIComponent(withoutScheme)
    } catch {
      // malformed escapes: keep the raw path
    }
    if (/^\/[A-Za-z]:/.test(path)) path = path.slice(1)
    return path.replace(/\//g, '\\')
  })
}

interface PromptState {
  title: string
  label: string
  initial: string
  resolve: (value: string | null) => void
}

export default function App() {
  const ide = useIDE()
  const [panel, setPanel] = useState<Panel>('git')
  const [showPanel, setShowPanel] = useState(true)
  // One popup serves the caret, the Problems rows and the palette: it holds
  // whatever the server returned for the range that opened it.
  const [codeActionMenu, setCodeActionMenu] = useState<{
    title: string
    path: string
    line: number
    actions: CodeAction[]
  } | null>(null)
  const codeActionBusy = useRef(false)
  // Optimize-imports-on-save is opt-in and remembered across sessions.
  const [organizeOnSave, setOrganizeOnSave] = useState(
    () => localStorage.getItem('idea-editor-organize-on-save') === '1',
  )
  // Format-on-save is opt-in too, and remembered across sessions.
  const [formatOnSave, setFormatOnSave] = useState(
    () => localStorage.getItem('idea-editor-format-on-save') === '1',
  )
  const [quickOpen, setQuickOpen] = useState(false)
  const [commandPalette, setCommandPalette] = useState(false)
  const [historyOpen, setHistoryOpen] = useState(false)
  const [promptState, setPromptState] = useState<PromptState | null>(null)
  const [reveal, setReveal] = useState<{
    path: string
    line: number
    column: number
    key: number
  } | null>(null)
  const [usages, setUsages] = useState<Location[] | null>(null)
  const [searchEverywhere, setSearchEverywhere] = useState(false)
  // Persistence failures used to be silent: the history just stopped growing.
  const [storageWarning, setStorageWarning] = useState<string | null>(null)

  useEffect(() => subscribeToStorageErrors(setStorageWarning), [])

  const ask = (title: string, label: string, initial: string) =>
    new Promise<string | null>(resolve => setPromptState({ title, label, initial, resolve }))

  const finishPrompt = (value: string | null) => {
    promptState?.resolve(value)
    setPromptState(null)
  }

  const { activeTab, updateContent } = ide
  // The open file's diagnostics feed the editor gutter; the status bar shows
  // project-wide error/warning totals and opens the Problems tool window.
  const activeDiagnostics = useMemo(
    () => ide.problems.filter(problem => problem.path === ide.activePath),
    [ide.problems, ide.activePath],
  )
  const problemCounts = useMemo(() => {
    let errors = 0
    let warnings = 0
    for (const problem of ide.problems) {
      if (problem.severity === 1) errors += 1
      else if (problem.severity === 2) warnings += 1
    }
    return { errors, warnings }
  }, [ide.problems])

  const newFileIn = async (dir: string) => {
    const name = await ask('New File', 'File name', '')
    if (name) await ide.createEntry(dir, name, false)
  }

  const newFolderIn = async (dir: string) => {
    const name = await ask('New Folder', 'Folder name', '')
    if (name) await ide.createEntry(dir, name, true)
  }

  const renameNode = async (node: FileNode) => {
    const name = await ask('Rename', 'New name', node.name)
    if (name) await ide.renameEntry(node.path, name)
  }

  const openPanel = (next: Panel) => {
    setPanel(next)
    setShowPanel(true)
  }

  // Caret position of the open buffer, reported by the editor for hover,
  // definition and problem navigation without re-rendering on every keypress.
  const caret = useRef<({ path: string } & EditorCursor) | null>(null)
  const handleCursorChange = (cursor: EditorCursor) => {
    caret.current = activeTab ? { path: activeTab.path, ...cursor } : null
  }

  // Jumps record where they came from so Alt+Left can walk back out of a
  // definition or a problem; a project switch drops the history.
  const backStack = useRef<{ path: string; line: number; character: number }[]>([])

  const rememberPosition = () => {
    const path = ide.activePath
    if (!path) return
    const cursor = caret.current
    const position =
      cursor && cursor.path === path
        ? { path, line: cursor.line, character: cursor.character }
        : { path, line: 0, character: 0 }
    const top = backStack.current[backStack.current.length - 1]
    if (top && top.path === position.path && top.line === position.line) return
    backStack.current.push(position)
    if (backStack.current.length > 50) backStack.current.shift()
  }

  const revealAt = (path: string, line: number, column = 0) => {
    void ide.openFile(path)
    setReveal({ path, line, column, key: Date.now() })
  }

  // F2 / Shift+F2 and every Problems row share one navigation cursor, so the
  // next keypress continues from wherever the user last landed. Switching
  // files by hand forgets it and starts from that file's first problem.
  const problemCursor = useRef<{ path: string; line: number } | null>(null)

  const openProblem = (path: string, line: number) => {
    problemCursor.current = { path, line }
    rememberPosition()
    revealAt(path, line)
  }

  const cycleProblem = (direction: 1 | -1) => {
    const lines = orderedProblemLines(ide.problems, ide.activePath)
    if (lines.length === 0) return
    const last = problemCursor.current
    const lastIndex = last
      ? lines.findIndex(item => item.path === last.path && item.line === last.line)
      : -1
    if (lastIndex >= 0) {
      const next = (lastIndex + direction + lines.length) % lines.length
      openProblem(lines[next].path, lines[next].line)
      return
    }
    // No jump yet in this file: continue from the caret instead of restarting.
    const caretLine = caret.current?.path === ide.activePath ? caret.current.line : -1
    const start = problemStartIndex(lines, ide.activePath, caretLine, direction)
    openProblem(lines[start].path, lines[start].line)
  }

  const goToDefinition = async (line: number, character: number) => {
    const path = ide.activePath
    if (!path) return
    if (ide.lsp?.phase !== 'ready') {
      ide.setStatus('Language server is not ready')
      return
    }
    try {
      const locations = await IDEService.Definition(path, line, character)
      const target = locations?.[0]
      if (!target) {
        ide.setStatus('No definition found')
        return
      }
      rememberPosition()
      revealAt(target.path, target.line, target.column)
    } catch (e) {
      ide.setError(`Definition failed: ${e instanceof Error ? e.message : String(e)}`)
    }
  }

  const navigateBack = () => {
    const target = backStack.current.pop()
    if (!target) return
    revealAt(target.path, target.line, target.character)
  }

  const findReferences = async (line: number, character: number) => {
    const path = ide.activePath
    if (!path) return
    if (ide.lsp?.phase !== 'ready') {
      ide.setStatus('Language server is not ready')
      return
    }
    try {
      const locations = await IDEService.References(path, line, character, true)
      if (!locations || locations.length === 0) {
        setUsages(null)
        ide.setStatus('No usages found')
        return
      }
      setUsages(locations)
    } catch (e) {
      ide.setError(`Find usages failed: ${e instanceof Error ? e.message : String(e)}`)
    }
  }

  // A jump into another file keeps the cursor; a manual tab switch resets it.
  useEffect(() => {
    const target = problemCursor.current
    if (target && target.path !== ide.activePath) problemCursor.current = null
  }, [ide.activePath])

  useEffect(() => {
    backStack.current = []
    setUsages(null)
    setSearchEverywhere(false)
  }, [ide.projectPath])

  // Initialize storage backend (IndexedDB with localStorage fallback)
  // and migrate existing localStorage data on first run.
  useEffect(() => {
    void ensureInitialized()
  }, [])




  // Every global command lives here: the palette lists them and the keyboard
  // listener matches their bindings, so shortcuts are not scattered around.
  interface UndoEdit {
    id: string        // unique change identifier
    path: string      // file path
    oldContent: string // content before the edit
    newContent: string // content after the edit (for reference)
    timestamp: number  // when it happened
    title: string      // description/title of the change
    actionKind: string // e.g. 'code-action', 'rename', 'edit'
  }

  // Multi-file change transaction: bundles related changes across files
  // that happen within a time window into a single undoable unit.
  interface ChangeTransaction {
    id: string        // unique transaction identifier
    timestamp: number // when the transaction started
    files: Array<{
      path: string    // file path
      oldContent: string // content before the edit
      newContent: string // content after the edit
      title: string    // description of the change in this file
    }>
    title: string // summary of the whole transaction
    actionKind: string // e.g. 'code-action', 'rename', 'edit'
  }

  // Stack limits have one source of truth: localStorage is the fast first paint,
  // IndexedDB is the authority adopted by the hydration effect below. Reading is
  // defensive, because a corrupt value used to throw straight out of render and
  // take the whole editor down.
  const [stackLimits, setStackLimits] = useState<StackLimits>(() => {
    try {
      const raw = localStorage.getItem('idea-editor-stack-limit-config')
      return normalizeStackLimits(raw ? JSON.parse(raw) : null)
    } catch {
      return normalizeStackLimits(null)
    }
  })
  const MAX_STACK_SIZE = stackLimits.maxStackSize

  // Change stack for granular undo/redo. Each entry is either an UndoEdit
  // (single-file change) or a ChangeTransaction (multi-file bundle).
  const [changeStack, setChangeStack] = useState<Array<UndoEdit | ChangeTransaction>>(() => {
    const persisted = localStorage.getItem('idea-editor-change-stack')
    if (persisted) {
      try {
        const parsed = JSON.parse(persisted)
        // Normalize old format to new transaction format, truncating to max size
        const entries = parsed.map((entry: any) => {
          if (entry.files) return entry as ChangeTransaction
          return {
            id: entry.id,
            path: entry.path,
            oldContent: entry.oldContent,
            newContent: entry.newContent,
            timestamp: entry.timestamp,
            title: entry.title,
            actionKind: entry.actionKind,
          } as UndoEdit
        })
        // Truncate to max size
        return entries.slice(-MAX_STACK_SIZE)
      } catch {
        // fall through to empty stack
      }
    }
    return []
  })

  // Redone edits stack - entries that were undone but can be redone
  // Supports both single UndoEdit and multi-file ChangeTransaction entries.
  const [undoneStack, setUndoneStack] = useState<Array<UndoEdit | ChangeTransaction>>(() => {
    const persisted = localStorage.getItem('idea-editor-undone-stack')
    if (persisted) {
      try {
        const parsed = JSON.parse(persisted)
        // Normalize old format to new transaction format, truncating to max size
        const entries = parsed.map((entry: any) => {
          if (entry.files) return entry as ChangeTransaction
          return {
            id: entry.id,
            path: entry.path,
            oldContent: entry.oldContent,
            newContent: entry.newContent,
            timestamp: entry.timestamp,
            title: entry.title,
            actionKind: entry.actionKind,
          } as UndoEdit
        })
        // Truncate to max size
        return entries.slice(-MAX_STACK_SIZE)
      } catch {
        // fall through to empty stack
      }
    }
    return []
  })

  // The change stacks are the undo history and the timeline's source of truth,
  // so every update is mirrored into the storage backend (IndexedDB, with a
  // localStorage fallback) rather than written stale from each call site. The
  // initial mount is skipped: state was hydrated from localStorage, and writing
  // it back would clobber history that only the IndexedDB store still has.
  const skipStackPersist = useRef({ change: true, undone: true })

  // Current stack values, readable from the async hydration below, plus the
  // values this session started with (identity comparison tells us whether the
  // user already changed anything while the store was loading).
  const stacksRef = useRef({ change: changeStack, undone: undoneStack })
  stacksRef.current = { change: changeStack, undone: undoneStack }
  const mountStacks = useRef({ change: changeStack, undone: undoneStack })

  // IndexedDB is the authority for history; localStorage is only the fast first
  // paint. Adopt the stored stacks once the backend is ready, so entries that
  // exist only in the store are actually undoable.
  useEffect(() => {
    let cancelled = false
    void (async () => {
      try {
        await ensureInitialized()
        const [applied, undone, limits] = await Promise.all([
          storage.getChangeStack(),
          storage.getUndoneStack(),
          storage.getStackConfig(),
        ])
        if (cancelled) return
        // The stored limits (IndexedDB, then localStorage) are what the stacks
        // were trimmed with; adopting them keeps trimming consistent.
        setStackLimits(limits)
        // First run: persist the defaults once. This used to run during render,
        // so it wrote to storage again on every re-render.
        if (!localStorage.getItem('idea-editor-stack-limit-config')) {
          void storage.setStackConfig(limits)
        }
        // Never clobber history produced during this session.
        if (stacksRef.current.change !== mountStacks.current.change) return
        if (stacksRef.current.undone !== mountStacks.current.undone) return
        if (applied.length === 0 && undone.length === 0) return
        setChangeStack(applied)
        setUndoneStack(undone)
      } catch {
        // Keep the localStorage-hydrated state.
      }
    })()
    return () => {
      cancelled = true
    }
  }, [])

  useEffect(() => {
    if (skipStackPersist.current.change) {
      skipStackPersist.current.change = false
      return
    }
    void storage.setChangeStack(changeStack)
  }, [changeStack])

  useEffect(() => {
    if (skipStackPersist.current.undone) {
      skipStackPersist.current.undone = false
      return
    }
    void storage.setUndoneStack(undoneStack)
  }, [undoneStack])

  // A restore rewrites files from the timeline, so record it as an ordinary
  // transaction: Ctrl+Z then undoes the restore itself, and the timeline shows
  // it like any other change.
  // Restoring is itself a change transaction: it carries the pre-image of every
  // file it wrote, so the timeline lists it and Ctrl+Z reverses all of it.
  const restoreTransaction = (files: RestoredFile[], title: string): ChangeTransaction => ({
    id: 'restore-' + Date.now().toString(36) + '-' + Math.random().toString(36).slice(2, 6),
    timestamp: Date.now(),
    files: files.map(file => ({
      path: file.path,
      oldContent: file.oldContent,
      newContent: file.newContent,
      title: file.path.split(/[\\/]/).pop() || file.path,
    })),
    actionKind: 'restore',
    title,
  })

  const recordRestore = (files: RestoredFile[]) => {
    if (files.length === 0) return
    const transaction = restoreTransaction(
      files,
      'Restored ' + files.length + ' file' + (files.length === 1 ? '' : 's') + ' from history',
    )
    setChangeStack(prev => [...prev, transaction].slice(-MAX_STACK_SIZE))
    setUndoneStack([])
  }

  /**
   * Revert-to-here: every change applied after a point is undone as one step.
   * The reverted entries move to the undone stack, and the restore that carried
   * them out is recorded as a single transaction, so one Ctrl+Z puts all of the
   * files back at their pre-revert content.
   */
  const rewindEntries = (ids: string[], files: RestoredFile[]) => {
    const idSet = new Set(ids)
    if (idSet.size === 0) return
    const moved = stacksRef.current.change.filter(item => idSet.has(item.id))
    const kept = stacksRef.current.change.filter(item => !idSet.has(item.id))
    // The undone stack is deliberately kept: those entries are what the rewind
    // just reverted, and they must stay redoable.
    const transaction =
      files.length > 0
        ? restoreTransaction(
            files,
            'Reverted ' + files.length + ' file' + (files.length === 1 ? '' : 's') + ' to an earlier point',
          )
        : null
    setChangeStack([...kept, ...(transaction ? [transaction] : [])].slice(-MAX_STACK_SIZE))
    setUndoneStack(prev => [...prev, ...moved].slice(-MAX_STACK_SIZE))
  }

  // Stack entries are either a single-file edit or a multi-file transaction;
  // these narrow the union instead of casting at each use site.
  const isTransaction = (entry: UndoEdit | ChangeTransaction): entry is ChangeTransaction =>
    Array.isArray((entry as ChangeTransaction).files)

  const historyFilesOf = (entry: UndoEdit | ChangeTransaction): HistoryFile[] =>
    isTransaction(entry)
      ? entry.files
      : [{ path: entry.path, oldContent: entry.oldContent, newContent: entry.newContent, title: entry.title }]

  /**
   * A save is the only point where an ordinary edit becomes durable, so it is
   * also the natural place to record one: the buffer before and after the save
   * is exactly the change. Consecutive saves of the same file within a short
   * window extend the newest entry instead of adding another one, so autosave
   * cannot bury restores under a stream of tiny edits.
   */
  const SAVE_EDIT_WINDOW_MS = 2 * 60 * 1000
  const recordSave = useCallback((saved: SaveDelta | null) => {
    if (!saved || saved.newContent === saved.oldContent) return
    const timestamp = Date.now()
    const name = saved.path.split(/[\\/]/).pop() || saved.path
    const entry: UndoEdit = {
      id: 'edit-' + timestamp.toString(36) + '-' + Math.random().toString(36).slice(2, 6),
      path: saved.path,
      oldContent: saved.oldContent,
      newContent: saved.newContent,
      timestamp,
      title: 'Saved ' + name,
      actionKind: 'edit',
    }
    setChangeStack(prev => {
      const last = prev[prev.length - 1]
      // Only the newest entry can absorb the save: an older one already has a
      // later change on top of it.
      const extendsLast =
        Boolean(last) &&
        !isTransaction(last) &&
        last.actionKind === 'edit' &&
        last.path === saved.path &&
        last.newContent === saved.oldContent &&
        timestamp - last.timestamp <= SAVE_EDIT_WINDOW_MS
      if (last && extendsLast) {
        return [...prev.slice(0, -1), { ...last, newContent: saved.newContent, timestamp }]
      }
      return [...prev, entry].slice(-MAX_STACK_SIZE)
    })
    setUndoneStack([])
  }, [MAX_STACK_SIZE])

  // Every save goes through here: the panel's timeline is built from the same
  // stack, so a save that is not recorded is invisible history.
  //
  // Save actions (format, optimize imports) rewrite the buffer, which moves the
  // caret. Autosave fires mid-typing, so it writes the file and stops there;
  // only an explicit Ctrl+S runs the actions.
  const saveActive = useCallback(
    async (options?: { confirmOverwrite?: boolean; runSaveActions?: boolean }) => {
      const saved = await ide.saveActive({ confirmOverwrite: options?.confirmOverwrite })
      recordSave(saved)
      if (options?.runSaveActions === false) return
      if (!saved || !saved.path.toLowerCase().endsWith('.java')) return
      // Optional save actions, in the order IDEA runs them: the formatter
      // first, so the import fix is not undone by reformatting again.
      if (formatOnSave) {
        try {
          await ide.applyWrittenFiles((await IDEService.FormatDocument(saved.path)) ?? [])
        } catch {
          // Best effort: the save itself already succeeded.
        }
      }
      if (organizeOnSave) {
        try {
          await ide.applyWrittenFiles((await IDEService.OrganizeImports(saved.path)) ?? [])
        } catch {
          // Best effort: the save itself already succeeded.
        }
      }
    },
    [ide, recordSave, organizeOnSave, formatOnSave],
  )

  // Auto-save changes every 30 seconds, recording each one in the timeline.
  // It never asks: a save conflict mid-typing would drop a modal on the user,
  // so autosave skips the write and leaves the reason in the status bar. It
  // also skips format/optimize imports, which would silently reflow the code
  // the user is typing in and move the caret.
  useEffect(() => {
    const interval = setInterval(() => {
      if (activeTab && ide.dirtyPaths.has(activeTab.path)) {
        void saveActive({ confirmOverwrite: false, runSaveActions: false })
      }
    }, 30000)
    return () => clearInterval(interval)
  }, [activeTab, ide.dirtyPaths, saveActive])

  /**
   * Move, or split, a timeline entry after the panel wrote files for it. A
   * partial apply must not move the whole entry: the files it did not write
   * still hold their old state, so they stay behind while only the written
   * ones change hands.
   */
  const replayEntry = (replay: { id: string; direction: 'undo' | 'redo'; paths: string[] }) => {
    const written = new Set(replay.paths)
    if (written.size === 0) return
    const source = replay.direction === 'undo' ? stacksRef.current.change : stacksRef.current.undone
    const entry = source.find(item => item.id === replay.id)
    if (!entry) return
    const files = historyFilesOf(entry)
    const applied = files.filter(file => written.has(file.path))
    const remaining = files.filter(file => !written.has(file.path))
    // A single-file entry either changed completely or not at all.
    if (applied.length === 0 || (remaining.length > 0 && !isTransaction(entry))) return
    const fileName = (file: HistoryFile) => file.title || file.path.split(/[\\/]/).pop() || file.path
    const partial: ChangeTransaction = {
      id: entry.id + '-part-' + Date.now().toString(36) + '-' + Math.random().toString(36).slice(2, 6),
      timestamp: Date.now(),
      files: applied.map(file => ({
        path: file.path,
        oldContent: file.oldContent,
        newContent: file.newContent,
        title: fileName(file),
      })),
      actionKind: entry.actionKind,
      title:
        (replay.direction === 'undo' ? 'Restored ' : 'Reapplied ') +
        (remaining.length === 0 ? entry.title : applied.map(fileName).join(', ')),
    }
    // The entry keeps only the files that were not written, so the timeline
    // never claims a revert that did not happen.
    const keepRest = (stack: Array<UndoEdit | ChangeTransaction>) =>
      remaining.length === 0
        ? stack.filter(item => item.id !== entry.id)
        : stack.map(item =>
            item.id === entry.id
              ? {
                  ...(item as ChangeTransaction),
                  files: remaining.map(file => ({
                    path: file.path,
                    oldContent: file.oldContent,
                    newContent: file.newContent,
                    title: fileName(file),
                  })),
                }
              : item,
          )
    const moved = remaining.length === 0 ? entry : partial
    const withMoved = (stack: Array<UndoEdit | ChangeTransaction>) => [...stack, moved].slice(-MAX_STACK_SIZE)
    if (replay.direction === 'undo') {
      setChangeStack(prev => keepRest(prev))
      setUndoneStack(prev => withMoved(prev))
    } else {
      setUndoneStack(prev => keepRest(prev))
      setChangeStack(prev => withMoved(prev))
    }
  }

  /**
   * Undo/redo one entry through the shared plan/commit engine. Every file is
   * snapshotted before the first write and the whole apply rolls back if a
   * write fails, so Ctrl+Z can never leave a half-restored workspace. There is
   * no confirmation dialog: the action is a single keystroke, and the apply is
   * itself undoable through the snapshots it writes.
   */
  const applyEntry = async (entry: UndoEdit | ChangeTransaction, direction: 'undo' | 'redo') => {
    const plan = await planHistory(historyFilesOf(entry), direction, {
      activePath: ide.activePath,
      activeContent: activeTab?.content ?? '',
    })
    const result = await commitHistory(plan)
    if (result.errors.length > 0) {
      window.alert('Could not apply this change: ' + result.errors.join(' | '))
      return
    }
    // Refresh every buffer the apply wrote, not only the active one: an open
    // tab left with its old content would write it back on the next save.
    ide.syncRestoredBuffers(result.restored)
    if (plan.missing.length > 0) {
      window.alert('Skipped files that no longer exist: ' + plan.missing.map(item => item.file.path).join(', '))
    }
    if (direction === 'undo') {
      setUndoneStack(prev => [...prev, entry].slice(-MAX_STACK_SIZE))
      setChangeStack(prev => prev.filter(item => item.id !== entry.id))
    } else {
      setChangeStack(prev => [...prev, entry].slice(-MAX_STACK_SIZE))
      setUndoneStack(prev => prev.filter(item => item.id !== entry.id))
    }
  }

  // Alt+Enter / Ctrl+Shift+Y: ask for the actions at the caret (or at a problem
  // row) and show them in the shared popup.
  const openCodeActions = async (target?: { path: string; line: number; column: number }) => {
    const path = target?.path ?? ide.activePath
    if (!path) return
    if (ide.lsp?.phase !== 'ready') {
      ide.setStatus('Language server is not ready')
      return
    }
    const tab = ide.tabs.find(item => item.path === path)
    const caretHere = caret.current?.path === path ? caret.current : null
    const line = target?.line ?? caretHere?.line ?? 0
    const column = target?.column ?? caretHere?.character ?? 0
    // A Problems row can point at a file that is not open (or not open yet),
    // and the word under that position is what makes the range meaningful.
    const text = tab ? tab.content : await IDEService.ReadFile(path).catch(() => '')
    // A selection is the range a refactor acts on — "extract method" has to know
    // what to extract — while without one the word at the caret is the closest
    // thing to a syntax node the server can work with. A Problems row brings its
    // own position, so the caret's selection never hijacks it.
    const hasSelection =
      !target &&
      caretHere !== null &&
      (caretHere.fromLine !== caretHere.toLine ||
        caretHere.fromCharacter !== caretHere.toCharacter)
    const span =
      caretHere && hasSelection
        ? {
            startLine: caretHere.fromLine,
            startColumn: caretHere.fromCharacter,
            endLine: caretHere.toLine,
            endColumn: caretHere.toCharacter,
            title: 'Actions for selection',
          }
        : (() => {
            const word = wordAround(text, line, column)
            return {
              startLine: word.line,
              startColumn: word.start,
              endLine: word.line,
              endColumn: word.end,
              title: word.word ? `Actions for ${word.word}` : `Actions at line ${line + 1}`,
            }
          })()
    if (codeActionBusy.current) return
    codeActionBusy.current = true
    try {
      const actions = await IDEService.SendCodeAction(
        path,
        span.startLine,
        span.startColumn,
        span.endLine,
        span.endColumn,
        1,
      )
      const available = (actions ?? []).filter(action => action.title)
      if (available.length === 0) {
        ide.setStatus('No code actions available here')
        return
      }
      setCodeActionMenu({
        title: span.title,
        path,
        line,
        actions: available,
      })
    } catch (e) {
      ide.setError(`Code actions failed: ${e instanceof Error ? e.message : String(e)}`)
    } finally {
      codeActionBusy.current = false
    }
  }

  // Applying an action may write several files. Dirty ones are saved first so
  // the server's ranges still describe the text, and the files it reports back
  // replace the buffers directly — that is what keeps a fixed file from being
  // saved back to its broken state.
  const runCodeAction = async (action: CodeAction, target: { path: string; line: number }) => {
    setCodeActionMenu(null)
    try {
      const saved = await ide.savePaths(editFilePaths(action.edit))
      for (const delta of saved) recordSave(delta)
      const written = (await IDEService.ApplyCodeAction(action)) ?? []
      await ide.applyWrittenFiles(written)
      // A Problems row does not open its file; land the caret where the action
      // was applied so the user can see the result.
      if (written.some(file => file.path === target.path)) revealAt(target.path, target.line)
      ide.setStatus(`Applied: ${action.title}`)
      ide.setError('')
    } catch (e) {
      ide.setError(`Code action failed: ${e instanceof Error ? e.message : String(e)}`)
    }
  }

  const optimizeImports = async () => {
    const path = ide.activePath
    if (!path) return
    if (ide.lsp?.phase !== 'ready') {
      ide.setStatus('Language server is not ready')
      return
    }
    try {
      const saved = await ide.savePaths([path])
      for (const delta of saved) recordSave(delta)
      const written = (await IDEService.OrganizeImports(path)) ?? []
      await ide.applyWrittenFiles(written)
      ide.setStatus(written.length > 0 ? 'Imports optimized' : 'Nothing to organize')
    } catch (e) {
      ide.setError(`Optimize imports failed: ${e instanceof Error ? e.message : String(e)}`)
    }
  }

  const renameSymbol = async () => {
    const tab = activeTab
    const cursor = caret.current
    if (!tab || cursor?.path !== tab.path) return
    const range = wordAround(tab.content, cursor.line, cursor.character)
    if (!range.word) {
      ide.setStatus('No symbol under the caret')
      return
    }
    // Ask the server first: it knows whether this position is renameable (a
    // comment or a package line is not) and what the current name is, so the
    // prompt starts from the same text the refactor will replace.
    let current = range.word
    try {
      const target = await IDEService.PrepareRename(tab.path, cursor.line, cursor.character)
      if (!target.allowed) {
        ide.setStatus('Nothing to rename at this position')
        return
      }
      if (target.placeholder) current = target.placeholder
    } catch {
      // A server without prepareRename still answers textDocument/rename.
    }
    const next = await ask('Rename Symbol', `New name for ${current}`, current)
    if (!next || next === current) return
    try {
      const written = (await IDEService.RenameSymbol(tab.path, cursor.line, cursor.character, next)) ?? []
      await ide.applyWrittenFiles(written)
      ide.setStatus(`Renamed ${current} to ${next}`)
    } catch (e) {
      ide.setError(`Rename failed: ${e instanceof Error ? e.message : String(e)}`)
    }
  }

  const formatDocument = async () => {
    const path = ide.activePath
    if (!path) return
    if (ide.lsp?.phase !== 'ready') {
      ide.setStatus('Language server is not ready')
      return
    }
    try {
      const saved = await ide.savePaths([path])
      for (const delta of saved) recordSave(delta)
      const written = (await IDEService.FormatDocument(path)) ?? []
      await ide.applyWrittenFiles(written)
      ide.setStatus(written.length > 0 ? 'Document formatted' : 'Already formatted')
    } catch (e) {
      ide.setError(`Format failed: ${e instanceof Error ? e.message : String(e)}`)
    }
  }

  const actions: ActionDef[] = [
    {
      id: 'navigation.quickOpen',
      title: 'Go to File…',
      category: 'Navigation',
      keybinding: 'Ctrl+P',
      run: () => setQuickOpen(prev => !prev),
    },
    {
      id: 'navigation.commands',
      title: 'Show All Commands',
      category: 'Navigation',
      keybinding: 'Ctrl+Shift+P',
      run: () => setCommandPalette(true),
    },
    {
      id: 'navigation.definition',
      title: 'Go to Definition',
      category: 'Navigation',
      keybinding: 'F12',
      when: () => Boolean(activeTab),
      run: () => {
        const cursor = caret.current
        if (!cursor || cursor.path !== ide.activePath) return
        void goToDefinition(cursor.line, cursor.character)
      },
    },
    {
      id: 'navigation.back',
      title: 'Navigate Back',
      category: 'Navigation',
      keybinding: 'Alt+Left',
      when: () => backStack.current.length > 0,
      run: () => navigateBack(),
    },
    {
      id: 'navigation.searchEverywhere',
      title: 'Search Everywhere',
      category: 'Navigation',
      keybinding: 'Ctrl+Shift+F',
      when: () => Boolean(ide.projectPath),
      run: () => setSearchEverywhere(true),
    },
    {
      id: 'navigation.usages',
      title: 'Find Usages',
      category: 'Navigation',
      keybinding: 'Alt+F7',
      when: () => Boolean(activeTab),
      run: () => {
        const cursor = caret.current
        if (!cursor || cursor.path !== ide.activePath) return
        void findReferences(cursor.line, cursor.character)
      },
    },
    {
      id: 'file.save',
      title: 'Save File',
      category: 'File',
      keybinding: 'Ctrl+S',
      when: () => Boolean(activeTab && ide.dirtyPaths.has(activeTab.path)),
      run: () => saveActive(),
    },
    {
      id: 'file.closeTab',
      title: 'Close Active Tab',
      category: 'File',
      keybinding: 'Ctrl+W',
      when: () => Boolean(activeTab),
      run: () => ide.closeTab(ide.activePath),
    },
    {
      id: 'file.localHistory',
      title: 'Show Local History',
      category: 'File',
      keybinding: 'Ctrl+Shift+H',
      when: () => Boolean(activeTab),
      run: () => setHistoryOpen(true),
    },
    {
      id: 'project.open',
      title: 'Open Project…',
      category: 'Project',
      keybinding: 'Ctrl+O',
      run: () => ide.openProjectDialog(),
    },
    {
      id: 'project.refreshTree',
      title: 'Refresh Project Tree',
      category: 'Project',
      when: () => Boolean(ide.projectPath),
      run: () => ide.refreshTree(),
    },
    {
      id: 'view.togglePanel',
      title: 'Toggle Right Tool Window',
      category: 'View',
      keybinding: 'Ctrl+B',
      run: () => setShowPanel(prev => !prev),
    },
    {
      id: 'view.git',
      title: 'Show Git Tool Window',
      category: 'View',
      keybinding: 'Ctrl+Shift+G',
      run: () => openPanel('git'),
    },
    { id: 'view.debug', title: 'Show Debug Tool Window', category: 'View', run: () => openPanel('debug') },
    {
      id: 'view.terminal',
      title: 'Show Terminal Tool Window',
      category: 'View',
      run: () => openPanel('terminal'),
    },
    {
      id: 'problems.next',
      title: 'Go to Next Problem',
      category: 'Problems',
      keybinding: 'F2',
      when: () => ide.problems.length > 0,
      run: () => cycleProblem(1),
    },
    {
      id: 'problems.previous',
      title: 'Go to Previous Problem',
      category: 'Problems',
      keybinding: 'Shift+F2',
      when: () => ide.problems.length > 0,
      run: () => cycleProblem(-1),
    },
    {
      id: 'git.refresh',
      title: 'Refresh Git Status',
      category: 'Git',
      when: () => Boolean(ide.projectPath),
      run: () => ide.refreshGit(),
    },
    {
      id: 'edit.undo',
      title: 'Undo',
      category: 'Edit',
      keybinding: 'Ctrl+Z',
      when: () => Boolean(activeTab && changeStack.length > 0),
      run: () => {
        const last = changeStack[changeStack.length - 1]
        if (last) void applyEntry(last, 'undo')
      },
    },
    {
      id: 'edit.redo',
      title: 'Redo',
      category: 'Edit',
      keybinding: 'Ctrl+Shift+Z',
      when: () => Boolean(activeTab && undoneStack.length > 0),
      run: () => {
        const last = undoneStack[undoneStack.length - 1]
        if (last) void applyEntry(last, 'redo')
      },
    },
    {
      id: 'edit.undo.selective',
      title: 'Undo a Change…',
      category: 'Edit',
      keybinding: 'Ctrl+Alt+Z',
      when: () => Boolean(activeTab && changeStack.length > 0),
      // Selective undo is the timeline: no prompt, no index arithmetic.
      run: () => setHistoryOpen(true),
    },
    {
      id: 'edit.redo.selective',
      title: 'Redo a Change…',
      category: 'Edit',
      keybinding: 'Ctrl+Alt+Shift+Z',
      when: () => Boolean(activeTab && undoneStack.length > 0),
      run: () => setHistoryOpen(true),
    },
    {
      id: 'problems.code-actions',
      title: 'Show Code Actions',
      category: 'Problems',
      keybinding: 'Ctrl+Shift+Y',
      // Any position can offer actions, not only a line with a diagnostic:
      // generate, surround, extract and refactors need no error to exist.
      when: () => Boolean(activeTab),
      run: () => void openCodeActions(),
    },
    {
      id: 'problems.code-actions.alt',
      title: 'Show Code Actions (Alt+Enter)',
      category: 'Problems',
      keybinding: 'Alt+Enter',
      when: () => Boolean(activeTab),
      run: () => void openCodeActions(),
    },
    {
      id: 'refactor.rename',
      title: 'Rename Symbol…',
      category: 'Refactor',
      keybinding: 'Shift+F6',
      when: () => Boolean(activeTab) && ide.lsp?.phase === 'ready',
      run: () => void renameSymbol(),
    },
    {
      id: 'source.organizeImports',
      title: 'Optimize Imports',
      category: 'Source',
      keybinding: 'Ctrl+Alt+O',
      when: () => Boolean(activeTab) && ide.lsp?.phase === 'ready',
      run: () => void optimizeImports(),
    },
    {
      id: 'source.formatDocument',
      title: 'Format Document',
      category: 'Source',
      keybinding: 'Ctrl+Alt+L',
      when: () => Boolean(activeTab) && ide.lsp?.phase === 'ready',
      run: () => void formatDocument(),
    },
    {
      id: 'source.formatOnSave',
      title: formatOnSave ? 'Disable Format on Save' : 'Enable Format on Save',
      category: 'Source',
      when: () => Boolean(activeTab),
      run: () => {
        const next = !formatOnSave
        setFormatOnSave(next)
        try {
          localStorage.setItem('idea-editor-format-on-save', next ? '1' : '0')
        } catch {
          // storage unavailable: the toggle still applies to this session
        }
        ide.setStatus(next ? 'Format on save: on' : 'Format on save: off')
      },
    },
    {
      id: 'source.organizeOnSave',
      title: organizeOnSave ? 'Disable Optimize Imports on Save' : 'Enable Optimize Imports on Save',
      category: 'Source',
      when: () => Boolean(activeTab),
      run: () => {
        const next = !organizeOnSave
        setOrganizeOnSave(next)
        try {
          localStorage.setItem('idea-editor-organize-on-save', next ? '1' : '0')
        } catch {
          // storage unavailable: the toggle still applies to this session
        }
        ide.setStatus(next ? 'Optimize imports on save: on' : 'Optimize imports on save: off')
      },
    },
    {
      id: 'git.commit',
      title: 'Commit Staged Changes',
      category: 'Git',
      when: () => ide.commitMessage.trim() !== '' && ide.gitFiles.some(f => f.staged),
      run: () => ide.commit(),
    },
    {
      id: 'lsp.start',
      title: 'Start Language Server',
      category: 'LSP',
      when: () => Boolean(ide.projectPath),
      run: () => ide.startLSP(),
    },
    { id: 'lsp.stop', title: 'Stop Language Server', category: 'LSP', run: () => ide.stopLSP() },
  ]

  // Overlays own the keyboard while they are open.
  useKeybindings(
    actions,
    commandPalette ||
      promptState !== null ||
      usages !== null ||
      searchEverywhere ||
      historyOpen ||
      codeActionMenu !== null,
  )

  return (
    <div className="ide">
      <div className="titlebar">
        <div className="appname">idea-editor</div>
        <div className="titlebar-actions">
          <button onClick={() => void ide.openProjectDialog()}>Open…</button>
          <button onClick={() => openPanel('git')}>Git</button>
          <button onClick={() => openPanel('debug')}>Debug</button>
          <button onClick={() => openPanel('terminal')}>Terminal</button>
          <button onClick={() => setShowPanel(prev => !prev)}>
            {showPanel ? 'Hide Panel' : 'Show Panel'}
          </button>
          <span className="status-msg" title={ide.projectPath}>
            {ide.projectPath || 'No project'}
          </span>
        </div>
      </div>

      <div className="main">
        <div className="sidebar">
          <div className="panel-title">Project</div>
          <div className="tree">
            <ProjectTree
              tree={ide.tree}
              rootPath={ide.projectPath}
              activePath={ide.activePath}
              dirtyPaths={ide.dirtyPaths}
              onOpenFile={path => void ide.openFile(path)}
              onNewFile={dir => void newFileIn(dir)}
              onNewFolder={dir => void newFolderIn(dir)}
              onRename={node => void renameNode(node)}
              onDelete={node => void ide.deleteEntry(node.path)}
              onRefresh={ide.refreshTree}
            />
          </div>
          {ide.recentProjects.length > 0 && (
            <div className="recent-projects">
              <div className="section-title">Recent Projects</div>
              <div className="recent-projects-container">
                {ide.recentProjects.map(path => (
                  <div
                    key={path}
                    className={`recent-project${path === ide.projectPath ? ' active' : ''}`}
                    title={path}
                    onClick={() => ide.openProject(path)}
                  >
                    {path}
                  </div>
                ))}
              </div>
            </div>
          )}
        </div>

        <div className="editor-area">
          <EditorTabs
            tabs={ide.tabs}
            activePath={ide.activePath}
            dirtyPaths={ide.dirtyPaths}
            onSelect={path => void ide.openFile(path)}
            onClose={ide.closeTab}
            onSave={() => void saveActive()}
          />
          {activeTab ? (
            <EditorPane
              key={activeTab.path}
              path={activeTab.path}
              value={activeTab.content}
              onChange={value => updateContent(activeTab.path, value)}
              revealLine={reveal && reveal.path === activeTab.path ? reveal.line : undefined}
              revealColumn={reveal && reveal.path === activeTab.path ? reveal.column : undefined}
              revealKey={reveal && reveal.path === activeTab.path ? reveal.key : undefined}
              diagnostics={activeDiagnostics}
              hoverEnabled={ide.lsp?.phase === 'ready'}
              completionEnabled={ide.lsp?.phase === 'ready'}
              onCursorChange={handleCursorChange}
              onDefinition={(line, character) => void goToDefinition(line, character)}
            />
          ) : (
            <div className="empty-editor">
              {ide.projectPath ? 'Open a file from the Project tree' : 'Open a project to start'}
            </div>
          )}
        </div>

        {showPanel && (
          <div className="rightpanel">
            <div className="panel-tabs">
              {([
                ['git', 'Git'],
                ['problems', 'Problems'],
                ['debug', 'Debug'],
                ['terminal', 'Terminal'],
              ] as [Panel, string][]).map(([name, label]) => (
                <button
                  key={name}
                  className={panel === name ? 'active' : ''}
                  onClick={() => setPanel(name)}
                >
                  {name === 'problems' && ide.problems.length > 0
                    ? `${label} (${ide.problems.length})`
                    : label}
                </button>
              ))}
            </div>
            {panel === 'git' && (
              <GitPanel
                repo={ide.projectPath}
                isRepo={ide.gitIsRepo}
                branch={ide.gitBranch}
                files={ide.gitFiles}
                commitMessage={ide.commitMessage}
                onCommitMessageChange={ide.setCommitMessage}
                onRefresh={ide.refreshGit}
                onStage={paths => void ide.stagePaths(paths)}
                onUnstage={paths => void ide.unstagePaths(paths)}
                onCommit={() => void ide.commit()}
                onClose={() => setShowPanel(false)}
              />
            )}
            {panel === 'problems' && (
              <ProblemsPanel
                problems={ide.problems}
                activePath={ide.activePath}
                onOpen={openProblem}
                onCodeActions={problem =>
                  void openCodeActions({
                    path: problem.path,
                    line: problem.line,
                    column: problem.column,
                  })
                }
              />
            )}
            {panel === 'debug' && <DebugPanel projectPath={ide.projectPath} />}
            {panel === 'terminal' && (
              <div className="terminal-panel">
                <p className="panel-hint">Terminal panel — not wired to a shell yet.</p>
              </div>
            )}
          </div>
        )}

        {historyOpen && activeTab && (
          <HistoryPanel
            path={activeTab.path}
            currentContent={activeTab.content}
            dirty={ide.dirtyPaths.has(activeTab.path)}
            onRestored={(_content, restored, options) => {
              // The panel already wrote the files; the matching buffers follow
              // so the editor never shows — or saves — pre-restore content.
              if (restored && restored.length > 0) ide.syncRestoredBuffers(restored)
              if (options?.replay) {
                // The panel already wrote the files; only the stacks move.
                replayEntry(options.replay)
                return
              }
              if (options?.rewind) {
                rewindEntries(options.rewind.ids, restored ?? [])
                return
              }
              if (restored) recordRestore(restored)
            }}
            onClose={() => setHistoryOpen(false)}
          />
        )}

        {searchEverywhere && (
          <SearchEverywhere
            projectPath={ide.projectPath}
            files={ide.files}
            indexing={ide.indexing}
            lspReady={ide.lsp?.phase === 'ready'}
            onPick={(target: SearchTarget) => {
              setSearchEverywhere(false)
              // Files open by relative path; symbols and text hits carry a
              // location. Both already use 0-based editor coordinates.
              if (target.kind === 'file') {
                void ide.openRelative(target.path)
                return
              }
              rememberPosition()
              revealAt(target.path, target.line ?? 0, target.column ?? 0)
            }}
            onClose={() => setSearchEverywhere(false)}
          />
        )}

        {usages && (
          <UsagesDialog
            usages={usages}
            projectPath={ide.projectPath}
            onOpen={usage => {
              rememberPosition()
              revealAt(usage.path, usage.line, usage.column)
              setUsages(null)
            }}
            onClose={() => setUsages(null)}
          />
        )}

        {codeActionMenu && (
          <CodeActionMenu
            title={codeActionMenu.title}
            actions={codeActionMenu.actions}
            onPick={action =>
              void runCodeAction(action, { path: codeActionMenu.path, line: codeActionMenu.line })
            }
            onClose={() => setCodeActionMenu(null)}
          />
        )}

        {quickOpen && (
          <QuickOpen
            files={ide.files}
            indexing={ide.indexing}
            truncated={ide.indexTruncated}
            onPick={relativePath => {
              setQuickOpen(false)
              void ide.openRelative(relativePath)
            }}
            onClose={() => setQuickOpen(false)}
          />
        )}

        {commandPalette && (
          <CommandPalette
            actions={actions}
            onRun={action => {
              setCommandPalette(false)
              void action.run()
            }}
            onClose={() => setCommandPalette(false)}
          />
        )}

        {promptState && (
          <PromptDialog
            title={promptState.title}
            label={promptState.label}
            initial={promptState.initial}
            onSubmit={value => finishPrompt(value)}
            onCancel={() => finishPrompt(null)}
          />
        )}
      </div>

      <div className="statusbar">
        <span className={ide.error ? 'panel-error' : 'status-ok'}>
          {ide.error || ide.status || 'Ready'}
        </span>
        {storageWarning && (
          <span className="panel-error" title={storageWarning}>
            History storage: {storageWarning}
          </span>
        )}
        <span className="statusbar-right">
          <button
            className={`status-problems${problemCounts.errors + problemCounts.warnings > 0 ? ' has-problems' : ''}`}
            title="Show Problems — click to go to the next one"
            onClick={() => {
              const alreadyOpen = panel === 'problems' && showPanel
              openPanel('problems')
              if (!alreadyOpen) problemCursor.current = null
              cycleProblem(1)
            }}
          >
            {problemCounts.errors} {problemCounts.errors === 1 ? 'error' : 'errors'},{' '}
            {problemCounts.warnings} {problemCounts.warnings === 1 ? 'warning' : 'warnings'}
          </button>
          {ide.progress && (
            <span className="lsp-progress" title={ide.progress}>
              {ide.progress}
            </span>
          )}
          {ide.lsp?.provisioning && <span className="lsp-hint">preparing Java toolchain…</span>}
          {!ide.lsp?.provisioning && ide.lsp?.hint && (
            <span className="lsp-hint" title={ide.lsp.hint}>
              {ide.lsp.hint}
            </span>
          )}
          {!ide.lsp?.provisioning && ide.lsp?.action === 'download' && (
            <button onClick={() => void ide.prepareLSP()} title={ide.lsp.hint}>
              Download JDK + jdtls
            </button>
          )}
          <span
            className="lsp-state"
            title={[ide.lsp?.message, ide.lsp?.javaPath, ide.lsp?.workspace]
              .filter(Boolean)
              .join('\n')}
          >
            LSP: {ide.lsp?.phase ?? (ide.lsp?.running ? 'ready' : 'stopped')}
          </span>
          <button onClick={() => void ide.startLSP()} disabled={!ide.projectPath}>
            Start
          </button>
          <button onClick={() => void ide.stopLSP()}>Stop</button>
        </span>
      </div>
    </div>
  )
}