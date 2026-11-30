/**
 * IndexedDB-backed storage with localStorage fallback for undo/redo persistence.
 *
 * Key features:
 * - IndexedDB as primary storage (50MB-1GB+ per origin, vs ~5MB localStorage)
 * - Automatic localStorage fallback if IndexedDB unavailable
 * - Migration of existing localStorage data on first run
 * - Write-ahead: writes to IndexedDB primarily, also localStorage for compatibility
 * - Transparent API: same getItem/setItem interface pattern
 */

// Track IndexedDB connection status
let dbConnection: IDBDatabase | null = null
let storageBackend: 'indexeddb' | 'localStorage' = 'localStorage'
let isInitialized = false

/** Stack entry types (undo edits and multi-file transactions) */
export type StackEntry =
  | { id: string; path: string; oldContent: string; newContent: string; timestamp: number; title: string; actionKind: string }
  | {
      id: string
      timestamp: number
      files: Array<{ path: string; oldContent: string; newContent: string; title: string }>
      actionKind: string
      title: string
    }

/** Stack configuration limits */
export type StackLimits = {
  maxStackSize: number
  maxRecentEdits: number
}

const DEFAULT_STACK_LIMITS: StackLimits = { maxStackSize: 20, maxRecentEdits: 10 }

/**
 * Coerce whatever is stored into usable limits. A hand-edited or half-written
 * config used to reach the editor as-is (or throw while parsing), so every
 * reader goes through this instead.
 */
export function normalizeStackLimits(input: unknown): StackLimits {
  if (!input || typeof input !== 'object') return { ...DEFAULT_STACK_LIMITS }
  const raw = input as { maxStackSize?: unknown; maxRecentEdits?: unknown }
  const size = Number(raw.maxStackSize)
  const recent = Number(raw.maxRecentEdits)
  return {
    maxStackSize: Number.isFinite(size)
      ? Math.min(1000, Math.max(1, Math.floor(size)))
      : DEFAULT_STACK_LIMITS.maxStackSize,
    maxRecentEdits: Number.isFinite(recent)
      ? Math.min(1000, Math.max(0, Math.floor(recent)))
      : DEFAULT_STACK_LIMITS.maxRecentEdits,
  }
}

/**
 * Initialize IndexedDB and migrate existing localStorage data.
 * Returns a promise that resolves when initialization is complete.
 * Call once on app startup.
 */
export async function initializeStorage(): Promise<void> {
  if (isInitialized) return
  isInitialized = true

  // Try to open IndexedDB
  try {
    dbConnection = await openIndexedDB()
    storageBackend = 'indexeddb'
    console.log(`IndexedDB available - using ${storageBackend} for undo/redo persistence`)

    // Migrate existing localStorage data to IndexedDB
    try {
      await migrateFromLocalStorage()
      // Rewrite stacks stored with the old inline shape once, then drop the
      // contents no entry refers to any more.
      await migrateStackFormat()
      await pruneContents()
    } catch (error) {
      // A failed migration must not demote the whole backend to localStorage.
      reportStorageError(`History could not be migrated: ${describeError(error)}`)
    }
  } catch (error) {
    // IndexedDB unavailable - fall back to localStorage
    console.log('IndexedDB unavailable, using localStorage fallback:', error)
    dbConnection = null
    storageBackend = 'localStorage'
    // Clear migration flag so we don't keep trying
    isInitialized = false
  }
}

/**
 * Ensure initialization has run. Call on app startup.
 */
export async function ensureInitialized(): Promise<void> {
  if (!isInitialized) {
    await initializeStorage()
  }
}

/**
 * Open (or create) the IndexedDB database.
 * Returns the database connection.
 */
