import { useEffect, useMemo, useRef, useState } from 'react'
import CodeMirror from '@uiw/react-codemirror'
import { java } from '@codemirror/lang-java'
import { oneDark } from '@codemirror/theme-one-dark'
import { RangeSet, StateEffect, StateField } from '@codemirror/state'
import { GutterMarker, gutter, hoverTooltip } from '@codemirror/view'
import type { EditorView } from '@codemirror/view'
import * as IDEService from '../../bindings/github.com/example/idea-editor/ideservice'
import type { CompletionItem } from '../../bindings/github.com/example/idea-editor/models'
import { CompletionPopup } from './CompletionPopup'

/** Diagnostic row reduced to what the gutter needs to draw. */
export interface LineDiagnostic {
  line: number
  severity: number
  message: string
}

/**
 * 0-based caret position, reported so problem navigation can start at the caret.
 * The from/to pair is the normalized selection (both equal the caret when there
 * is none): a code action that acts on a selection needs its range, not just
 * the caret, or "extract method" has nothing to extract.
 */
export interface EditorCursor {
  line: number
  character: number
  fromLine: number
  fromCharacter: number
  toLine: number
  toCharacter: number
}

/** Open completion popup: the filtered rows plus the word range they replace. */
interface CompletionState {
  items: CompletionItem[]
  all: CompletionItem[]
  index: number
  /** Document offsets of the identifier being completed. */
  from: number
  to: number
  x: number
  y: number
}

// Tall enough for the popup before it is flipped above the caret.
const COMPLETION_MAX_HEIGHT = 240

function identifierChar(char: string): boolean {
  return /[\w$]/.test(char)
}

// LSP positions are line/character pairs in UTF-16 code units, and a JS string
// index is exactly that, so a document offset is line start + character.
function documentOffset(
  view: EditorView,
  position: { line: number; character: number },
): number | null {
  if (position.line < 0 || position.line >= view.state.doc.lines) return null
  const line = view.state.doc.line(position.line + 1)
  return line.from + Math.min(Math.max(position.character, 0), line.length)
}

interface EditorPaneProps {
  path: string
  value: string
  onChange: (value: string) => void
  // 0-based line to reveal; revealKey changes force a re-reveal of the same line.
  revealLine?: number
  revealColumn?: number
  revealKey?: number
  diagnostics: LineDiagnostic[]
  // Only ask the server for hover and completion when a session is ready.
  hoverEnabled: boolean
  completionEnabled: boolean
  onCursorChange?: (cursor: EditorCursor) => void
  onDefinition?: (line: number, character: number) => void
}

interface ViewState {
  anchor: number
  scrollTop: number
}

// Each tab mounts its own editor (keyed by path in App), so undo history stays
// per file. Cursor and scroll position survive tab switches through this cache.
const viewStates = new Map<string, ViewState>()

function severityClass(severity: number): string {
  switch (severity) {
    case 1:
      return 'error'
    case 2:
      return 'warning'
    case 3:
      return 'info'
    default:
      return 'hint'
  }
}

// One marker per line: the worst severity picks the colour, every message on
// that line becomes the tooltip.
class DiagnosticMarker extends GutterMarker {
  constructor(
    readonly severity: number,
    readonly message: string,
  ) {
    super()
  }

  eq(other: DiagnosticMarker): boolean {
    return other.severity === this.severity && other.message === this.message
  }

  toDOM(): HTMLElement {
    const el = document.createElement('span')
    el.className = `cm-diag-marker cm-diag-${severityClass(this.severity)}`
    el.title = this.message
    return el
  }
}

const setLineMarkers = StateEffect.define<RangeSet<GutterMarker>>()

// Markers are remapped through document changes, so they stay on their line
// while the user types until the server publishes a fresh batch.
const lineMarkerField = StateField.define<RangeSet<GutterMarker>>({
  create: () => RangeSet.empty,
  update(markers, tr) {
    markers = markers.map(tr.changes)
    for (const effect of tr.effects) {
      if (effect.is(setLineMarkers)) markers = effect.value
    }
    return markers
  },
})

