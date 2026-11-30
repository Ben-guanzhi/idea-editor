import { useMemo, useState } from 'react'
import type { Problem } from '../hooks/useIDE'

type Filter = 'all' | 'error' | 'warning'

interface ProblemsPanelProps {
  problems: Problem[]
  activePath?: string
  onOpen: (path: string, line: number) => void
  // Opens the shared code-action menu for one problem, at its line.
  onCodeActions: (problem: Problem) => void
}

function severityLabel(severity: number): string {
  switch (severity) {
    case 1: return 'error'
    case 2: return 'warning'
    case 3: return 'info'
    default: return 'hint'
  }
}

function isError(problem: Problem): boolean {
  return problem.severity === 1
}

function isWarning(problem: Problem): boolean {
  return problem.severity === 2
}

function baseName(path: string): string {
  const parts = path.split(/[\\/]/)
  return parts[parts.length - 1] || path
}

function parentDir(path: string): string {
  const index = Math.max(path.lastIndexOf('\\'), path.lastIndexOf('/'))
  return index > 0 ? path.slice(0, index) : ''
}

// Problems groups diagnostics pushed by the language server by file, so a file
// with six errors reads as one entry instead of six rows. The file currently
// open is listed first; clicking a row opens that file at the reported line,
// and the wrench asks the editor for the actions available there.
export function ProblemsPanel({ problems, activePath, onOpen, onCodeActions }: ProblemsPanelProps) {
  const [filter, setFilter] = useState<Filter>('all')
  const [collapsed, setCollapsed] = useState<Set<string>>(() => new Set())

  const errors = problems.filter(isError).length
  const warnings = problems.filter(isWarning).length

  const groups = useMemo(() => {
    const visible = problems.filter(problem =>
      filter === 'all' ? true : filter === 'error' ? isError(problem) : isWarning(problem),
    )
    const byPath = new Map<string, Problem[]>()
    for (const problem of visible) {
      const list = byPath.get(problem.path)
      if (list) list.push(problem)
      else byPath.set(problem.path, [problem])
    }
    const result = [...byPath.entries()].map(([path, items]) => ({
      path,
      items: [...items].sort((a, b) => a.line === b.line ? a.severity - b.severity : a.line - b.line),
    }))
    result.sort((a, b) => {
      if (a.path === activePath && b.path !== activePath) return -1
      if (b.path === activePath && a.path !== activePath) return 1
      return a.path.localeCompare(b.path)
    })
    return result
  }, [problems, filter, activePath])

  const toggle = (path: string) => {
    setCollapsed(prev => {
      const next = new Set(prev)
      if (next.has(path)) next.delete(path)
      else next.add(path)
      return next
    })
  }

  if (problems.length === 0) {
    return (
      <div className="problems-panel">
        <p className="panel-hint">
          No problems reported. Start the language server to collect diagnostics.
        </p>
      </div>
    )
  }

  return (
    <div className="problems-panel">
      <div className="problems-toolbar">
        <span className="problems-count">
          {problems.length} problem{problems.length === 1 ? '' : 's'} in {groups.length} file
          {groups.length === 1 ? '' : 's'}
        </span>
        <div className="problems-filters">
          <button className={filter === 'all' ? 'active' : ''} onClick={() => setFilter('all')}>
            All
          </button>
          <button
            className={filter === 'error' ? 'active' : ''}
            onClick={() => setFilter('error')}
            disabled={errors === 0}
          >
            Errors {errors}
          </button>
          <button
            className={filter === 'warning' ? 'active' : ''}
            onClick={() => setFilter('warning')}
            disabled={warnings === 0}
          >
            Warnings {warnings}
          </button>
        </div>
      </div>

      {groups.length === 0 && <p className="panel-hint">No problems match this filter.</p>}

      {groups.map(group => {
        const expanded = !collapsed.has(group.path)
        const groupErrors = group.items.filter(isError).length
        const groupWarnings = group.items.filter(isWarning).length
        return (
          <div className="problem-group" key={group.path}>
            <button
              className="problem-group-header"
              title={group.path}
              onClick={() => toggle(group.path)}
            >
              <span className="problem-caret">{expanded ? '▾' : '▸'}</span>
              <span className="problem-group-file">{baseName(group.path)}</span>
              <span className="problem-group-path">{parentDir(group.path)}</span>
              <span className="problem-group-counts">
                {groupErrors > 0 && <span className="problem-count-error">{groupErrors}E</span>}
                {groupWarnings > 0 && (
                  <span className="problem-count-warning">{groupWarnings}W</span>
                )}
              </span>
            </button>
            {expanded && (
              <ul className="problems-list">
                {group.items.map(problem => (
                  <li
                    key={`${problem.uri}:${problem.line}:${problem.column}:${problem.message}`}
                    className={`problem problem-${severityLabel(problem.severity)}`}
                    title={problem.message}
                    onClick={() => onOpen(problem.path, problem.line)}
                  >
                    <span className="problem-severity">
                      {problem.severity === 1 ? '⨯' : problem.severity === 2 ? '!' : 'i'}
                    </span>
                    <span className="problem-line">{problem.line + 1}</span>
                    <span className="problem-message">{problem.message}</span>
                    <button
                      className="problem-code-action"
                      title="Show code actions for this problem (Ctrl+Shift+Y)"
                      onClick={event => {
                        // The row also navigates; this button must not.
                        event.stopPropagation()
                        onCodeActions(problem)
                      }}
                    >
                      🔧
                    </button>
                  </li>
                ))}
              </ul>
            )}
          </div>
        )
      })}
    </div>
  )
}