function openIndexedDB(): Promise<IDBDatabase> {
  return new Promise((resolve, reject) => {
    const request = indexedDB.open('idea-editor-history-v2', 3) // v3 adds shared contents + meta

    request.onupgradeneeded = (event) => {
      const db = (event.target as IDBRequest).result as IDBDatabase

      // Version 1: create object stores if they don't exist
      if (event.oldVersion < 1) {
        if (!db.objectStoreNames.contains('changeStack')) {
          db.createObjectStore('changeStack', { keyPath: 'id', autoIncrement: false })
        }
        if (!db.objectStoreNames.contains('undoneStack')) {
          db.createObjectStore('undoneStack', { keyPath: 'id', autoIncrement: false })
        }
        if (!db.objectStoreNames.contains('stackConfig')) {
          db.createObjectStore('stackConfig', { keyPath: 'configKey' })
        }
      }

      // Version 2: add codeActions store (new feature)
      if (event.oldVersion < 2 && !db.objectStoreNames.contains('codeActions')) {
        db.createObjectStore('codeActions', { keyPath: 'key' })
      }

      // Version 3: store each file content once, referenced by the entries,
      // plus a meta store for the format version and the migration flag.
      if (event.oldVersion < 3) {
        if (!db.objectStoreNames.contains('contents')) {
          db.createObjectStore('contents')
        }
        if (!db.objectStoreNames.contains('meta')) {
          db.createObjectStore('meta')
        }
      }
    }

    request.onsuccess = (event) => {
      resolve((event.target as IDBRequest).result as IDBDatabase)
    }

    request.onerror = (event) => {
      const failed = event.target as IDBRequest
      console.error('IndexedDB error:', failed.error)
      reject(failed.error)
    }

    request.onblocked = (event) => {
      console.error('IndexedDB blocked:', event)
    }
  })
}

/**
 * Migrate existing localStorage data to IndexedDB.
 * Copies changeStack, undoneStack, and stackConfig from localStorage
 * to the corresponding IndexedDB object stores.
 */
async function migrateFromLocalStorage(): Promise<void> {
  // Avoid re-migrating
  const migrationKey = 'idea-editor-storage-migrated'
  const alreadyMigrated = await readFromIndexedDB<string>('meta', 'migrationKey')
  if (alreadyMigrated) return

  // Copy changeStack
  const changeStack = localStorage.getItem('idea-editor-change-stack')
  if (changeStack) {
    try {
      const parsed = JSON.parse(changeStack)
      await writeToIndexedDB('changeStack', parsed)
      console.log('Migrated changeStack from localStorage to IndexedDB')
    } catch (e) {
      console.warn('Failed to migrate changeStack:', e)
    }
  }

  // Copy undoneStack
  const undoneStack = localStorage.getItem('idea-editor-undone-stack')
  if (undoneStack) {
    try {
      const parsed = JSON.parse(undoneStack)
      await writeToIndexedDB('undoneStack', parsed)
      console.log('Migrated undoneStack from localStorage to IndexedDB')
    } catch (e) {
      console.warn('Failed to migrate undoneStack:', e)
    }
  }

  // Copy stackConfig
  const config = localStorage.getItem('idea-editor-stack-limit-config')
  if (config) {
    try {
      const parsed = JSON.parse(config)
      await writeToIndexedDB('stackConfig', { configKey: 'stackLimits', limits: parsed })
      console.log('Migrated stackConfig from localStorage to IndexedDB')
    } catch (e) {
      console.warn('Failed to migrate stackConfig:', e)
    }
  }

  // Mark migration as complete
  await writeToIndexedDB('meta', 'migrationKey', 'completed')
  
  // Also store in localStorage for compatibility (in case IndexedDB gets cleared)
  localStorage.setItem(migrationKey, 'completed')
}

/**
 * Read data from IndexedDB.
 * Generic helper that handles transaction and error handling.
 */
async function readFromIndexedDB<T>(
  storeName: string,
  key?: string,
): Promise<T | null> {
  if (!dbConnection) {
    // Fall back to localStorage
    if (key !== undefined) {
      const lsKey = `idea-editor-${storeName}-${key}`
      const lsValue = localStorage.getItem(lsKey)
      return lsValue ? (JSON.parse(lsValue) as T) : null
    }
    return null
  }

  const db = dbConnection
  return new Promise<T | null>((resolve, reject) => {
    const tx = db.transaction(storeName, 'readonly')
    const store = tx.objectStore(storeName)

    const request = key !== undefined ? store.get(key) : store.getAll()

    request.onsuccess = () => {
      // An empty store is a real answer: falling back to localStorage here
      // would resurrect entries the user already cleared.
      resolve(request.result as T)
    }

    request.onerror = () => {
      console.error(`IndexedDB read error from ${storeName}`, request.error)
      // Fall back to localStorage
      if (key !== undefined) {
        const lsKey = `idea-editor-${storeName}-${key}`
        const lsValue = localStorage.getItem(lsKey)
        resolve(lsValue ? (JSON.parse(lsValue) as T) : null)
      } else {
        resolve(null)
      }
    }

    tx.oncomplete = () => {}
  })
}