const diagnosticGutter = gutter({
  class: 'cm-diag-gutter',
  markers: view => view.state.field(lineMarkerField),
})

// jdtls returns markdown with fenced code blocks; render code as <pre> and the
// rest as plain text (textContent keeps server content from becoming HTML).
function renderHover(text: string): HTMLElement {
  const dom = document.createElement('div')
  dom.className = 'cm-hover'
  const parts = text.split('```')
  parts.forEach((part, index) => {
    const body = part.trim()
    if (!body) return
    if (index % 2 === 1) {
      const pre = document.createElement('pre')
      pre.className = 'cm-hover-code'
      pre.textContent = body.replace(/^[a-zA-Z0-9+#-]*\n/, '')
      dom.appendChild(pre)
    } else {
      const doc = document.createElement('div')
      doc.className = 'cm-hover-doc'
      doc.textContent = body
      dom.appendChild(doc)
    }
  })
  return dom
}

// Hovering asks the server for docs at the caret position. Failures (no
// session, empty result) simply show no tooltip.
function hoverExtension(path: string) {
  return hoverTooltip(
    async (view, pos) => {
      const line = view.state.doc.lineAt(pos)
      let text = ''
      try {
        text = await IDEService.Hover(path, line.number - 1, pos - line.from)
      } catch {
        return null
      }
      if (!text.trim()) return null
      return {
        pos: line.from,
        end: line.to,
        above: true,
        create: () => ({ dom: renderHover(text) }),
      }
    },
    { hoverTime: 250 },
  )
}

export function EditorPane({
  path,
  value,
  onChange,
  revealLine,
  revealColumn,
  revealKey,
  diagnostics,
  hoverEnabled,
  completionEnabled,
  onCursorChange,
  onDefinition,
}: EditorPaneProps) {
  const viewRef = useRef<EditorView | null>(null)
  const containerRef = useRef<HTMLDivElement | null>(null)
  const [ready, setReady] = useState(false)
  const [completion, setCompletion] = useState<CompletionState | null>(null)
  // Keyboard handlers read the newest popup without being rebuilt on each edit.
  const completionRef = useRef<CompletionState | null>(null)
  completionRef.current = completion
  const completionSeq = useRef(0)
  const extension = path.toLowerCase().split('.').pop() ?? ''
  const extensions = useMemo(
    () => [
      ...(extension === 'java' ? [java()] : []),
      lineMarkerField,
      diagnosticGutter,
      ...(hoverEnabled ? [hoverExtension(path)] : []),
    ],
    [extension, hoverEnabled, path],
  )

  const reportCursor = (view: EditorView) => {
    const range = view.state.selection.main
    const headLine = view.state.doc.lineAt(range.head)
    const from = Math.min(range.from, range.to)
    const to = Math.max(range.from, range.to)
    const fromLine = view.state.doc.lineAt(from)
    const toLine = view.state.doc.lineAt(to)
    onCursorChange?.({
      line: headLine.number - 1,
      character: range.head - headLine.from,
      fromLine: fromLine.number - 1,
      fromCharacter: from - fromLine.from,
      toLine: toLine.number - 1,
      toCharacter: to - toLine.from,
    })
  }

  // Ctrl+Space: ask the server for candidates at the caret and anchor the list
  // under the identifier being typed. A late answer for a moved caret is dropped.
  const openCompletion = async () => {
    const view = viewRef.current
    if (!view || !completionEnabled) return
    const head = view.state.selection.main.head
    const line = view.state.doc.lineAt(head)
    let from = head
    while (from > line.from && identifierChar(view.state.doc.sliceString(from - 1, from))) from -= 1
    const seq = ++completionSeq.current
    try {
      const items = await IDEService.Completion(path, line.number - 1, head - line.from)
      if (seq !== completionSeq.current) return
      const current = viewRef.current
      if (!current || current.state.selection.main.head !== head) return
      if (!items || items.length === 0) return
      const coords = current.coordsAtPos(from)
      const box = containerRef.current?.getBoundingClientRect()
      if (!coords || !box) return
      const below = coords.bottom - box.top + 4
      const above = coords.top - box.top - COMPLETION_MAX_HEIGHT - 4
      const y = below + COMPLETION_MAX_HEIGHT <= box.height || above < 0 ? below : above
      setCompletion({
        items,
        all: items,
        index: 0,
        from,
        to: head,
        x: Math.max(0, coords.left - box.left),
        y: Math.max(0, y),
      })
    } catch {
      // No session or no candidates: Ctrl+Space simply leaves the buffer alone.
    }
  }

  // Accepting replaces the typed prefix with the item's insert text and, when
  // the server sent additionalTextEdits, adds the import the candidate needs.
  // Both go into one transaction: CodeMirror maps the caret through the change
  // set, so it ends up after the inserted text even when an import shifted the
  // line it sits on.
  const acceptCompletion = (state: CompletionState, index: number) => {
    const view = viewRef.current
    const item = state.items[index]
    if (!view || !item) return
    const text = item.insertText || item.label
    const changes: { from: number; to: number; insert: string }[] = []
    for (const extraEdit of item.extraEdits ?? []) {
      const from = documentOffset(view, extraEdit.range.start)
      const to = documentOffset(view, extraEdit.range.end)
      if (from === null || to === null || from > to) continue
      changes.push({ from, to, insert: extraEdit.newText })
    }
    changes.push({ from: state.from, to: state.to, insert: text })
    // The change set must be sorted by position; the insert above is generally
    // last but an import usually sits near the top of the file.
    changes.sort((a, b) => a.from - b.from || a.to - b.to)
    view.dispatch({ changes, scrollIntoView: true })
    setCompletion(null)
    view.focus()
  }

  // Typing while the list is open narrows it locally; leaving the word closes it.
  useEffect(() => {
    const state = completionRef.current
    const view = viewRef.current
    if (!state || !view) return
    const head = view.state.selection.main.head
    if (head < state.from) {
      setCompletion(null)
      return
    }
    const typed = view.state.doc.sliceString(state.from, head)
    if (!/^[\w$]*$/.test(typed)) {
      setCompletion(null)
      return
    }
    const needle = typed.toLowerCase()
    const items = needle
      ? state.all.filter(item => item.label.toLowerCase().includes(needle))
      : state.all
    if (items.length === 0) {
      setCompletion(null)
      return
    }
    setCompletion({ ...state, items, to: head, index: Math.min(state.index, items.length - 1) })
  }, [value])

  // The popup never takes focus: the editor's capture handler consumes the keys
  // it owns and lets everything else type normally.
  const onKeyDownCapture = (event: React.KeyboardEvent<HTMLDivElement>) => {
    const state = completionRef.current
    if (!state) {
      if ((event.ctrlKey || event.metaKey) && (event.key === ' ' || event.key === 'Spacebar')) {
        event.preventDefault()
        event.stopPropagation()
        void openCompletion()
      }
      return
    }
    if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      event.preventDefault()
      event.stopPropagation()
      const step = event.key === 'ArrowDown' ? 1 : -1
      setCompletion(prev => {
        if (!prev) return prev
        const count = prev.items.length
        return { ...prev, index: (prev.index + step + count) % count }
      })
      return
    }
    if (event.key === 'Enter' || event.key === 'Tab') {
      event.preventDefault()
      event.stopPropagation()
      acceptCompletion(state, state.index)
      return
    }
    if (event.key === 'Escape') {
      event.preventDefault()
      event.stopPropagation()
      setCompletion(null)
    }
  }

  // Remember where the caret was when this tab is replaced by another one.
  useEffect(() => {
    return () => {
      const view = viewRef.current
      if (!view) return
      viewStates.set(path, {
        anchor: view.state.selection.main.anchor,
        scrollTop: view.scrollDOM.scrollTop,
      })
      viewRef.current = null
    }
  }, [path])

  // Jump to a diagnostic line once the editor is mounted for this tab.
  useEffect(() => {
    const view = viewRef.current
    if (!ready || !view || revealLine === undefined) return
    const lineNo = Math.min(Math.max(revealLine + 1, 1), view.state.doc.lines)
    const line = view.state.doc.line(lineNo)
    const column = Math.min(Math.max(revealColumn ?? 0, 0), line.length)
    view.dispatch({ selection: { anchor: line.from + column }, scrollIntoView: true })
    view.focus()
  }, [ready, revealLine, revealColumn, revealKey])

  // Paint the current problems into the gutter next to their lines.
  useEffect(() => {
    const view = viewRef.current
    if (!ready || !view) return
    const doc = view.state.doc
    const byLine = new Map<number, LineDiagnostic[]>()
    for (const diagnostic of diagnostics) {
      if (diagnostic.line < 0 || diagnostic.line >= doc.lines) continue
      const list = byLine.get(diagnostic.line)
      if (list) list.push(diagnostic)
      else byLine.set(diagnostic.line, [diagnostic])
    }
    // Build diagnostic ranges for gutter markers
    const ranges = [...byLine.entries()].map(([line, items]) => {
      const worst = items.reduce((a, b) => (b.severity < a.severity ? b : a))
      const message = items.map(item => item.message).join('\n')
      return new DiagnosticMarker(worst.severity, message).range(doc.line(line + 1).from)
    })
    view.dispatch({ effects: setLineMarkers.of(RangeSet.of(ranges, true)) })
  }, [ready, diagnostics])

  return (
    <div
      className="editor"
      ref={containerRef}
      onKeyDownCapture={onKeyDownCapture}
      onMouseDownCapture={event => {
        // A click outside the list dismisses it; a click on a row is the pick.
        const target = event.target instanceof HTMLElement ? event.target : null
        if (completionRef.current && !target?.closest('.completion-popup')) setCompletion(null)
        // Ctrl+Click jumps to the declaration, like IDEA. Capture the event so
        // the editor does not treat it as a normal caret placement first.
        if (event.button !== 0 || !(event.ctrlKey || event.metaKey) || !onDefinition) return
        const view = viewRef.current
        if (!view) return
        const pos = view.posAtCoords({ x: event.clientX, y: event.clientY })
        if (pos == null) return
        event.preventDefault()
        const line = view.state.doc.lineAt(pos)
        onDefinition(line.number - 1, pos - line.from)
      }}
    >
      <CodeMirror
        value={value}
        height="100%"
        theme={oneDark}
        extensions={extensions}
        onChange={onChange}
        onUpdate={update => {
          if (!update.selectionSet && !update.docChanged) return
          reportCursor(update.view)
        }}
        basicSetup={{
          lineNumbers: true,
          foldGutter: true,
          highlightActiveLine: true,
          autocompletion: false,
        }}
        onCreateEditor={view => {
          viewRef.current = view
          setReady(true)
          reportCursor(view)
          const saved = viewStates.get(path)
          if (!saved) return
          const anchor = Math.min(saved.anchor, view.state.doc.length)
          view.dispatch({ selection: { anchor } })
          view.scrollDOM.scrollTop = saved.scrollTop
        }}
      />
      {completion && (
        <CompletionPopup
          items={completion.items}
          selected={completion.index}
          x={completion.x}
          y={completion.y}
          onHover={index => setCompletion(prev => (prev ? { ...prev, index } : prev))}
          onPick={index => acceptCompletion(completion, index)}
        />
      )}
    </div>
  )
}
