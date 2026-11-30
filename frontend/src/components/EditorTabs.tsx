import type { EditorTab } from '../hooks/useIDE'

interface EditorTabsProps {
  tabs: EditorTab[]
  activePath: string
  dirtyPaths: Set<string>
  onSelect: (path: string) => void
  onClose: (path: string) => void
  onSave: () => void
}

export function EditorTabs({
  tabs,
  activePath,
  dirtyPaths,
  onSelect,
  onClose,
  onSave,
}: EditorTabsProps) {
  const dirty = tabs.some(t => dirtyPaths.has(t.path))
  return (
    <div className="tabs">
      {tabs.map(tab => (
        <div
          key={tab.path}
          className={`tab${tab.path === activePath ? ' active' : ''}`}
          title={tab.path}
          onClick={() => onSelect(tab.path)}
        >
          <span>{tab.name}</span>
          {dirtyPaths.has(tab.path) && <span className="tab-dirty">●</span>}
          <button
            className="tab-close"
            title="Close"
            onClick={event => {
              event.stopPropagation()
              onClose(tab.path)
            }}
          >
            ×
          </button>
        </div>
      ))}
      <button className="save-btn" onClick={onSave} disabled={!dirty}>
        Save
      </button>
    </div>
  )
}