/**
 * Write data to IndexedDB.
 * Handles both single-entry (get/add) and bulk operations.
 */
async function writeToIndexedDB<T>(
  storeName: string,
  data: T,
  key?: string,
): Promise<void> {
  if (!dbConnection) {
    // If no IndexedDB, just write to localStorage
    if (key !== undefined) {
      localStorage.setItem(`idea-editor-${storeName}-${key}`, JSON.stringify(data))
    } else if (storeName === 'changeStack') {
      localStorage.setItem('idea-editor-change-stack', JSON.stringify(data))
    } else if (storeName === 'undoneStack') {
      localStorage.setItem('idea-editor-undone-stack', JSON.stringify(data))
    }
    return
  }

  const db = dbConnection
  return new Promise<void>((resolve, reject) => {
    const tx = db.transaction(storeName, 'readwrite')
    const store = tx.objectStore(storeName)

    // If writing with a specific key, put/update that entry
    if (key !== undefined) {
      const request = store.put(data, key)
      request.onsuccess = () => resolve()
      request.onerror = () => reject(request.error)
    } else {
      // Bulk write (changeStack/undoneStack), inside one transaction so a
      // concurrent reader sees either the old contents or the new ones. Only
      // the entries that actually changed are written: rewriting the whole
      // stack on every undo spends the quota the history itself needs.
      tx.oncomplete = () => resolve()
      tx.onerror = () => reject(tx.error)
      tx.onabort = () => reject(tx.error)
      if (!Array.isArray(data)) {
        store.put(data as any)
        return
      }
      const entries = data as Array<{ id?: unknown }>
      const wanted = new Set<string>()
      for (const entry of entries) {
        if (entry && typeof entry.id === 'string' && entry.id) wanted.add(entry.id)
      }
      const keysRequest = store.getAllKeys()
      keysRequest.onsuccess = () => {
        for (const key of keysRequest.result) {
          if (typeof key === 'string' && !wanted.has(key)) store.delete(key)
        }
        for (const entry of entries) store.put(entry as any)
      }
    }
  })
}

/* ------------------------------------------------------------------------- */
/* Stack format v2: content-addressed file contents                           */
/* ------------------------------------------------------------------------- */

/**
 * Version 1 records kept two full copies of every file (old and new) inside
 * each entry, so an edit and its undo stored the same text twice and two
 * consecutive edits stored their shared side twice more. Version 2 stores each
 * distinct text once in `contents` and keeps ids in the entries; the reader
 * still understands v1 records, and the one-time migration rewrites them.
 */
const STACK_FORMAT_VERSION = 2

/** Inline text (v1 records) or a reference into the `contents` store (v2). */
type WireContent = string | { ref: string }

type WireFile = { path: string; title?: string; oldContent: WireContent; newContent: WireContent }

type WireStackEntry =
  | {
      id: string
      path: string
      oldContent: WireContent
      newContent: WireContent
      timestamp: number
      title?: string
      actionKind?: string
    }
  | {
      id: string
      timestamp: number
      files: WireFile[]
      title?: string
      actionKind?: string
    }

/**
 * Stable id for a text: two independent 32-bit hashes plus the length, so a
 * collision would need two different texts agreeing on all three.
 */
function contentId(text: string): string {
  let h1 = 0x811c9dc5
  let h2 = 0x01000193
  for (let index = 0; index < text.length; index += 1) {
    const code = text.charCodeAt(index)
    h1 = Math.imul(h1 ^ code, 0x01000193)
    h2 = Math.imul(h2 + code, 0x85ebca6b)
  }
  return text.length.toString(36) + '-' + (h1 >>> 0).toString(36) + '-' + (h2 >>> 0).toString(36)
}

