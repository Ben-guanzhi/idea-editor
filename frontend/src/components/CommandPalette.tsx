import { useEffect, useMemo, useRef, useState } from 'react'
import { isAvailable } from '../lib/actions'
import type { ActionDef } from '../lib/actions'
import { fuzzyMatch } from '../lib/fuzzy'

interface CommandPaletteProps {
  actions: ActionDef[]
  onRun: (action: ActionDef) => void
  onClose: () => void
}

export function CommandPalette({ actions, onRun, onClose }: CommandPaletteProps) {
  const [query, setQuery] = useState('')
  const [selected, setSelected] = useState(0)
  const inputRef = useRef<HTMLInputElement | null>(null)
  const listRef = useRef<HTMLDivElement | null>(null)

  const results = useMemo(() => {
    const term = query.trim()
    const scored: Array<{ action: ActionDef; score: number }> = []
    for (const action of actions) {
      const haystack = `${action.category ?? ''} ${action.title}`
      if (!term) {
        scored.push({ action, score: 0 })
        continue
      }
      const match = fuzzyMatch(term, haystack)
      if (match) scored.push({ action, score: match.score })
    }
    scored.sort((a, b) => {
      if (b.score !== a.score) return b.score - a.score
      return a.action.title.localeCompare(b.action.title)
    })
    return scored.slice(0, 50).map(entry => entry.action)
  }, [actions, query])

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

  const runSelected = () => {
    const action = results[selected]
    if (action && isAvailable(action)) onRun(action)
  }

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
      runSelected()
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
          placeholder="Type a command…"
          spellCheck={false}
        />
        <div className="quick-open-list" ref={listRef}>
          {results.length === 0 ? (
            <div className="quick-open-empty">No matching commands</div>
          ) : (
            results.map((action, index) => {
              const enabled = isAvailable(action)
              return (
                <div
                  key={action.id}
                  className={`quick-open-item${index === selected ? ' active' : ''}${enabled ? '' : ' disabled'}`}
                  onMouseEnter={() => setSelected(index)}
                  onClick={() => {
                    if (enabled) onRun(action)
                  }}
                >
                  <span className="cmd-title">{action.title}</span>
                  {action.category && <span className="cmd-category">{action.category}</span>}
                  {action.keybinding && <span className="cmd-key">{action.keybinding}</span>}
                </div>
              )
            })
          )}
        </div>
        <div className="quick-open-footer">
          <span>{actions.length} commands</span>
          <span>↑↓ navigate · Enter run · Esc close</span>
        </div>
      </div>
    </div>
  )
}
