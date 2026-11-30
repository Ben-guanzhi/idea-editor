import { useEffect, useRef } from 'react'
import type { Location } from '../../bindings/github.com/example/idea-editor/models'

interface UsagesDialogProps {
  usages: Location[]
  projectPath: string
  onOpen: (usage: Location) => void
  onClose: () => void
}

function displayPath(path: string, root: string): string {
  if (root && path.startsWith(root)) {
    return path.slice(root.length).replace(/^[\\/]+/, '')
  }
  return path
}

// Usages are references reported by the language server, so the list is a
// plain picker: clicking a row opens that file at the reported position.
export function UsagesDialog({ usages, projectPath, onOpen, onClose }: UsagesDialogProps) {
  const card = useRef<HTMLDivElement>(null)

  useEffect(() => {
    card.current?.focus()
  }, [])

  return (
    <div className="quick-open-backdrop" onClick={onClose}>
      <div
        className="quick-open usage-dialog"
        ref={card}
        tabIndex={-1}
        onClick={event => event.stopPropagation()}
        onKeyDown={event => {
          if (event.key === 'Escape') onClose()
        }}
      >
        <div className="usage-header">
          Usages <span className="usage-count">({usages.length})</span>
        </div>
        <div className="quick-open-list">
          {usages.map((usage, index) => (
            <div
              key={`${usage.path}:${usage.line}:${usage.column}:${index}`}
              className="quick-open-item usage-item"
              title={usage.path}
              onClick={() => onOpen(usage)}
            >
              <span className="usage-location">
                {displayPath(usage.path, projectPath)}:{usage.line + 1}:{usage.column + 1}
              </span>
              <span className="usage-preview">{usage.preview || ''}</span>
            </div>
          ))}
        </div>
        <div className="quick-open-footer">
          <span>Click a usage to open it</span>
          <span>Esc to close</span>
        </div>
      </div>
    </div>
  )
}