/** Replace every text with a content reference, collecting what to store. */
function encodeStack(entries: StackEntry[], contents: Map<string, string>): WireStackEntry[] {
  const encode = (text: string): WireContent => {
    const value = text ?? ''
    const id = contentId(value)
    if (!contents.has(id)) contents.set(id, value)
    return { ref: id }
  }
  return entries.map(entry =>
    'files' in entry
      ? {
          ...entry,
          files: entry.files.map(file => ({
            ...file,
            oldContent: encode(file.oldContent),
            newContent: encode(file.newContent),
          })),
        }
      : { ...entry, oldContent: encode(entry.oldContent), newContent: encode(entry.newContent) },
  )
}

/** Every content id a set of raw records still points at. */
function contentRefsOf(raw: WireStackEntry[] | null): Set<string> {
  const refs = new Set<string>()
  const add = (value: WireContent | undefined) => {
    if (value && typeof value === 'object' && typeof value.ref === 'string') refs.add(value.ref)
  }
  for (const entry of raw ?? []) {
    if ('files' in entry) {
      for (const file of entry.files ?? []) {
        add(file?.oldContent)
        add(file?.newContent)
      }
    } else {
      add(entry.oldContent)
      add(entry.newContent)
    }
  }
  return refs
}

async function readContents(ids: Set<string>): Promise<Map<string, string>> {
  const result = new Map<string, string>()
  if (!dbConnection || ids.size === 0) return result
  const db = dbConnection
  return new Promise<Map<string, string>>(resolve => {
    const tx = db.transaction('contents', 'readonly')
    const store = tx.objectStore('contents')
    for (const id of ids) {
      const request = store.get(id)
      request.onsuccess = () => {
        if (typeof request.result === 'string') result.set(id, request.result)
      }
    }
    tx.oncomplete = () => resolve(result)
    tx.onerror = () => resolve(result)
    tx.onabort = () => resolve(result)
  })
}

function decodeContent(value: WireContent | undefined, contents: Map<string, string>): string {
  if (typeof value === 'string') return value
  if (value && typeof value === 'object' && typeof value.ref === 'string') {
    const text = contents.get(value.ref)
    if (text === undefined) {
      // Only a pruned or damaged store gets here; keep the entry usable rather
      // than dropping history silently.
      console.warn('History content missing for reference', value.ref)
      return ''
    }
    return text
  }
  return ''
}

function decodeEntry(entry: WireStackEntry, contents: Map<string, string>): StackEntry {
  const base = {
    id: entry.id,
    timestamp: entry.timestamp,
    title: entry.title ?? '',
    actionKind: entry.actionKind ?? 'edit',
  }
  if ('files' in entry) {
    return {
      ...base,
      files: (entry.files ?? []).map(file => ({
        path: file.path,
        title: file.title ?? '',
        oldContent: decodeContent(file.oldContent, contents),
        newContent: decodeContent(file.newContent, contents),
      })),
    }
  }
  return {
    ...base,
    path: entry.path,
    oldContent: decodeContent(entry.oldContent, contents),
    newContent: decodeContent(entry.newContent, contents),
  }
}

async function resolveWireEntries(raw: WireStackEntry[]): Promise<StackEntry[]> {
  const contents = await readContents(contentRefsOf(raw))
  return raw.map(entry => decodeEntry(entry, contents))
}

/**
 * Write one stack as v2 records together with the contents they reference, in
 * a single transaction: a reader never sees an entry pointing at a text that
 * was not written yet.
 */
async function writeStackToIndexedDB(storeName: 'changeStack' | 'undoneStack', entries: StackEntry[]): Promise<void> {
  if (!dbConnection) return
  const db = dbConnection
  const contents = new Map<string, string>()
  const wire = encodeStack(entries, contents)
  return new Promise<void>((resolve, reject) => {
    const tx = db.transaction([storeName, 'contents', 'meta'], 'readwrite')
    const store = tx.objectStore(storeName)
    const contentsStore = tx.objectStore('contents')
    tx.oncomplete = () => resolve()
    tx.onerror = () => reject(tx.error)
    tx.onabort = () => reject(tx.error)

    for (const [id, text] of contents) contentsStore.put(text, id)
    tx.objectStore('meta').put(STACK_FORMAT_VERSION, 'stackFormat')

    const wanted = new Set(entries.map(entry => entry.id))
    const keysRequest = store.getAllKeys()
    keysRequest.onsuccess = () => {
      for (const key of keysRequest.result) {
        if (typeof key === 'string' && !wanted.has(key)) store.delete(key)
      }
      for (const entry of wire) store.put(entry)
    }
  })
}

