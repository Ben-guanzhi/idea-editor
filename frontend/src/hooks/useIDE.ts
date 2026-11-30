import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Events } from '@wailsio/runtime'
import * as IDEService from '../../bindings/github.com/example/idea-editor/ideservice'
import type {
  FileNode,
  GitFileChange,
  LSPStatus,
  WrittenFile,
} from '../../bindings/github.com/example/idea-editor/models'

export interface EditorTab {
  path: string
  name: string
  content: string
  savedContent: string
}

interface RawDiagnostic {
  message?: string
  severity?: number
  line?: number
  column?: number
}

interface DiagnosticsPayload {
  uri?: string
  version?: number
  items?: RawDiagnostic[] | null
}

/** Progress message from the language server (Maven import, indexing). */
interface LSPProgress {
  title?: string
  message?: string
  percentage?: number
}

// Full-document sync is debounced so typing does not flood JSON-RPC.
const DOC_SYNC_DELAY_MS = 250

/** One diagnostic row shown in the Problems tool window. */
export interface Problem {
  uri: string
  path: string
  message: string
  severity: number
  line: number
  column: number
}

// LSP reports file:// URIs; the rest of the app works with filesystem paths.
function uriToPath(uri: string): string {
  let path = uri
  if (path.startsWith('file://')) path = path.slice('file://'.length)
  try {
    path = decodeURIComponent(path)
  } catch {
    // malformed escapes: keep the raw URI path
  }
  if (/^\/[A-Za-z]:/.test(path)) path = path.slice(1)
  return path.replace(/\//g, '\\')
}

const RECENT_KEY = 'recentProjects'
const LAST_PROJECT_KEY = 'lastProject'

function describe(error: unknown): string {
  if (error instanceof Error) return error.message
  return String(error)
}

function fileName(path: string): string {
  const parts = path.split(/[\\/]/)
  return parts[parts.length - 1] || path
}

function readRecent(): string[] {
  try {
    const raw = window.localStorage.getItem(RECENT_KEY)
    const parsed: unknown = raw ? JSON.parse(raw) : []
    if (!Array.isArray(parsed)) return []
    return parsed.filter((item): item is string => typeof item === 'string' && item !== '')
  } catch {
    return []
  }
}

function isUnder(path: string, parent: string): boolean {
  return path === parent || path.startsWith(parent + '/') || path.startsWith(parent + '\\')
}

function rebase(path: string, from: string, to: string): string {
  return path === from ? to : to + path.slice(from.length)
}

function readLastProject(): string {
  try {
    return window.localStorage.getItem(LAST_PROJECT_KEY) || ''
  } catch {
    return ''
  }
}

/**
 * Single source of truth for the editor shell: project, file tree, open tabs,
 * git status and the LSP lifecycle. All filesystem/git/process work stays in Go.
 */
/** What one save actually wrote, so the timeline can record it as a change. */
export interface SaveDelta {
  path: string
  oldContent: string
  newContent: string
}

export function useIDE() {
  const [projectPath, setProjectPath] = useState<string>('')
  const [recentProjects, setRecentProjects] = useState<string[]>(readRecent)
  const [tree, setTree] = useState<FileNode | null>(null)
  const [tabs, setTabs] = useState<EditorTab[]>([])
  const [activePath, setActivePath] = useState<string>('')
  const [status, setStatus] = useState<string>('')
  const [error, setError] = useState<string>('')
  const [gitFiles, setGitFiles] = useState<GitFileChange[]>([])
  const [gitBranch, setGitBranch] = useState('')
  const [gitIsRepo, setGitIsRepo] = useState(false)
  const [commitMessage, setCommitMessage] = useState<string>('')
  const [lsp, setLsp] = useState<LSPStatus | null>(null)
  const [progress, setProgress] = useState('')
  const [diagnostics, setDiagnostics] = useState<
    Record<string, { uri: string; items: RawDiagnostic[]; version: number }>
  >({})
  const [files, setFiles] = useState<string[]>([])
  const [indexing, setIndexing] = useState(false)
  const [indexTruncated, setIndexTruncated] = useState(false)

  // Open buffers as the language server sees them. Go owns the versions; the
  // frontend only reports open/edit/save/close. Each call is a no-op before the
  // session exists, so nothing here needs a phase check.
  const tabsRef = useRef<EditorTab[]>([])
  tabsRef.current = tabs
  const docTimers = useRef(new Map<string, ReturnType<typeof setTimeout>>())
  // One save at a time per file. Autosave and Ctrl+S can arrive during the same
  // write; a second save started then would compare the disk (already holding
  // the first save) against a stale expectation and report its own write as an
  // external conflict.
  const saveTurns = useRef(new Map<string, Promise<SaveDelta | null>>())

  const flushDocument = useCallback((path: string, content: string) => {
    const pending = docTimers.current.get(path)
    if (pending !== undefined) {
      clearTimeout(pending)
      docTimers.current.delete(path)
    }
    void IDEService.DocumentChanged(path, content).catch(() => {})
  }, [])

  const closeDocument = useCallback((path: string) => {
    const pending = docTimers.current.get(path)
    if (pending !== undefined) {
      clearTimeout(pending)
      docTimers.current.delete(path)
    }
    void IDEService.DocumentClosed(path).catch(() => {})
  }, [])

  // Diagnostics for a closed or deleted file would keep pointing at code the
  // user can no longer see, so they leave together with the buffer.
  const clearDiagnostics = useCallback((target: string, includeChildren = false) => {
    setDiagnostics(prev => {
      let changed = false
      const next: Record<string, { uri: string; items: RawDiagnostic[]; version: number }> = {}
      for (const [uri, entry] of Object.entries(prev)) {
        const path = uriToPath(uri)
        if (includeChildren ? isUnder(path, target) : path === target) {
          changed = true
          continue
        }
        next[uri] = entry
      }
      return changed ? next : prev
    })
  }, [])

  const refreshTree = useCallback(async (root: string) => {
    if (!root) {
      setTree(null)
      return
    }
    try {
      setTree(await IDEService.ReadDirTree(root, 6))
    } catch (e) {
      setTree(null)
      setError(`Cannot read ${root}: ${describe(e)}`)
    }
  }, [])

  const refreshGit = useCallback(async (root: string) => {
    if (!root) {
      setGitIsRepo(false)
      setGitBranch('')
      setGitFiles([])
      return
    }
    try {
      const isRepo = await IDEService.GitIsRepo(root)
      setGitIsRepo(isRepo)
      if (!isRepo) {
        setGitBranch('')
        setGitFiles([])
        return
      }
      const status = await IDEService.GitStatusDetailed(root)
      setGitBranch(status.branch)
      setGitFiles(status.changes ?? [])
    } catch (e) {
      setGitFiles([])
      setError(`Git error: ${describe(e)}`)
    }
  }, [])

  const openProject = useCallback(
    (path: string) => {
      const next = path.trim()
      if (!next) return
      const dirty = tabs.filter(t => t.content !== t.savedContent)
      if (
        dirty.length > 0 &&
        !window.confirm(
          `Switching projects discards unsaved changes in ${dirty.map(t => t.name).join(', ')}.\n\nContinue?`,
        )
      ) {
        return
      }
      for (const tab of tabs) closeDocument(tab.path)
      docTimers.current.forEach(timer => clearTimeout(timer))
      docTimers.current.clear()
      setProjectPath(next)
      setTabs([])
      setActivePath('')
      setDiagnostics({})
      setError('')
      setStatus('')
      setRecentProjects(prev => {
        const updated = [next, ...prev.filter(p => p !== next)].slice(0, 5)
        try {
          window.localStorage.setItem(RECENT_KEY, JSON.stringify(updated))
          window.localStorage.setItem(LAST_PROJECT_KEY, next)
        } catch {
          // localStorage unavailable: keep in-memory state only
        }
        return updated
      })
    },
    [tabs, closeDocument],
  )

  const openProjectDialog = useCallback(async () => {
    try {
      const picked = await IDEService.OpenProjectDialog()
      if (picked) openProject(picked)
      return picked || ''
    } catch (e) {
      setError(`Open project failed: ${describe(e)}`)
      return ''
    }
  }, [openProject])

  const indexRootRef = useRef('')

  // Build the Quick Open index; Go rebuilds it only when it was invalidated
  // (new file, delete, rename).
  const reloadIndex = useCallback(async (root: string) => {
    indexRootRef.current = root
    if (!root) {
      setFiles([])
      setIndexTruncated(false)
      return
    }
    setIndexing(true)
    try {
      const index = await IDEService.BuildFileIndex(root)
      if (indexRootRef.current !== root) return
      setFiles(index.files ?? [])
      setIndexTruncated(index.truncated)
    } catch (e) {
      if (indexRootRef.current === root) setError(`File index failed: ${describe(e)}`)
    } finally {
      if (indexRootRef.current === root) setIndexing(false)
    }
  }, [])

  useEffect(() => {
    void reloadIndex(projectPath)
  }, [projectPath, reloadIndex])

  const openFile = useCallback(
    async (path: string) => {
      setActivePath(path)
      if (tabs.some(t => t.path === path)) return
      try {
        const content = await IDEService.ReadFile(path)
        setTabs(prev =>
          prev.some(t => t.path === path)
            ? prev
            : [...prev, { path, name: fileName(path), content, savedContent: content }],
        )
        void IDEService.DocumentOpened(path, content).catch(() => {})
        setError('')
      } catch (e) {
        setActivePath('')
        setError(`Cannot open ${fileName(path)}: ${describe(e)}`)
      }
    },
    [tabs],
  )

  const openRelative = useCallback(
    async (relativePath: string) => {
      if (!projectPath) return
      const root = projectPath.replace(/[\\/]+$/, '')
      await openFile(`${root}/${relativePath}`)
    },
    [projectPath, openFile],
  )

  const updateContent = useCallback((path: string, content: string) => {
    setTabs(prev => prev.map(t => (t.path === path ? { ...t, content } : t)))
    const pending = docTimers.current.get(path)
    if (pending !== undefined) clearTimeout(pending)
    docTimers.current.set(
      path,
      setTimeout(() => {
        docTimers.current.delete(path)
        void IDEService.DocumentChanged(path, content).catch(() => {})
      }, DOC_SYNC_DELAY_MS),
    )
  }, [])

  // A buffer is clean up to the text that actually reached the disk. The ref is
  // updated in the same tick because the next save of the same file reads its
  // expectation from there before React has re-rendered.
  const clearSaved = useCallback((path: string, content: string) => {
    tabsRef.current = tabsRef.current.map(t =>
      t.path === path ? { ...t, savedContent: content } : t,
    )
    setTabs(prev => prev.map(t => (t.path === path ? { ...t, savedContent: content } : t)))
  }, [])

  // The one save path: buffer to disk, buffer marked clean, the server told the
  // same text. Callers add their own status message and refreshes.
  //
  // Go refuses the write when the file changed on disk since it was opened (a
  // formatter, a build, a checkout, another editor), and null means nothing was
  // written. The replaced version stays in Local History, so forcing the write
  // is still undoable.
  //
  // Only an explicit save may ask, because the question is a modal: autosave
  // runs while the user is typing, so a conflict there is skipped and reported
  // in the status bar instead.
  const persistTab = useCallback(
    async (tab: EditorTab, confirmOverwrite = true): Promise<SaveDelta | null> => {
      const path = tab.path
      const previous = saveTurns.current.get(path) ?? Promise.resolve(null)
      const turn = previous.catch(() => null).then(() => write())
      saveTurns.current.set(path, turn)
      try {
        return await turn
      } finally {
        if (saveTurns.current.get(path) === turn) saveTurns.current.delete(path)
      }

      // The buffer is read when the turn starts, not when the save was asked
      // for: text and on-disk expectation must describe the file as it is at
      // the write, and a queued save must not write text that is already newer.
      async function write(): Promise<SaveDelta | null> {
        const current = tabsRef.current.find(t => t.path === path)
        if (!current) return null
        const content = current.content
        const expected = current.savedContent
        const wrote = await IDEService.SaveFile(path, content, expected)
        if (!wrote) {
          if (!confirmOverwrite) {
            setStatus(`Auto-save skipped: ${current.name} changed on disk`)
            return null
          }
          const overwrite = window.confirm(
            `${current.name} changed on disk since it was opened.\n\nOverwrite those changes with the buffer? (The replaced version stays in Local History.)`,
          )
          if (!overwrite) return null
          await IDEService.WriteFile(path, content)
        }
        // Clean up to the text that reached the disk, and only that text: what
        // was typed while the write was in flight is still unsaved, so the ●
        // stays and the next save carries it.
        clearSaved(path, content)
        // Flush the debounced edit first so the save describes the same text.
        flushDocument(path, content)
        void IDEService.DocumentSaved(path, content).catch(() => {})
        return { path, oldContent: expected, newContent: content }
      }
    },
    [flushDocument, clearSaved],
  )

  const saveActive = useCallback(
    async (options?: { confirmOverwrite?: boolean }): Promise<SaveDelta | null> => {
      const confirmOverwrite = options?.confirmOverwrite ?? true
      const tab = tabs.find(t => t.path === activePath)
      if (!tab || tab.content === tab.savedContent) return null
      try {
        const delta = await persistTab(tab, confirmOverwrite)
        if (!delta) {
          // Autosave already said why it skipped; only an asked save reports a
          // cancellation.
          if (confirmOverwrite) setStatus(`Save cancelled: ${tab.name} changed on disk`)
          return null
        }
        setStatus(`Saved ${tab.name}`)
        setError('')
        await refreshGit(projectPath)
        return delta
      } catch (e) {
        setError(`Save failed: ${describe(e)}`)
        return null
      }
    },
    [tabs, activePath, projectPath, refreshGit, persistTab],
  )

  // Applying history rewrites files from Go. Every apply path reports the files
  // it actually wrote, so refresh all matching buffers, not just the active
  // one: a buffer left behind would put its stale content back on the next
  // save and silently undo the restore. A buffer holding unsaved edits is the
  // user's own work, so it is only replaced after they agree.
  const syncRestoredBuffers = useCallback(
    (files: Array<{ path: string; newContent: string }>) => {
      if (files.length === 0) return
      const restored = new Map(files.map(file => [file.path, file.newContent]))
      const kept = new Set<string>()
      let updated = 0
      for (const tab of tabs) {
        const content = restored.get(tab.path)
        if (content === undefined || content === tab.content) continue
        if (tab.content !== tab.savedContent) {
          const replace = window.confirm(
            `${tab.name} has unsaved edits that the restored version would replace.\n\nReplace them?`,
          )
          if (!replace) {
            // Keep the user's edits; the file stays dirty, so saving it is an
            // explicit choice rather than a silent rollback.
            kept.add(tab.path)
            continue
          }
        }
        updated += 1
      }
      if (updated === 0) return
      setTabs(prev =>
        prev.map(tab => {
          const content = restored.get(tab.path)
          if (content === undefined || kept.has(tab.path) || content === tab.content) return tab
          return { ...tab, content, savedContent: content }
        }),
      )
      setStatus(`Restored ${updated} open file${updated === 1 ? '' : 's'} from history`)
      setError('')
      void refreshGit(projectPath)
    },
    [tabs, projectPath, refreshGit],
  )

  // A code action writes files from Go. Re-read the buffers it touched so the
  // editor never shows text that is no longer on disk — re-saving stale content
  // would silently undo the fix. A buffer with unsaved edits is left alone.
  const reloadFromDisk = useCallback(
    async (paths: string[]) => {
      const fresh = new Map<string, string>()
      for (const path of paths) {
        const tab = tabsRef.current.find(t => t.path === path)
        if (!tab || tab.content !== tab.savedContent) continue
        try {
          fresh.set(path, await IDEService.ReadFile(path))
        } catch {
          // Unreadable file: leave the buffer as it is rather than empty it.
        }
      }
      if (fresh.size === 0) return
      setTabs(prev =>
        prev.map(tab => {
          const content = fresh.get(tab.path)
          if (content === undefined || content === tab.content) return tab
          return { ...tab, content, savedContent: content }
        }),
      )
      void refreshGit(projectPath)
    },
    [projectPath, refreshGit],
  )

  // Files the language server wrote come back with their final content. A
  // buffer adopts exactly that text (content and savedContent alike), so it can
  // neither show stale code nor write the old text back on the next save.
  const applyWrittenFiles = useCallback(
    async (files: WrittenFile[] | null) => {
      const written = files ?? []
      if (written.length === 0) return
      const contents = new Map<string, string>()
      const deleted = new Set<string>()
      // A rename is reported as one entry carrying its old path: the tab moves
      // with the file instead of closing, so its caret and place in the tab
      // strip survive a "rename package" or "move class" fix.
      const moves = new Map<string, WrittenFile>()
      for (const file of written) {
        if (file.deleted) deleted.add(file.path)
        else contents.set(file.path, file.content)
        if (file.renamedFrom) moves.set(file.renamedFrom, file)
      }
      if (moves.size > 0) {
        const relocations = new Map<string, { path: string; name: string; content: string }>()
        for (const [from, file] of moves) {
          relocations.set(from, { path: file.path, name: fileName(file.path), content: file.content })
        }
        setTabs(prev =>
          prev.map(tab => {
            const move = relocations.get(tab.path)
            if (!move) return tab
            return {
              ...tab,
              path: move.path,
              name: move.name,
              content: move.content,
              savedContent: move.content,
            }
          }),
        )
        setActivePath(prev => relocations.get(prev)?.path ?? prev)
        for (const [from, file] of moves) {
          closeDocument(from)
          clearDiagnostics(from)
          void IDEService.DocumentOpened(file.path, file.content).catch(() => {})
        }
      }
      if (deleted.size > 0) {
        setTabs(prev => prev.filter(tab => !deleted.has(tab.path)))
        setActivePath(prev => (deleted.has(prev) ? '' : prev))
      }
      if (contents.size > 0) {
        setTabs(prev =>
          prev.map(tab => {
            const content = contents.get(tab.path)
            if (content === undefined) return tab
            if (content === tab.content && content === tab.savedContent) return tab
            return { ...tab, content, savedContent: content }
          }),
        )
      }
      await refreshTree(projectPath)
      await reloadIndex(projectPath)
      void refreshGit(projectPath)
    },
    [projectPath, refreshTree, reloadIndex, refreshGit, closeDocument, clearDiagnostics],
  )

  // A code action is computed against the text the server knows. Saving the
  // affected dirty buffers first keeps disk and server in step, so the edit
  // range lands on the code it was meant for.
  const savePaths = useCallback(
    async (paths: string[]): Promise<SaveDelta[]> => {
      const wanted = new Set(paths)
      const deltas: SaveDelta[] = []
      for (const tab of tabsRef.current) {
        if (!wanted.has(tab.path) || tab.content === tab.savedContent) continue
        const delta = await persistTab(tab)
        // Applying an edit against a buffer that could not be saved would land
        // the server's ranges on text the editor is still holding, and the
        // result would then overwrite the unsaved work. Stop instead.
        if (!delta) throw new Error(`${tab.name} changed on disk and was not saved`)
        deltas.push(delta)
      }
      if (deltas.length > 0) void refreshGit(projectPath)
      return deltas
    },
    [projectPath, refreshGit, persistTab],
  )

  const closeTab = useCallback(
    (path: string) => {
      const tab = tabs.find(t => t.path === path)
      if (
        tab &&
        tab.content !== tab.savedContent &&
        !window.confirm(`${tab.name} has unsaved changes.\n\nClose anyway?`)
      ) {
        return
      }
      closeDocument(path)
      clearDiagnostics(path)
      const index = tabs.findIndex(t => t.path === path)
      const next = tabs.filter(t => t.path !== path)
      if (activePath === path) {
        const fallback = next[Math.min(Math.max(index, 0), next.length - 1)]
        setActivePath(fallback ? fallback.path : '')
      }
      setTabs(next)
    },
    [tabs, activePath, closeDocument, clearDiagnostics],
  )

  const createEntry = useCallback(
    async (parentDir: string, name: string, isDir: boolean) => {
      const clean = name.trim()
      if (!clean) return false
      if (/[<>:"|?*]/.test(clean) || clean.includes('..') || clean === '.') {
        setError(`Invalid name: ${clean}`)
        return false
      }
      const target = `${parentDir.replace(/[\\/]+$/, '')}/${clean}`
      try {
        if (isDir) await IDEService.CreateDir(target)
        else await IDEService.CreateFile(target)
        setStatus(`Created ${clean}`)
        setError('')
        await refreshTree(projectPath)
        await reloadIndex(projectPath)
        return true
      } catch (e) {
        setError(`Create failed: ${describe(e)}`)
        return false
      }
    },
    [projectPath, refreshTree, reloadIndex],
  )

  const renameEntry = useCallback(
    async (path: string, newName: string) => {
      const clean = newName.trim()
      if (!clean || clean.includes('..') || /[<>:"|?*]/.test(clean)) {
        setError(`Invalid name: ${clean}`)
        return false
      }
      const parent = path.replace(/[\\/][^\\/]+$/, '')
      const target = `${parent}/${clean}`
      if (target === path) return true
      try {
        await IDEService.RenamePath(path, target)
        setTabs(prev =>
          prev.map(t =>
            isUnder(t.path, path)
              ? { ...t, path: rebase(t.path, path, target), name: fileName(rebase(t.path, path, target)) }
              : t,
          ),
        )
        setActivePath(prev => (isUnder(prev, path) ? rebase(prev, path, target) : prev))
        // The server knows files by URI: the old one closes, the new one opens.
        for (const tab of tabs) {
          if (!isUnder(tab.path, path)) continue
          closeDocument(tab.path)
          void IDEService.DocumentOpened(rebase(tab.path, path, target), tab.content).catch(() => {})
        }
        clearDiagnostics(path, true)
        setStatus(`Renamed to ${clean}`)
        setError('')
        await refreshTree(projectPath)
        await reloadIndex(projectPath)
        return true
      } catch (e) {
        setError(`Rename failed: ${describe(e)}`)
        return false
      }
    },
    [projectPath, tabs, refreshTree, reloadIndex, closeDocument, clearDiagnostics],
  )

  const deleteEntry = useCallback(
    async (path: string) => {
      const label = fileName(path)
      if (!window.confirm(`Delete ${label}?\n\nThis cannot be undone.`)) return false
      try {
        await IDEService.DeletePath(path)
        for (const tab of tabs) {
          if (isUnder(tab.path, path)) closeDocument(tab.path)
        }
        clearDiagnostics(path, true)
        const remaining = tabs.filter(t => !isUnder(t.path, path))
        if (remaining.length !== tabs.length) {
          setTabs(remaining)
          if (isUnder(activePath, path)) setActivePath(remaining.length > 0 ? remaining[0].path : '')
        }
        setStatus(`Deleted ${label}`)
        setError('')
        await refreshTree(projectPath)
        await reloadIndex(projectPath)
        return true
      } catch (e) {
        setError(`Delete failed: ${describe(e)}`)
        return false
      }
    },
    [projectPath, tabs, activePath, refreshTree, reloadIndex, closeDocument, clearDiagnostics],
  )

  const stageAll = useCallback(async () => {
    try {
      await IDEService.GitStage(projectPath, [])
      await refreshGit(projectPath)
    } catch (e) {
      setError(`Stage failed: ${describe(e)}`)
    }
  }, [projectPath, refreshGit])

  const stagePaths = useCallback(
    async (paths: string[]) => {
      if (paths.length === 0) return
      try {
        await IDEService.GitStage(projectPath, paths)
        await refreshGit(projectPath)
      } catch (e) {
        setError(`Stage failed: ${describe(e)}`)
      }
    },
    [projectPath, refreshGit],
  )

  const unstagePaths = useCallback(
    async (paths: string[]) => {
      if (paths.length === 0) return
      try {
        await IDEService.GitUnstage(projectPath, paths)
        await refreshGit(projectPath)
      } catch (e) {
        setError(`Unstage failed: ${describe(e)}`)
      }
    },
    [projectPath, refreshGit],
  )

  const unstageAll = useCallback(async () => {
    try {
      await IDEService.GitUnstage(projectPath, [])
      await refreshGit(projectPath)
    } catch (e) {
      setError(`Unstage failed: ${describe(e)}`)
    }
  }, [projectPath, refreshGit])

  const commit = useCallback(async () => {
    if (!commitMessage.trim()) {
      setError('Commit message is required')
      return
    }
    try {
      await IDEService.GitCommit(projectPath, commitMessage.trim())
      setCommitMessage('')
      setStatus('Commit done')
      setError('')
      await refreshGit(projectPath)
    } catch (e) {
      setError(`Commit failed: ${describe(e)}`)
    }
  }, [projectPath, commitMessage, refreshGit])

  const startLSP = useCallback(async () => {
    if (!projectPath) return
    try {
      setLsp(await IDEService.StartLSP(projectPath))
      setError('')
    } catch (e) {
      setError(`LSP failed: ${describe(e)}`)
    }
  }, [projectPath])

  const prepareLSP = useCallback(async () => {
    try {
      setLsp(await IDEService.PrepareLSP())
    } catch (e) {
      setError(`LSP setup failed: ${describe(e)}`)
    }
  }, [])

  const stopLSP = useCallback(async () => {
    try {
      await IDEService.StopLSP()
      setLsp(await IDEService.LSPStatus())
    } catch (e) {
      setError(`LSP stop failed: ${describe(e)}`)
    }
  }, [])

  // LSP session state transitions (initializing/ready/stopped) come from Go.
  useEffect(() => {
    const off = Events.On('lsp:status', event => {
      const next = event.data as LSPStatus | undefined
      if (next && typeof next.phase === 'string') setLsp(next)
    })
    return () => {
      off()
    }
  }, [])

  // Server progress explains the silence while jdtls imports the build model.
  useEffect(() => {
    const off = Events.On('lsp:progress', event => {
      const next = event.data as LSPProgress | undefined
      if (!next) return
      setProgress(next.message || next.title || '')
    })
    return () => {
      off()
    }
  }, [])

  // Once the server is ready, re-announce every open buffer: documents opened
  // while it was starting (or before it existed) are unknown to it otherwise.
  useEffect(() => {
    if (lsp?.phase !== 'ready') return
    setProgress('')
    for (const tab of tabsRef.current) {
      void IDEService.DocumentOpened(tab.path, tab.content).catch(() => {})
    }
  }, [lsp?.phase])

  // jdtls is optional, so a missing server belongs in the status bar rather than
  // in a red error banner. Auto-start once per project; an explicit Stop stays
  // respected until the project changes.
  const autoStartedRef = useRef('')
  useEffect(() => {
    if (!projectPath || autoStartedRef.current === projectPath) return
    autoStartedRef.current = projectPath
    let cancelled = false
    void (async () => {
      try {
        // StartLSP provisions a missing Java runtime and jdtls in the background
        // and reports progress through lsp:status, so it is always worth calling:
        // a machine without them gets an actionable hint instead of silence.
        await IDEService.StopLSP().catch(() => {})
        if (cancelled) return
        const started = await IDEService.StartLSP(projectPath)
        if (!cancelled) setLsp(started)
      } catch {
        if (!cancelled) {
          const current = await IDEService.LSPStatus().catch(() => null)
          if (!cancelled) setLsp(current)
        }
      }
    })()
    return () => {
      cancelled = true
    }
  }, [projectPath])

  // Diagnostics are pushed per file; an empty item list clears that file. A
  // batch computed from an older document version is dropped, because
  // didChange and publishDiagnostics can cross each other on the wire.
  useEffect(() => {
    const off = Events.On('lsp:diagnostics', event => {
      const payload = event.data as DiagnosticsPayload | undefined
      if (!payload || typeof payload.uri !== 'string') return
      const uri = payload.uri
      const items = Array.isArray(payload.items) ? payload.items : []
      const version = typeof payload.version === 'number' ? payload.version : 0
      setDiagnostics(prev => {
        const existing = prev[uri]
        if (existing && version > 0 && existing.version > 0 && version < existing.version) {
          return prev
        }
        return { ...prev, [uri]: { uri, items, version } }
      })
    })
    return () => {
      off()
    }
  }, [])

  // Restore the last opened project, falling back to the most recent one.
  useEffect(() => {
    const initial = readLastProject() || readRecent()[0] || ''
    if (initial) setProjectPath(initial)
  }, [])

  // Keep the tree and git status in sync with the selected project.
  useEffect(() => {
    if (!projectPath) {
      setTree(null)
      setGitIsRepo(false)
      setGitBranch('')
      setGitFiles([])
      return
    }
    void refreshTree(projectPath)
    void refreshGit(projectPath)
  }, [projectPath, refreshTree, refreshGit])

  // Watch the open project so a checkout, a build or an outside editor shows up
  // in the tree, the tabs and git status. Event driven: no polling, and the
  // watch stops when the project changes or the editor goes away.
  useEffect(() => {
    if (!projectPath) {
      void IDEService.StopWatch().catch(() => {})
      return
    }
    void IDEService.StartWatch(projectPath).catch(() => {})
    return () => {
      void IDEService.StopWatch().catch(() => {})
    }
  }, [projectPath])

  // Files written by someone other than this editor — a command-driven code
  // action, a checkout, a build — arrive as paths. Buffers reload per event so
  // each file is adopted as it lands; the tree, the index and git only need one
  // refresh once a burst (a formatter, a build, a checkout) is over.
  const refreshTimer = useRef<ReturnType<typeof setTimeout> | null>(null)
  useEffect(() => {
    const off = Events.On('files:changed', event => {
      const paths = Array.isArray(event.data) ? (event.data as string[]) : []
      void (async () => {
        if (paths.length > 0) await reloadFromDisk(paths)
        if (!projectPath) return
        if (refreshTimer.current !== null) clearTimeout(refreshTimer.current)
        refreshTimer.current = setTimeout(() => {
          refreshTimer.current = null
          void (async () => {
            await refreshTree(projectPath)
            await reloadIndex(projectPath)
            await refreshGit(projectPath)
          })()
        }, 150)
      })()
    })
    return () => {
      off()
      if (refreshTimer.current !== null) {
        clearTimeout(refreshTimer.current)
        refreshTimer.current = null
      }
    }
  }, [projectPath, reloadFromDisk, refreshTree, reloadIndex, refreshGit])

  const activeTab = tabs.find(t => t.path === activePath) ?? null
  const problems = useMemo<Problem[]>(() => {
    const out: Problem[] = []
    for (const entry of Object.values(diagnostics)) {
      const path = uriToPath(entry.uri)
      for (const item of entry.items) {
        out.push({
          uri: entry.uri,
          path,
          message: item.message ?? '',
          severity: item.severity ?? 1,
          line: item.line ?? 0,
          column: item.column ?? 0,
        })
      }
    }
    out.sort((a, b) => (a.path === b.path ? a.line - b.line : a.path.localeCompare(b.path)))
    return out
  }, [diagnostics])
  const dirtyPaths = useMemo(
    () => new Set(tabs.filter(t => t.content !== t.savedContent).map(t => t.path)),
    [tabs],
  )

  // Tell Go whether closing the window would discard edits.
  useEffect(() => {
    void IDEService.SetUnsavedFileCount(dirtyPaths.size)
  }, [dirtyPaths.size])

  // Go cancelled the window close and asked us to confirm.
  useEffect(() => {
    const off = Events.On('app:close-requested', () => {
      const dirty = tabs.filter(t => t.content !== t.savedContent)
      if (
        dirty.length === 0 ||
        window.confirm(
          `${dirty.length} file(s) have unsaved changes: ${dirty.map(t => t.name).join(', ')}.\n\nClose anyway?`,
        )
      ) {
        void IDEService.ConfirmClose()
      }
    })
    return () => {
      off()
    }
  }, [tabs])

  return {
    projectPath,
    recentProjects,
    tree,
    tabs,
    activePath,
    activeTab,
    dirtyPaths,
    files,
    indexing,
    indexTruncated,
    openRelative,
    status,
    error,
    gitFiles,
    gitBranch,
    gitIsRepo,
    commitMessage,
    lsp,
    progress,
    problems,
    openProject,
    openProjectDialog,
    openFile,
    updateContent,
    saveActive,
    syncRestoredBuffers,
    reloadFromDisk,
    applyWrittenFiles,
    savePaths,
    closeTab,
    createEntry,
    renameEntry,
    deleteEntry,
    refreshTree: () => void refreshTree(projectPath),
    refreshGit: () => void refreshGit(projectPath),
    refreshIndex: () => void reloadIndex(projectPath),
    stageAll,
    unstageAll,
    stagePaths,
    unstagePaths,
    commit,
    setCommitMessage,
    startLSP,
    prepareLSP,
    stopLSP,
    setStatus,
    setError,
  }
}
