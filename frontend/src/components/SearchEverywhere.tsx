import { Fragment, useEffect, useMemo, useRef, useState } from 'react'
import * as IDEService from '../../bindings/github.com/example/idea-editor/ideservice'
import type { SearchMatch, Symbol } from '../../bindings/github.com/example/idea-editor/models'
import { rankFiles } from '../lib/fuzzy'

const SEARCH_DELAY_MS = 250
const MAX_MATCHES = 200
const FILE_LIMIT_ALL = 20
const FILE_LIMIT_FILES = 100
const SYMBOL_LIMIT_ALL = 20

type Source = 'all' | 'files' | 'symbols' | 'text'

const SOURCE_TABS: [Source, string][] = [
  ['all', 'All'],
  ['files', 'Files'],
  ['symbols', 'Symbols'],
  ['text', 'Text'],
]

const GROUP_LABELS: Record<EntryKind, string> = {
  file: 'Files',
  symbol: 'Symbols',
  text: 'Text',
}

type EntryKind = 'file' | 'symbol' | 'text'

/** One row of the unified result list. */
export interface SearchTarget {
  kind: EntryKind
  /** Relative path for files, absolute path for symbols and text hits. */
  path: string
  /** 0-based, already converted from whatever the source reported. */
  line?: number
  column?: number
}

interface Entry extends SearchTarget {
  key: string
  label: string
  detail: string
  positions?: number[]
}

interface SearchEverywhereProps {
  projectPath: string
  files: string[]
  indexing: boolean
  lspReady: boolean
  onPick: (target: SearchTarget) => void
  onClose: () => void
}

function displayPath(path: string, root: string): string {
  if (root && path.startsWith(root)) {
    return path.slice(root.length).replace(/^[\\/]+/, '')
  }
  return path
}

function highlight(text: string, positions: number[]) {
  if (positions.length === 0) return text
  const marked = new Set(positions)
  return text.split('').map((char, index) =>
    marked.has(index) ? (
      <span key={index} className="qm">
        {char}
      </span>
    ) : (
      <span key={index}>{char}</span>
    ),
  )
}