async function readStack(storeName: 'changeStack' | 'undoneStack'): Promise<StackEntry[] | null> {
  if (!dbConnection) return null
  const raw = await readFromIndexedDB<WireStackEntry[]>(storeName)
  if (!raw) return null
  const entries = await resolveWireEntries(raw)
  // IndexedDB hands records back in primary-key order, and our ids are
  // prefixed strings ('restore-…', 'edit-…', '…-part-…'), so the stored order
  // says nothing about time. Each stack is ordered by age (last element = most
  // recent), which is what undo/redo and the size cap rely on, so rebuild that
  // invariant instead of trusting the key order.
  return entries.sort((a, b) => a.timestamp - b.timestamp)
}

/**
 * One-time rewrite of stacks stored in the inline v1 shape. The reader accepts
 * both shapes, so an interrupted migration only costs another pass.
 */
async function migrateStackFormat(): Promise<void> {
  if (!dbConnection) return
  const version = await readFromIndexedDB<number>('meta', 'stackFormat')
  if (version === STACK_FORMAT_VERSION) return
  for (const storeName of ['changeStack', 'undoneStack'] as const) {
    const raw = await readFromIndexedDB<WireStackEntry[]>(storeName)
    if (!raw) continue
    await writeStackToIndexedDB(storeName, await resolveWireEntries(raw))
  }
  await writeToIndexedDB('meta', STACK_FORMAT_VERSION, 'stackFormat')
  console.log('Rewrote history stacks in content-reference format')
}

/** Drop contents no stack entry references any more (trimmed history). */
async function pruneContents(): Promise<void> {
  if (!dbConnection) return
  const [change, undone] = await Promise.all([
    readFromIndexedDB<WireStackEntry[]>('changeStack'),
    readFromIndexedDB<WireStackEntry[]>('undoneStack'),
  ])
  const referenced = new Set<string>([...contentRefsOf(change), ...contentRefsOf(undone)])
  const db = dbConnection
  await new Promise<void>(resolve => {
    const tx = db.transaction('contents', 'readwrite')
    const store = tx.objectStore('contents')
    const keysRequest = store.getAllKeys()
    keysRequest.onsuccess = () => {
      for (const key of keysRequest.result) {
        if (typeof key === 'string' && !referenced.has(key)) store.delete(key)
      }
    }
    tx.oncomplete = () => resolve()
    tx.onerror = () => resolve()
    tx.onabort = () => resolve()
  })
}

type StackChangeListener = () => void

const stackListeners = new Set<StackChangeListener>()

// Other windows (or another WebView) write the same IndexedDB, so setters also
// announce the change on a channel instead of relying on a focus event.
const stackChannel = typeof BroadcastChannel !== 'undefined' ? new BroadcastChannel('idea-editor-history') : null
stackChannel?.addEventListener('message', () => notifyStacksChanged())

/**
 * Subscribe to changes of the persisted change/undone stacks. Returns an
 * unsubscribe function. The timeline uses it so an open panel never shows
 * history that has already moved on.
 */
export function subscribeToStacks(listener: StackChangeListener): () => void {
  stackListeners.add(listener)
  return () => {
    stackListeners.delete(listener)
  }
}

type StorageErrorListener = (message: string | null) => void

const storageErrorListeners = new Set<StorageErrorListener>()

// Last failure, so a recovered write can clear the banner the failure raised.
let storageFailure: string | null = null

/**
 * Subscribe to storage failures that would otherwise drop history silently
 * (quota, blocked upgrade, rejected transaction). The listener also gets null
 * once a write succeeds again. Returns an unsubscribe function.
 */
export function subscribeToStorageErrors(listener: StorageErrorListener): () => void {
  storageErrorListeners.add(listener)
  return () => {
    storageErrorListeners.delete(listener)
  }
}

function emitStorageError(message: string | null): void {
  for (const listener of storageErrorListeners) {
    try {
      listener(message)
    } catch {
      // A broken listener must not break persistence.
    }
  }
}

