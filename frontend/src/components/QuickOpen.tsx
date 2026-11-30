import { useEffect, useMemo, useRef, useState } from 'react'
import { rankFiles } from '../lib/fuzzy'

interface QuickOpenProps {
  files: string[]
  indexing: boolean
  truncated: boolean
  onPick: (relativePath: string) => void
  onClose: () => void
}

function highlight(path: string, positions: number[]) {
  if (positions.length === 0) return path
  const marked = new Set(positions)
  return path
    .split('')
    .map((char, index) =>
      marked.has(index) ? (
        <span key={index} className="qm">
          {char}
        </span>
      ) : (
        <span key={index}>{char}</span>
      ),
    )
}

export function QuickOpen({ files, indexing, truncated, onPick, onClose }: QuickOpenProps) {
  const [query, setQuery] = useState('')
  const [selected, setSelected] = useState(0)
  const inputRef = useRef<HTMLInputElement | null>(null)
  const listRef = useRef<HTMLDivElement | null>(null)

  const results = useMemo(() => rankFiles(files, query), [files, query])

  useEffect(() => {
    inputRef.current?.focus()
  }, [])

  useEffect(() => {
    setSelected(0)
  }, [query])

  useEffect(() => {
    const item = listRef.current?.children[selected] as HTMLElement | undefined
    item?.scrollIntoView({ block: 'nearest' })
  }, [selected, results.length])

  const onKeyDown = (event: React.KeyboardEvent<HTMLInputElement>) => {
    if (event.key === 'Escape') {
      event.preventDefault()
      onClose()
      return
    }
    if (event.key === 'ArrowDown') {
      event.preventDefault()
      setSelected(current => Math.min(current + 1, results.length - 1))
      return
    }
    if (event.key === 'ArrowUp') {
      event.preventDefault()
      setSelected(current => Math.max(current - 1, 0))
      return
    }
    if (event.key === 'Enter') {
      event.preventDefault()
      const hit = results[selected]
      if (hit) onPick(hit.path)
    }
  }

  return (
    <div className="quick-open-backdrop" onClick={onClose}>
      <div className="quick-open" onClick={event => event.stopPropagation()}>
        <input
          ref={inputRef}
          value={query}
          onChange={event => setQuery(event.target.value)}
          onKeyDown={onKeyDown}
          placeholder="Search files by name…"
          spellCheck={false}
        />
        {results.length > 0 ? (
          <div className="quick-open-list" ref={listRef}>
            {results.map((hit, index) => {
              const base = hit.path.slice(hit.path.lastIndexOf('/') + 1)
              const dir = hit.path.slice(0, hit.path.lastIndexOf('/') + 1)
              return (
                <div
                  key={hit.path}
                  className={`quick-open-item${index === selected ? ' active' : ''}`}
                  onMouseEnter={() => setSelected(index)}
                  onClick={() => onPick(hit.path)}
                >
                  <span className="quick-open-name">{highlight(base, hit.positions)}</span>
                  {dir && <span className="quick-open-dir">{dir}</span>}
                </div>
              )
            })}
          </div>
        ) : (
          <div className="quick-open-empty">
            {indexing ? 'Indexing project…' : files.length === 0 ? 'No project files indexed' : 'No matching files'}
          </div>
        )}
        <div className="quick-open-footer">
          <span>
            {files.length} files
            {truncated ? ' (truncated)' : ''}
            {indexing ? ' · building index…' : ''}
          </span>
          <span>↑↓ navigate · Enter open · Esc close</span>
        </div>
      </div>
    </div>
  )
}
