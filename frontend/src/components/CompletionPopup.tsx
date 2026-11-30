import { useEffect, useRef } from 'react'
import type { CompletionItem } from '../../bindings/github.com/example/idea-editor/models'

interface CompletionPopupProps {
  items: CompletionItem[]
  selected: number
  x: number
  y: number
  onPick: (index: number) => void
  onHover: (index: number) => void
}

// Caret-anchored completion list. The editor keeps keyboard focus, so this only
// renders and reports clicks; Ctrl+Space, arrows, Enter/Tab and Escape are
// handled by EditorPane's capture handler. Rows reuse the Search Everywhere
// styles so both lists look and behave the same.
export function CompletionPopup({ items, selected, x, y, onPick, onHover }: CompletionPopupProps) {
  const selectedRef = useRef<HTMLDivElement | null>(null)

  useEffect(() => {
    selectedRef.current?.scrollIntoView({ block: 'nearest' })
  }, [selected, items])

  return (
    <div
      className="completion-popup"
      style={{ left: x, top: y }}
      onMouseDown={event => event.preventDefault()}
    >
      {items.map((item, index) => (
        <div
          key={`${item.label}:${index}`}
          ref={index === selected ? selectedRef : undefined}
          className={`quick-open-item search-row${index === selected ? ' active' : ''}`}
          title={item.insertText || item.label}
          onMouseEnter={() => onHover(index)}
          onClick={() => onPick(index)}
        >
          <span className="search-kind">{item.kind ? item.kind[0] : '·'}</span>
          <span className="search-name symbol">{item.label}</span>
          {(item.container || item.detail) && (
            <span className="search-detail">
              {item.container ? `${item.container}${item.detail ? ` · ${item.detail}` : ''}` : item.detail}
            </span>
          )}
        </div>
      ))}
      <div className="completion-hint">
        {items.length} items · ↑↓ navigate · Enter insert · Esc close
      </div>
    </div>
  )
}