function reportStorageError(message: string): void {
  storageFailure = message
  console.error(message)
  emitStorageError(message)
}

function clearStorageError(): void {
  if (storageFailure === null) return
  storageFailure = null
  emitStorageError(null)
}

function describeError(error: unknown): string {
  return error instanceof Error ? error.message : String(error)
}

function notifyStacksChanged(): void {
  for (const listener of stackListeners) {
    try {
      listener()
    } catch {
      // A broken listener must not break persistence or the other listeners.
    }
  }
  // BroadcastChannel does not deliver to the channel that posted, so this
  // cannot loop back into a local listener.
  try {
    stackChannel?.postMessage('stacks-changed')
  } catch {
    // A closed channel must not break persistence.
  }
}

// The localStorage copy is only a first-paint mirror; IndexedDB is the
// authority. Keep it small enough that a large history cannot blow the ~5MB
// quota on every keystroke, and drop the oldest entries instead of throwing.
const LOCAL_STACK_BUDGET = 1_500_000

function mirrorStack(key: string, entries: StackEntry[]): void {
  let candidate = entries
  for (;;) {
    let json: string
    try {
      json = JSON.stringify(candidate)
    } catch {
      json = ''
    }
    if (json && (json.length <= LOCAL_STACK_BUDGET || candidate.length <= 1)) {
      try {
        localStorage.setItem(key, json)
        return
      } catch {
        // Quota exceeded: fall through and trim a little more.
      }
    }
    if (candidate.length <= 1) {
      try {
        localStorage.removeItem(key)
      } catch {
        // Nothing left to try.
      }
      return
    }
    candidate = candidate.slice(1)
  }
}

/**
 * Storage API - exposes methods the app uses for persistence.
 * All methods transparently try IndexedDB first, fall back to localStorage.
 */
type StackStore = 'changeStack' | 'undoneStack'

/** How many times a stack is trimmed before a write is given up on. */
const STACK_TRIM_ATTEMPTS = 6

/**
 * Save one stack without losing it silently. When IndexedDB refuses the write
 * the oldest entries are dropped and the write is retried, and whatever
 * survives is announced to the UI: a shrinking history is never invisible.
 */
async function persistStack(
  label: string,
  storeName: StackStore,
  mirrorKey: string,
  entries: StackEntry[],
): Promise<void> {
  let saved = entries
  let failure: unknown = null
  if (dbConnection) {
    for (let attempt = 0; attempt < STACK_TRIM_ATTEMPTS; attempt += 1) {
      try {
        await writeStackToIndexedDB(storeName, saved)
        failure = null
        break
      } catch (error) {
        failure = error
        if (saved.length <= 1) break
        // Undo and the timeline need the newest entries, so drop the oldest
        // quarter per attempt instead of the whole stack.
        saved = saved.slice(Math.max(1, Math.ceil(saved.length / 4)))
      }
    }
    if (failure) {
      reportStorageError(`${label} could not be saved: ${describeError(failure)}`)
    } else if (saved.length < entries.length) {
      reportStorageError(
        `${label} no longer fits in the browser storage quota; kept the newest ${saved.length} of ${entries.length} entries.`,
      )
    } else {
      clearStorageError()
    }
  }
  // Keep the first-paint mirror in step with what was actually stored.
  mirrorStack(mirrorKey, failure ? entries : saved)
  notifyStacksChanged()
}

