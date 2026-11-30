import { useEffect, useState } from 'react'
import * as IDEService from '../../bindings/github.com/example/idea-editor/ideservice'
import type { GitFileChange } from '../../bindings/github.com/example/idea-editor/models'
import { diffLineClass } from '../lib/diff'

interface GitPanelProps {
  repo: string
  isRepo: boolean
  branch: string
  files: GitFileChange[]
  commitMessage: string
  onCommitMessageChange: (value: string) => void
  onRefresh: () => void
  onStage: (paths: string[]) => void
  onUnstage: (paths: string[]) => void
  onCommit: () => void
  onClose: () => void
}

interface DiffState {
  path: string
  staged: boolean
  text: string
  loading?: boolean
  error?: string
  untracked?: boolean
}

function statusCode(change: GitFileChange, staged: boolean): string {
  if (change.conflicted) return '!'
  if (staged) return change.indexStatus
  if (change.untracked) return 'U'
  return change.worktreeStatus
}

export function GitPanel({
  repo,
  isRepo,
  branch,
  files,
  commitMessage,
  onCommitMessageChange,
  onRefresh,
  onStage,
  onUnstage,
  onCommit,
  onClose,
}: GitPanelProps) {
  const [selected, setSelected] = useState<Set<string>>(new Set())
  const [diff, setDiff] = useState<DiffState | null>(null)

  const staged = files.filter(f => f.indexStatus !== ' ' && f.indexStatus !== '?')
  const unstaged = files.filter(f => f.untracked || f.worktreeStatus !== ' ' || f.conflicted)

  // Drop selections whose file disappeared after a refresh.
  useEffect(() => {
    setSelected(prev => {
      const valid = new Set<string>()
      for (const key of prev) {
        const [side, ...rest] = key.split(':')
        const path = rest.join(':')
        const list = side === 's' ? staged : unstaged
        if (list.some(change => change.path === path)) valid.add(key)
      }
      return valid.size === prev.size ? prev : valid
    })
  }, [files])

  const toggle = (key: string) => {
    setSelected(prev => {
      const next = new Set(prev)
      if (next.has(key)) next.delete(key)
      else next.add(key)
      return next
    })
  }

  const selectedPaths = (side: 's' | 'u') =>
    Array.from(selected)
      .filter(key => key.startsWith(`${side}:`))
      .map(key => key.slice(2))

  const loadDiff = async (change: GitFileChange, stagedSide: boolean) => {
    if (!stagedSide && change.untracked) {
      setDiff({ path: change.path, staged: stagedSide, text: '', untracked: true })
      return
    }
    setDiff({ path: change.path, staged: stagedSide, text: '', loading: true })
    try {
      const text = await IDEService.GitDiff(repo, change.path, stagedSide)
      setDiff({ path: change.path, staged: stagedSide, text })
    } catch (e) {
      setDiff({
        path: change.path,
        staged: stagedSide,
        text: '',
        error: e instanceof Error ? e.message : String(e),
      })
    }
  }

  const renderRow = (change: GitFileChange, stagedSide: boolean) => {
    const key = `${stagedSide ? 's' : 'u'}:${change.path}`
    const code = statusCode(change, stagedSide)
    return (
      <div
        key={key}
        className={`git-file${selected.has(key) ? ' selected' : ''}`}
        onClick={() => toggle(key)}
        onDoubleClick={() => void loadDiff(change, stagedSide)}
        title={`${change.path}\nDouble-click for diff`}
      >
        <span className={`git-code ${code === '!' ? 'code-conflict' : `code-${code}`}`}>{code}</span>
        <span className="git-path">{change.path}</span>
        {change.origPath && <span className="git-orig">← {change.origPath}</span>}
      </div>
    )
  }

  if (!isRepo) {
    return (
      <div className="git-panel">
        <p className="panel-hint">
          {repo ? 'This project is not a git repository.' : 'Open a project to see its git status.'}
        </p>
      </div>
    )
  }

  return (
    <div className="git-panel">
      <div className="git-branch" title="Current branch">
        {branch || 'HEAD'}
      </div>

      <div className="git-section">
        <div className="section-title">
          Staged changes <span className="git-count">{staged.length}</span>
        </div>
        <div className="git-list">
          {staged.length === 0 ? (
            <div className="git-empty">Nothing staged</div>
          ) : (
            staged.map(change => renderRow(change, true))
          )}
        </div>
        <div className="git-actions">
          <button
            disabled={selectedPaths('s').length === 0}
            onClick={() => {
              onUnstage(selectedPaths('s'))
              setSelected(new Set())
            }}
          >
            Unstage selected
          </button>
        </div>
      </div>

      <div className="git-section">
        <div className="section-title">
          Changes <span className="git-count">{unstaged.length}</span>
        </div>
        <div className="git-list">
          {unstaged.length === 0 ? (
            <div className="git-empty">Working tree clean</div>
          ) : (
            unstaged.map(change => renderRow(change, false))
          )}
        </div>
        <div className="git-actions">
          <button
            disabled={selectedPaths('u').length === 0}
            onClick={() => {
              onStage(selectedPaths('u'))
              setSelected(new Set())
            }}
          >
            Stage selected
          </button>
          <button onClick={() => onStage(unstaged.map(c => c.path))}>Stage all</button>
          <button onClick={onRefresh}>Refresh</button>
        </div>
      </div>

      <div className="commit-box">
        <input
          value={commitMessage}
          onChange={e => onCommitMessageChange(e.target.value)}
          placeholder="Commit message"
          onKeyDown={event => {
            if (event.key === 'Enter' && (event.ctrlKey || event.metaKey)) onCommit()
          }}
        />
        <button onClick={onCommit} disabled={staged.length === 0 || !commitMessage.trim()}>
          Commit
        </button>
        <button onClick={onClose}>Close</button>
      </div>
      <p className="panel-hint">
        Commits only what is staged. Double-click a file to see its diff.
      </p>

      {diff && (
        <div className="modal-backdrop" onClick={() => setDiff(null)}>
          <div className="diff-modal" onClick={event => event.stopPropagation()}>
            <div className="diff-header">
              <span className="diff-path" title={diff.path}>
                {diff.path}
              </span>
              <div className="diff-actions">
                <button
                  className={diff.staged ? '' : 'active'}
                  onClick={() => {
                    const change = files.find(f => f.path === diff.path)
                    if (change) void loadDiff(change, false)
                  }}
                >
                  Working tree
                </button>
                <button
                  className={diff.staged ? 'active' : ''}
                  onClick={() => {
                    const change = files.find(f => f.path === diff.path)
                    if (change) void loadDiff(change, true)
                  }}
                >
                  Staged
                </button>
                <button onClick={() => setDiff(null)}>Close</button>
              </div>
            </div>
            <div className="diff-body">
              {diff.loading ? (
                <p className="panel-hint">Loading diff…</p>
              ) : diff.untracked ? (
                <p className="panel-hint">Untracked file: stage it to see a diff.</p>
              ) : diff.error ? (
                <p className="panel-error">{diff.error}</p>
              ) : diff.text.trim() ? (
                diff.text.split('\n').map((line, index) => (
                  <div key={index} className={diffLineClass(line)}>
                    {line || ' '}
                  </div>
                ))
              ) : (
                <p className="panel-hint">No changes for this side.</p>
              )}
            </div>
          </div>
        </div>
      )}
    </div>
  )
}
