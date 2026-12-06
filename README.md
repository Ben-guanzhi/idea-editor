# idea-editor

A lightweight IntelliJ IDEA-style desktop editor (MVP) built with Wails v3 (Go + React/TypeScript), targeting Java/Spring Boot projects with IDEA-style Git operations.

## Features (MVP)

- IDEA-style three-pane layout: Project tool window, editor with tabs, Git tool window.
- File tree browsing over the real filesystem, tabbed editing with unsaved-change markers, and `Ctrl+S` save (CodeMirror + Java syntax highlighting).
- Project tree context menu: new file / new folder / rename / delete / refresh.
- Command palette (`Ctrl+Shift+P`) backed by a single action registry, with `Ctrl+P` Go to File, `Ctrl+S` save, `Ctrl+W` close tab, `Ctrl+O` open project, `Ctrl+B` toggle tool window.
- Quick Open (`Ctrl+P`): fuzzy file search over an index built once per project.
- Open-project dialog plus a five-entry recent-projects list that is restored on launch.
- Unsaved-changes guards when closing a tab, switching projects or closing the window, and a 2 MiB / binary guard on file open.
- Spring Boot project generator (Maven + Spring Boot skeleton).
- Local history (`Ctrl+Shift+H`): each save keeps the replaced content outside the project, so you can diff a snapshot against the current buffer and restore it in one step (works without git).
- Git tool window: structured status (branch + per-file index/worktree state), multi-select partial staging, working-tree/staged diff viewer, and commit of staged changes.
- Git operations: status, stage/unstage/discard, commit, log, branches (create/checkout/delete), fetch/pull/push, stash, rebase/merge abort, cherry-pick.

## Roadmap