export const storage = {
  /**
   * Get the change stack (undo edits + multi-file transactions).
   * Tries IndexedDB first, falls back to localStorage.
   */
  async getChangeStack(): Promise<StackEntry[]> {
    // Try IndexedDB first
    if (dbConnection) {
      try {
        const idbEntries = await readStack('changeStack')
        // An empty store is authoritative once IndexedDB is open: falling back
        // then would resurrect entries the user already cleared.
        if (idbEntries) {
          return idbEntries
        }
      } catch (error) {
        reportStorageError(`Undo history could not be read: ${describeError(error)}`)
      }
      // Fall through to localStorage
    }

    // Fall back to localStorage (inline contents, v1 shape)
    const lsValue = localStorage.getItem('idea-editor-change-stack')
    return lsValue ? JSON.parse(lsValue) : []
  },

  /**
   * Set the change stack.
   * Writes to IndexedDB primarily, also localStorage for compatibility.
   */
  async setChangeStack(entries: StackEntry[]): Promise<void> {
    await persistStack('Undo history', 'changeStack', 'idea-editor-change-stack', entries)
  },

  /**
   * Get the undone/redo stack.
   * Tries IndexedDB first, falls back to localStorage.
   */
  async getUndoneStack(): Promise<StackEntry[]> {
    // Try IndexedDB first
    if (dbConnection) {
      try {
        const idbEntries = await readStack('undoneStack')
        // An empty store is authoritative once IndexedDB is open.
        if (idbEntries) {
          return idbEntries
        }
      } catch (error) {
        reportStorageError(`Redo history could not be read: ${describeError(error)}`)
      }
    }

    // Fall back to localStorage (inline contents, v1 shape)
    const lsValue = localStorage.getItem('idea-editor-undone-stack')
    return lsValue ? JSON.parse(lsValue) : []
  },

  /**
   * Set the undone/redo stack.
   * Writes to IndexedDB primarily, also localStorage for compatibility.
   */
  async setUndoneStack(entries: StackEntry[]): Promise<void> {
    await persistStack('Redo history', 'undoneStack', 'idea-editor-undone-stack', entries)
  },

  /**
   * Get stack configuration (maxStackSize, maxRecentEdits).
   * Tries IndexedDB first, falls back to localStorage with defaults.
   */
  async getStackConfig(): Promise<StackLimits> {
    // Try IndexedDB first. The store is keyed by configKey, so read the one
    // record: asking for the whole store returns an array, which has no
    // `limits` and silently fell back to the defaults every time.
    if (dbConnection) {
      const config = await readFromIndexedDB<{ limits?: StackLimits }>('stackConfig', 'stackLimits')
      if (config && config.limits) {
        return normalizeStackLimits(config.limits)
      }
    }

    // Fall back to localStorage, with defaults. A corrupt value must not break
    // history hydration, so it is treated as "no configuration".
    const lsValue = localStorage.getItem('idea-editor-stack-limit-config')
    if (lsValue) {
      try {
        return normalizeStackLimits(JSON.parse(lsValue))
      } catch {
        return { ...DEFAULT_STACK_LIMITS }
      }
    }

    return { ...DEFAULT_STACK_LIMITS }
  },

  /**
   * Set stack configuration.
   * Writes to IndexedDB primarily, also localStorage for compatibility.
   */
  async setStackConfig(config: StackLimits): Promise<void> {
    const limits = normalizeStackLimits(config)
    // Write to IndexedDB primarily
    if (dbConnection) {
      await writeToIndexedDB('stackConfig', { configKey: 'stackLimits', limits })
    }

    // Also write to localStorage for backward compatibility
    localStorage.setItem('idea-editor-stack-limit-config', JSON.stringify(limits))
  },

  /**
   * Get code action cache.
   * Tries IndexedDB first, falls back to localStorage.
   */
  async getCodeActions(): Promise<Map<string, any>> {
    if (dbConnection) {
      const idbData = await readFromIndexedDB<Map<string, any>>('codeActions', 'all')
      if (idbData && idbData.size > 0) {
        return new Map(Object.entries(idbData))
      }
    }

    // Fall back to localStorage
    const lsValue = localStorage.getItem('idea-editor-code-actions')
    if (lsValue) {
      const obj: { [key: string]: any } = JSON.parse(lsValue)
      return new Map(Object.entries(obj))
    }

    return new Map()
  },

  /**
   * Set code action cache.
   * Writes to IndexedDB primarily, also localStorage for compatibility.
   */
  async setCodeActions(actions: Map<string, any>): Promise<void> {
    // Write to IndexedDB primarily
    if (dbConnection) {
      // Convert Map to plain object for IndexedDB
      const obj: { [key: string]: any } = {}
      actions.forEach((value, key) => {
        obj[key] = value
      })
      await writeToIndexedDB('codeActions', obj, 'all')
    }

    // Also write to localStorage for backward compatibility
    localStorage.setItem('idea-editor-code-actions', JSON.stringify(Object.fromEntries(actions)))
  },
}