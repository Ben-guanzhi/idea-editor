import { useEffect, useState } from 'react'
import type { FileNode } from '../../bindings/github.com/example/idea-editor/models'

interface ProjectTreeProps {
  tree: FileNode | null
  rootPath: string
  activePath: string
  dirtyPaths: Set<string>
  onOpenFile: (path: string) => void
  onNewFile: (dirPath: string) => void
  onNewFolder: (dirPath: string) => void
  onRename: (node: FileNode) => void
  onDelete: (node: FileNode) => void
  onRefresh: () => void
}

interface MenuState {
  x: number
  y: number
  node: FileNode
  isRoot: boolean
}

export function ProjectTree({
  tree,
  rootPath,
  activePath,
  dirtyPaths,
  onOpenFile,
  onNewFile,
  onNewFolder,
  onRename,
  onDelete,
  onRefresh,
}: ProjectTreeProps) {
  const [expanded, setExpanded] = useState<Set<string>>(new Set())
  const [menu, setMenu] = useState<MenuState | null>(null)

  useEffect(() => {
    setExpanded(new Set(rootPath ? [rootPath] : []))
  }, [rootPath])

  useEffect(() => {
    if (!menu) return
    const close = () => setMenu(null)
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape') setMenu(null)
    }
    window.addEventListener('click', close)
    window.addEventListener('resize', close)
    window.addEventListener('keydown', onKey)
    return () => {
      window.removeEventListener('click', close)
      window.removeEventListener('resize', close)
      window.removeEventListener('keydown', onKey)
    }
  }, [menu])

  const toggle = (path: string) => {
    setExpanded(prev => {
      const next = new Set(prev)
      if (next.has(path)) next.delete(path)
      else next.add(path)
      return next
    })
  }

  if (!tree) {
    return <div className="empty">Select a project path</div>
  }

  const action = (run: () => void) => () => {
    setMenu(null)
    run()
  }

  const renderNode = (node: FileNode, depth: number) => {
    const open = expanded.has(node.path)
    const children = node.children ?? []
    const isActive = !node.isDir && node.path === activePath
    return (
      <div key={node.path}>
        <div
          className={`tree-row ${node.isDir ? 'dir' : 'file'}${isActive ? ' active' : ''}`}
          style={{ paddingLeft: 8 + depth * 12 }}
          title={node.path}
          onClick={() => (node.isDir ? toggle(node.path) : onOpenFile(node.path))}
          onContextMenu={event => {
            event.preventDefault()
            event.stopPropagation()
            setMenu({
              x: event.clientX,
              y: event.clientY,
              node,
              isRoot: node.path === rootPath,
            })
          }}
        >
          <span className="tree-caret">{node.isDir ? (open ? '▾' : '▸') : ''}</span>
          <span className="tree-name">{node.name}</span>
          {!node.isDir && dirtyPaths.has(node.path) && <span className="tree-dirty">●</span>}
        </div>
        {node.isDir && open && children.map(child => renderNode(child, depth + 1))}
      </div>
    )
  }

  return (
    <>
      {renderNode(tree, 0)}
      {menu && (
        <div
          className="tree-menu"
          style={{ left: menu.x, top: menu.y }}
          onClick={event => event.stopPropagation()}
        >
          {menu.node.isDir ? (
            <>
              <button onClick={action(() => onNewFile(menu.node.path))}>New File…</button>
              <button onClick={action(() => onNewFolder(menu.node.path))}>New Folder…</button>
            </>
          ) : (
            <button onClick={action(() => onOpenFile(menu.node.path))}>Open</button>
          )}
          {!menu.isRoot && <button onClick={action(() => onRename(menu.node))}>Rename…</button>}
          {!menu.isRoot && (
            <button className="danger" onClick={action(() => onDelete(menu.node))}>
              Delete
            </button>
          )}
          <button onClick={action(onRefresh)}>Refresh</button>
        </div>
      )}
    </>
  )
}