// Search Everywhere: one query field over three sources. File names are ranked
// locally against the Quick Open index (no round trip), workspace symbols come
// from LSP workspace/symbol, and text comes from Go's SearchText walk. Results
// are grouped in that order and share one selection and one Enter key.
export function SearchEverywhere({
  projectPath,
  files,
  indexing,
  lspReady,
  onPick,
  onClose,
}: SearchEverywhereProps) {
  const [query, setQuery] = useState('')
  const [source, setSource] = useState<Source>('all')
  const [caseSensitive, setCaseSensitive] = useState(false)
  const [useRegex, setUseRegex] = useState(false)
  const [matches, setMatches] = useState<SearchMatch[]>([])
  const [truncated, setTruncated] = useState(false)
  const [searching, setSearching] = useState(false)
  const [error, setError] = useState('')
  const [symbols, setSymbols] = useState<Symbol[]>([])
  const [symbolsLoading, setSymbolsLoading] = useState(false)
  const [selected, setSelected] = useState(0)
  const inputRef = useRef<HTMLInputElement | null>(null)
  const selectedRef = useRef<HTMLDivElement | null>(null)
  const searchSeq = useRef(0)
  const symbolSeq = useRef(0)

  const showFiles = source === 'all' || source === 'files'
  const showSymbols = source === 'all' || source === 'symbols'
  const showText = source === 'all' || source === 'text'
  const trimmed = query.trim()

  const fileHits = useMemo(
    () => (showFiles ? rankFiles(files, query, source === 'files' ? FILE_LIMIT_FILES : FILE_LIMIT_ALL) : []),
    [showFiles, files, query, source],
  )

  useEffect(() => {
    inputRef.current?.focus()
  }, [])

  // Text source: debounced, with a sequence number so a slow response cannot
  // overwrite the results of a newer query.
  useEffect(() => {
    if (!showText) return
    const seq = ++searchSeq.current
    if (!trimmed) {
      setMatches([])
      setTruncated(false)
      setError('')
      setSearching(false)
      return
    }
    setSearching(true)
    const timer = setTimeout(() => {
      void (async () => {
        try {
          const result = await IDEService.SearchText(
            projectPath,
            query,
            caseSensitive,
            useRegex,
            '',
            MAX_MATCHES,
          )
          if (searchSeq.current !== seq) return
          setMatches(result.matches ?? [])
          setTruncated(result.truncated)
          setError('')
        } catch (e) {
          if (searchSeq.current !== seq) return
          setMatches([])
          setTruncated(false)
          setError(e instanceof Error ? e.message : String(e))
        } finally {
          if (searchSeq.current === seq) setSearching(false)
        }
      })()
    }, SEARCH_DELAY_MS)
    return () => clearTimeout(timer)
  }, [showText, query, trimmed, caseSensitive, useRegex, projectPath])

  // Symbol source: only the language server knows declarations, so the dialog
  // stays quiet until it is ready. An empty query is not sent at all.
  useEffect(() => {
    if (!showSymbols) return
    const seq = ++symbolSeq.current
    if (!trimmed || !lspReady) {
      setSymbols([])
      setSymbolsLoading(false)
      return
    }
    setSymbolsLoading(true)
    const timer = setTimeout(() => {
      void (async () => {
        try {
          const result = await IDEService.WorkspaceSymbol(trimmed)
          if (symbolSeq.current !== seq) return
          setSymbols(result ?? [])
        } catch {
          if (symbolSeq.current !== seq) return
          setSymbols([])
        } finally {
          if (symbolSeq.current === seq) setSymbolsLoading(false)
        }
      })()
    }, SEARCH_DELAY_MS)
    return () => clearTimeout(timer)
  }, [showSymbols, trimmed, lspReady, projectPath])

  const entries = useMemo<Entry[]>(() => {
    const out: Entry[] = []
    for (const hit of fileHits) {
      const base = hit.path.slice(hit.path.lastIndexOf('/') + 1)
      const dir = hit.path.slice(0, hit.path.lastIndexOf('/') + 1)
      out.push({
        kind: 'file',
        key: `file:${hit.path}`,
        label: base,
        detail: dir,
        positions: hit.positions,
        path: hit.path,
      })
    }
    const symbolCap = source === 'symbols' ? symbols.length : SYMBOL_LIMIT_ALL
    for (const symbol of symbols.slice(0, symbolCap)) {
      const location = `${displayPath(symbol.path, projectPath)}:${symbol.line + 1}`
      out.push({
        kind: 'symbol',
        key: `symbol:${symbol.path}:${symbol.line}:${symbol.column}:${symbol.name}`,
        label: symbol.name,
        detail: symbol.container ? `${symbol.container} · ${location}` : location,
        path: symbol.path,
        line: symbol.line,
        column: symbol.column,
      })
    }
    for (const match of matches) {
      out.push({
        kind: 'text',
        key: `text:${match.file}:${match.line}:${match.column}`,
        label: `${displayPath(match.file, projectPath)}:${match.line}`,
        detail: match.preview,
        // Go reports 1-based line/column; the editor is 0-based.
        path: match.file,
        line: match.line - 1,
        column: match.column - 1,
      })
    }
    return out
  }, [fileHits, symbols, matches, source, projectPath])

  useEffect(() => {
    setSelected(0)
  }, [query, source])

  useEffect(() => {
    setSelected(current => Math.min(current, Math.max(entries.length - 1, 0)))
  }, [entries.length])

  useEffect(() => {
    selectedRef.current?.scrollIntoView({ block: 'nearest' })
  }, [selected, entries.length])

  const onKeyDown = (event: React.KeyboardEvent<HTMLInputElement>) => {
    if (event.key === 'Escape') {
      event.preventDefault()
      onClose()
      return
    }
    if (event.key === 'ArrowDown') {
      event.preventDefault()
      setSelected(current => Math.min(current + 1, Math.max(entries.length - 1, 0)))
      return
    }
    if (event.key === 'ArrowUp') {
      event.preventDefault()
      setSelected(current => Math.max(current - 1, 0))
      return
    }
    if (event.key === 'Tab') {
      event.preventDefault()
      const index = SOURCE_TABS.findIndex(([name]) => name === source)
      const step = event.shiftKey ? -1 : 1
      setSource(SOURCE_TABS[(index + step + SOURCE_TABS.length) % SOURCE_TABS.length][0])
      return
    }
    if (event.key === 'Enter') {
      event.preventDefault()
      const hit = entries[selected]
      if (hit) onPick(hit)
    }
  }

  const placeholder =
    source === 'files'
      ? 'Search files by name…'
      : source === 'symbols'
        ? 'Search symbols in project…'
        : source === 'text'
          ? 'Search text in project…'
          : 'Search files, symbols and text…'

  const busy = searching || symbolsLoading
  const emptyMessage = (() => {
    if (!trimmed) {
      return source === 'files'
        ? files.length === 0
          ? 'No project files indexed'
          : indexing
            ? 'Indexing project…'
            : 'Type to search files'
        : 'Type to search files, symbols and text'
    }
    if (source === 'text' && error) return error
    if (source === 'files') return indexing ? 'Indexing project…' : 'No matching files'
    if (source === 'symbols') {
      if (!lspReady) return 'Language server is not ready'
      return symbolsLoading ? 'Searching…' : 'No matching symbols'
    }
    return busy ? 'Searching…' : 'No matches'
  })()

  return (
    <div className="quick-open-backdrop" onClick={onClose}>
      <div className="quick-open search-everywhere" onClick={event => event.stopPropagation()}>
        <div className="search-tab-row">
          {SOURCE_TABS.map(([name, label]) => (
            <button
              key={name}
              className={`search-tab${source === name ? ' active' : ''}`}
              onMouseDown={event => event.preventDefault()}
              onClick={() => setSource(name)}
            >
              {label}
            </button>
          ))}
        </div>

        <div className="search-input-row">
          <input
            ref={inputRef}
            value={query}
            onChange={event => setQuery(event.target.value)}
            onKeyDown={onKeyDown}
            placeholder={placeholder}
            spellCheck={false}
          />
          {(source === 'all' || source === 'text') && (
            <>
              <button
                className={`search-toggle${caseSensitive ? ' active' : ''}`}
                title="Case sensitive"
                aria-pressed={caseSensitive}
                onMouseDown={event => event.preventDefault()}
                onClick={() => setCaseSensitive(prev => !prev)}
              >
                Aa
              </button>
              <button
                className={`search-toggle${useRegex ? ' active' : ''}`}
                title="Regular expression"
                aria-pressed={useRegex}
                onMouseDown={event => event.preventDefault()}
                onClick={() => setUseRegex(prev => !prev)}
              >
                .*
              </button>
            </>
          )}
        </div>

        {entries.length > 0 ? (
          <div className="quick-open-list">
            {entries.map((entry, index) => (
              <Fragment key={entry.key}>
                {(index === 0 || entries[index - 1].kind !== entry.kind) && (
                  <div className="search-group">{GROUP_LABELS[entry.kind]}</div>
                )}
                <div
                  ref={index === selected ? selectedRef : undefined}
                  className={`quick-open-item search-row${index === selected ? ' active' : ''}`}
                  title={entry.path}
                  onMouseEnter={() => setSelected(index)}
                  onClick={() => onPick(entry)}
                >
                  <span className="search-kind">{entry.kind[0].toUpperCase()}</span>
                  {entry.kind === 'file' ? (
                    <span className="quick-open-name">{highlight(entry.label, entry.positions ?? [])}</span>
                  ) : (
                    <span className={`search-name${entry.kind === 'symbol' ? ' symbol' : ''}`}>
                      {entry.label}
                    </span>
                  )}
                  {entry.detail && <span className="search-detail">{entry.detail}</span>}
                </div>
              </Fragment>
            ))}
          </div>
        ) : (
          <div className="quick-open-empty">{emptyMessage}</div>
        )}

        <div className="quick-open-footer">
          <span>
            {entries.length} results
            {truncated ? ` (text limited to ${MAX_MATCHES})` : ''}
            {indexing && showFiles ? ' · indexing…' : ''}
            {busy ? ' · searching…' : ''}
          </span>
          <span>↑↓ navigate · Tab switch source · Enter open · Esc close</span>
        </div>
      </div>
    </div>
  )
}