See [PLAN.md](PLAN.md) for the current capability matrix, gaps versus
[openidea](https://github.com/l0ng-ai/openidea) and
[Lithe-IDEA](https://github.com/1lck/Lithe-IDEA), and the M1–M5 milestones.
The engineering rules behind that plan live in
[`.agents/skills/idea-editor-evolution/SKILL.md`](.agents/skills/idea-editor-evolution/SKILL.md).

## Development

```bash
# frontend
cd frontend && npm install && npm run dev

# desktop (requires Wails v3 + WebView2 runtime)
wails3 dev

# build
wails3 build
```

## Build, test, boundary gate

All commands run from the repository root (verified 2026-12-05; the
`build/ios` package fails `go build ./...` on non-iOS hosts — a wails
scaffold quirk, tracked in `docs/BASELINE-2026-12-05.md`; `wails build` is
unaffected):

```bash
go build .                 # application package (PASS)
go vet ./...               # PASS
go test -count=1 ./...     # unit + characterization + boundary gate (PASS)
go test -count=1 -run TestBoundary .  # boundary gate alone: dependency
                           # direction, no cross-product imports, no local
                           # replace; any violation exits non-zero
GOWORK=off go build . && GOWORK=off go test -count=1 ./...   # standalone mode
```

> `-count=1` is **not optional** for a gate: with a cached result `go test` can
> exit 0 even for a failing run, which silently defeats the check (found by the
> 2026-12-06 audit, defect D1).

`wails3 task check` runs the same suite through the Taskfile.

Two prerequisites worth knowing:

- **Build the frontend first.** `main.go` embeds `frontend/dist`
  (`//go:embed all:frontend/dist`), so `cd frontend && npm ci && npm run build`
  must run before a plain `go build` on a fresh clone.
- **Pin the toolchain for vulnerability scans.** `GOWORK=off` builds resolve
  `go 1.26.0` from `go.mod` and fall back to the base toolchain, which on this
  machine is go1.27.1 — that release carries 11 already-fixed standard-library
  advisories. `GOTOOLCHAIN=go1.27.4 govulncheck ./...` reports no
  vulnerabilities, while the default toolchain reports exit 3. (Workspace mode
  picks 1.27.4 up from `go.work`.)

Dependency direction: `main.go` (transport/cmd) → `internal/app` →
`internal/domain`; adapters in `internal/adapters` implement the app ports and
are wired in `main.go` only. The gate is enforced by `go test`, not by memory.

## Notes

- The LSP client runs a real session: it starts automatically when a project opens, performs the initialize/initialized handshake and reports `initializing → ready` (or `error`) in the status bar. Server-initiated requests (`workspace/configuration`, capability registration, progress creation) are answered, every request has a timeout plus `$/cancelRequest`, and `$/progress` / `language/status` messages show up in the status bar while jdtls imports the build model. The server is not assumed to be installed: on start the app looks for a Java 25+ runtime (`JAVA_HOME`, then `PATH`, then its own downloads, then the usual install folders) and for a jdtls distribution, downloads whichever is missing from Adoptium / Eclipse into `<user config>/idea-editor/servers/`, gives each project root its own jdtls workspace directory and launches the server as `java -jar …/org.eclipse.equinox.launcher_*.jar -configuration <config copy> -data <workspace>`. Preparation runs in the background with progress in the status bar; when a download fails the status bar shows an actionable hint and a **Download JDK + jdtls** button rather than staying silent, and a failed start reports the tail of the server's stderr.
- Open buffers stay in sync with the server (`didOpen` / debounced full `didChange` / `didSave` / `didClose`), so diagnostics, hover and completion are computed against what is actually in the editor rather than the last saved file. `textDocument/publishDiagnostics` notifications feed the Problems tool window, which groups by file, puts the current file first, filters by severity, drops batches from an older document version and opens a row at its line. The open file's diagnostics also appear in the editor gutter (worst severity per line, all messages in the tooltip), and the status bar keeps a clickable `N errors, M warnings` counter: `F2` / `Shift+F2` cycle through problems (open file first, one stop per line, wrapping around) and clicking the counter jumps to the next problem while opening the Problems tool window. Hovering a symbol asks the server for its documentation at the real caret position and shows it in an editor tooltip (no requests are made while the session is stopped or initializing); F2 / Shift+F2 start from the caret when there is no earlier jump to continue from. `Ctrl+Click` and `F12` ask the server for the definition and open it at the target line/column, and `Alt+Left` walks back through the last 50 jumps (cleared when the project changes). `Alt+F7` lists usages from `textDocument/references` in a picker showing each file position and source line; picking one jumps there and joins the same back stack. `Ctrl+Shift+F` opens Search Everywhere, one dialog over three sources with All / Files / Symbols / Text tabs (`Tab` cycles them). File names are ranked locally against the Quick Open index and highlighted, symbols come from LSP `workspace/symbol` once the session is ready, and text hits come from the Go `SearchText` backend after a 250ms debounce with case-sensitive and regex toggles. Results are grouped Files → Symbols → Text, share one selection and Enter key, and every jump joins the back stack. `Ctrl+Space` asks the language server for `textDocument/completion` at the caret and shows the candidates in a popup anchored under the identifier being typed; `↑↓` wraps through the list, `Enter` or `Tab` inserts the selected item (its `textEdit.newText`, else `insertText`, else the label), `Esc` dismisses it, and typing further filters the list locally until the cursor leaves the word. Snippets are not requested, so inserts are plain text; diagnostics, hover and completion all stay silent until the session is ready.
- Code actions have a UI now: `Alt+Enter` / `Ctrl+Shift+Y` opens one popup (also reachable from a Problems row) for quick fixes, generate/surround and refactors. The request uses the identifier under the caret and quotes the diagnostics published for that range, which is what makes jdtls answer; applying saves the affected buffers first, snapshots them into local history, writes through a temp file + rename, and adopts the server's final content so a stale buffer cannot undo the fix. `documentChanges` (create/rename/delete plus versioned edits) and `workspace/executeCommand` are supported, so "create class" style fixes work too. Rename (`Shift+F6`) and Optimize Imports (`Ctrl+Alt+O`, or the opt-in "Optimize Imports on Save") run over the same engine.
- A project watcher (fsnotify, event driven, no polling) refreshes the tree, file index, git status and clean buffers when a checkout, a build or another editor writes files; a code action reports its own writes separately.
- Blame/worktree, advanced search and a generic process runner already exist on the Go side; wiring the rest into the UI and real DAP debugging are the next milestones (see PLAN.md).
- Requires JDK 17+ and Maven for running Spring Boot projects (not wired into run configurations yet).