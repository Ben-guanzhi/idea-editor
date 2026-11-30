import { useEffect, useMemo, useRef, useState } from 'react'
import type { CodeAction } from '../../bindings/github.com/example/idea-editor/models'

interface CodeActionMenuProps {
  title: string
  actions: CodeAction[]
  onPick: (action: CodeAction) => void
  onClose: () => void
}

// The server labels actions with kinds like "quickfix" or "refactor.extract";
// the menu shows a short, readable tag rather than the raw dotted path.
function kindLabel(kind: string | undefined): string {
  if (!kind) return 'action'
  if (kind.startsWith('quickfix')) return 'quick fix'
  if (kind.startsWith('refactor')) return 'refactor'
  if (kind.startsWith('source')) return 'source'
  return kind
}

/**
 * One popup for every code action, wherever it was asked for: the caret
 * (Alt+Enter / Ctrl+Shift+Y) or a Problems row. It is an overlay rather than a
 * panel page because the action applies to the editor position that opened it.
 */
export function CodeActionMenu({ title, actions, onPick, onClose }: CodeActionMenuProps) {
  const [query, setQuery] = useState('')
  const [index, setIndex] = useState(0)
  const listRef = useRef<HTMLUListElement | null>(null)

  const visible = useMemo(() => {
    const needle = query.trim().toLowerCase()
    if (!needle) return actions
    return actions.filter(action =>
      `${action.title} ${action.kind ?? ''}`.toLowerCase().includes(needle),
    )
  }, [actions, query])
  // Filtering can shrink the list under the caret; clamp rather than reset.
  const selected = visible.length === 0 ? -1 : Math.min(index, visible.length - 1)

  // The list owns the keyboard while it is open: arrows move, Enter applies,
  // Escape leaves everything untouched.
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.preventDefault()
        event.stopPropagation()
        onClose()
        return
      }
      if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
        event.preventDefault()
        event.stopPropagation()
        if (visible.length === 0) return
        const step = event.key === 'ArrowDown' ? 1 : -1
        setIndex(prev => ((selected < 0 ? 0 : selected) + step + visible.length) % visible.length)
        return
      }
      if (event.key === 'Enter' && selected >= 0) {
        event.preventDefault()
        event.stopPropagation()
        // A disabled action is shown so the user can read why it is missing,
        // but picking it would only fail on the server.
        if (!visible[selected].disabled) onPick(visible[selected])
      }
    }
    window.addEventListener('keydown', onKeyDown, true)
    return () => window.removeEventListener('keydown', onKeyDown, true)
  }, [visible, selected, onPick, onClose])

  useEffect(() => {
    const row = listRef.current?.querySelector(`[data-index="${selected}"]`)
    row?.scrollIntoView({ block: 'nearest' })
  }, [selected])

  return (
    <div className="code-action-overlay" onMouseDown={onClose}>
      <div className="code-action-popup" onMouseDown={event => event.stopPropagation()}>
        <div className="code-action-popup-header">
          <span className="code-action-popup-title" title={title}>
            {title}
          </span>
          <span className="code-action-popup-count">{visible.length}</span>
        </div>
        <input
          className="code-action-popup-filter"
          autoFocus
          placeholder="Filter actions…"
          value={query}
          onChange={event => setQuery(event.target.value)}
        />
        <ul className="code-action-popup-list" ref={listRef}>
          {visible.length === 0 && <li className="code-action-popup-empty">No matching actions</li>}
          {visible.map((action, at) => (
            <li
              key={`${action.title}-${at}`}
              data-index={at}
              className={`code-action-popup-item${at === selected ? ' selected' : ''}${
                action.disabled ? ' disabled' : ''
              }`}
              aria-disabled={action.disabled ? true : undefined}
              title={action.disabled?.reason || action.title}
              onMouseEnter={() => setIndex(at)}
              onClick={() => {
                if (!action.disabled) onPick(action)
              }}
            >
              <span className="code-action-popup-label">{action.title}</span>
              <span className="code-action-popup-kind">
                {action.disabled ? 'unavailable' : kindLabel(action.kind)}
              </span>
            </li>
          ))}
        </ul>
        <div className="code-action-popup-hint">↑↓ choose · Enter apply · Esc close</div>
      </div>
    </div>
  )
}
