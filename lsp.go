package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// LSP session phases surfaced to the status bar.
const (
	lspPhaseStopped      = "stopped"
	lspPhaseInitializing = "initializing"
	lspPhaseReady        = "ready"
	lspPhaseError        = "error"
)

// LSPStatus is the whole story the status bar needs: where the server and its
// runtime come from, what the session is doing, and — when something is
// missing — the sentence the user can act on.
type LSPStatus struct {
	Available    bool   `json:"available"`
	Path         string `json:"path"`
	Running      bool   `json:"running"`
	Phase        string `json:"phase"`
	Message      string `json:"message"`
	Hint         string `json:"hint"`
	JavaPath     string `json:"javaPath"`
	JavaVersion  string `json:"javaVersion"`
	Workspace    string `json:"workspace"`
	Provisioning bool   `json:"provisioning"`
	// Action is "download" when the missing piece can be fetched by the app.
	Action string `json:"action"`
}

// LSPProgress is a server progress/work-done message (Maven import, indexing)
// surfaced so the UI can explain why features are not live yet.
type LSPProgress struct {
	Title      string `json:"title"`
	Message    string `json:"message"`
	Percentage int    `json:"percentage"`
}

var (
	lspMu       sync.Mutex
	lspRunning  bool
	lspStarting bool
	lspPhase    = lspPhaseStopped
	activeLSP   *LSPClient
	// lspStartGen invalidates an in-flight start when the session is stopped or
	// another project is opened while it is still initializing.
	lspStartGen int
	lspWantRoot string
)

// Toolchain facts for the status bar, refreshed whenever detection runs.
var (
	lspInfoMu        sync.Mutex
	lspInfoJava      string
	lspInfoJavaVer   string
	lspInfoServer    string
	lspInfoWorkspace string
	lspInfoHint      string
	lspInfoAction    string
)

// emitLSPStatus publishes the current session state to the UI.
func emitLSPStatus(st LSPStatus) {
	if app := application.Get(); app != nil {
		_ = app.Event.Emit("lsp:status", st)
	}
}

// emitLSPProgress publishes a progress message to the status bar.
func emitLSPProgress(title, message string, percentage int) {
	if title == "" && message == "" {
		return
	}
	if app := application.Get(); app != nil {
		_ = app.Event.Emit("lsp:progress", LSPProgress{Title: title, Message: message, Percentage: percentage})
	}
}

// noteToolchain records what detection found so status reads never have to run
// `java -version` again.
func noteToolchain(tc lspToolchain, problem *lspToolchainError) {
	lspInfoMu.Lock()
	defer lspInfoMu.Unlock()
	if tc.Java.Path != "" {
		lspInfoJava = tc.Java.Path
		lspInfoJavaVer = tc.Java.Version
	}
	if tc.Dist != "" {
		lspInfoServer = tc.Dist
	}
	if tc.Workspace != "" {
		lspInfoWorkspace = tc.Workspace
	}
	if problem != nil {
		lspInfoHint = problem.Hint
		if toolchainDownloadSupported() {
			lspInfoAction = "download"
		} else {
			lspInfoAction = ""
		}
		return
	}
	lspInfoHint = ""
	lspInfoAction = ""
}

// currentLSPStatus snapshots the session without touching the process.
func currentLSPStatus() LSPStatus {
	lspMu.Lock()
	running, starting, phase := lspRunning, lspStarting, lspPhase
	lspMu.Unlock()

	lspInfoMu.Lock()
	st := LSPStatus{
		Available:    lspInfoServer != "" && lspInfoJava != "",
		Path:         lspInfoServer,
		JavaPath:     lspInfoJava,
		JavaVersion:  lspInfoJavaVer,
		Workspace:    lspInfoWorkspace,
		Hint:         lspInfoHint,
		Action:       lspInfoAction,
		Provisioning: toolchainDownloading,
	}
	lspInfoMu.Unlock()

	st.Running = running
	st.Phase = phase
	switch {
	case st.Provisioning:
		st.Message = "downloading Java toolchain"
	case running:
		st.Message = "running"
	case starting:
		st.Message = "starting language server"
	case phase == lspPhaseError:
		st.Message = "language server unavailable"
	default:
		st.Message = "stopped"
	}
	return st
}

// DetectLSP reports whether the server could start right now. It never
// downloads; StartLSP does that.
func (s *IDEService) DetectLSP() LSPStatus {
	root := lspWantedRoot()
	tc, problem := inspectToolchain(root)
	noteToolchain(tc, problem)
	return currentLSPStatus()
}

func lspWantedRoot() string {
	lspMu.Lock()
	defer lspMu.Unlock()
	return lspWantRoot
}

func lspStillStarting(gen int) bool {
	lspMu.Lock()
	defer lspMu.Unlock()
	return lspStarting && lspStartGen == gen
}

// StartLSP claims the session and starts it in the background: the first run may
// have to download a JVM and jdtls, which must not block a Wails call. Phase
// transitions are reported through `lsp:status`.
func (s *IDEService) StartLSP(root string) (LSPStatus, error) {
	if strings.TrimSpace(root) == "" {
		return s.DetectLSP(), fmt.Errorf("no project root")
	}

	lspMu.Lock()
	if lspRunning && activeLSP != nil {
		lspMu.Unlock()
		st := currentLSPStatus()
		st.Message = "already running"
		return st, nil
	}
	if lspStarting {
		lspMu.Unlock()
		st := currentLSPStatus()
		st.Message = "already starting"
		return st, nil
	}
	lspStarting = true
	lspRunning = false
	lspPhase = lspPhaseInitializing
	lspStartGen++
	gen := lspStartGen
	lspWantRoot = root
	lspMu.Unlock()

	// Pick up an already installed toolchain for the first status, and note the
	// actionable hint when something is missing.
	tc, problem := inspectToolchain(root)
	noteToolchain(tc, problem)

	st := currentLSPStatus()
	st.Running = false
	st.Phase = lspPhaseInitializing
	if problem == nil {
		st.Message = "starting language server"
	} else {
		st.Message = "preparing Java toolchain"
	}
	emitLSPStatus(st)

	go s.runLSPStart(root, gen)
	return st, nil
}

func (s *IDEService) runLSPStart(root string, gen int) {
	tc, problem := ensureToolchain(root)
	if !lspStillStarting(gen) {
		return
	}
	if problem != nil {
		failLSPStart(gen, problem)
		return
	}
	noteToolchain(tc, nil)

	client := NewLSPClient()
	if err := client.OpenWith(tc, root); err != nil {
		client.Close()
		failLSPStart(gen, &lspToolchainError{
			Need:   "server",
			Detail: err.Error(),
			Hint:   "Check that the Java runtime is usable, then retry.",
		})
		return
	}
	if !lspStillStarting(gen) {
		client.Close()
		return
	}
	if err := client.initialize(root); err != nil {
		tail := client.StderrTail()
		client.Close()
		detail := err.Error()
		if tail != "" {
			detail += " — " + tail
		}
		failLSPStart(gen, &lspToolchainError{
			Need:   "server",
			Detail: detail,
			Hint:   "The language server failed to start. See the output above, then retry.",
		})
		return
	}
	if !lspStillStarting(gen) {
		client.CloseServer()
		return
	}

	lspMu.Lock()
	activeLSP = client
	lspStarting = false
	lspRunning = true
	lspPhase = lspPhaseReady
	lspMu.Unlock()
	s.lspClient = client

	ready := currentLSPStatus()
	ready.Running = true
	ready.Phase = lspPhaseReady
	ready.Message = "ready"
	emitLSPStatus(ready)
	emitLSPProgress("Java", "", 0)

	// If the server dies on its own, drop back to stopped.
	go func() {
		<-client.Done()
		lspMu.Lock()
		stillActive := activeLSP == client
		if stillActive {
			activeLSP = nil
			lspRunning = false
			lspPhase = lspPhaseStopped
		}
		lspMu.Unlock()
		if stillActive {
			stopped := currentLSPStatus()
			stopped.Phase = lspPhaseStopped
			stopped.Message = "stopped"
			if tail := client.StderrTail(); tail != "" {
				stopped.Message = "language server exited: " + tail
			}
			emitLSPStatus(stopped)
		}
	}()
}

// failLSPStart reports a failed start with a hint the user can act on, instead
// of leaving the session silently stuck.
func failLSPStart(gen int, problem *lspToolchainError) {
	if !lspStillStarting(gen) {
		return
	}
	lspMu.Lock()
	lspStarting = false
	lspRunning = false
	lspPhase = lspPhaseError
	lspMu.Unlock()

	lspInfoMu.Lock()
	lspInfoHint = problem.Hint
	if toolchainDownloadSupported() {
		lspInfoAction = "download"
	}
	lspInfoMu.Unlock()

	st := currentLSPStatus()
	st.Phase = lspPhaseError
	st.Message = problem.Detail
	st.Hint = problem.Hint
	emitLSPStatus(st)
	emitLSPProgress("Java", "", 0)
}

// PrepareLSP downloads the missing Java runtime and jdtls, then continues with
// the project that was last asked for. The status-bar button calls this.
func (s *IDEService) PrepareLSP() LSPStatus {
	root := lspWantedRoot()

	go func() {
		tc, problem := ensureToolchain(root)
		noteToolchain(tc, problem)
		emitLSPProgress("Java", "", 0)

		if problem != nil {
			lspMu.Lock()
			if !lspStarting {
				lspPhase = lspPhaseError
			}
			lspMu.Unlock()
			fail := currentLSPStatus()
			fail.Message = problem.Detail
			fail.Hint = problem.Hint
			emitLSPStatus(fail)
			return
		}

		lspMu.Lock()
		if lspPhase == lspPhaseError && !lspStarting {
			lspPhase = lspPhaseStopped
		}
		busy := lspStarting || lspRunning
		lspMu.Unlock()
		emitLSPStatus(currentLSPStatus())

		if !busy && root != "" {
			_, _ = s.StartLSP(root)
		}
	}()
	return currentLSPStatus()
}

// initialize performs the LSP handshake on an already connected client.
func (c *LSPClient) initialize(root string) error {
	_, err := c.sendRequestTimeout("initialize", map[string]interface{}{
		"processId":  os.Getpid(),
		"clientInfo": map[string]string{"name": "idea-editor"},
		"rootUri":    fileURI(root),
		"workspaceFolders": []map[string]string{
			{"uri": fileURI(root), "name": filepath.Base(root)},
		},
		"capabilities": map[string]interface{}{
			"textDocument": map[string]interface{}{
				// Full-document sync: every didChange carries the whole buffer, so
				// no edit-range bookkeeping is needed on either side.
				"synchronization": map[string]interface{}{
					"didSave": true,
					"save":    map[string]interface{}{"includeText": true},
				},
				"publishDiagnostics": map[string]interface{}{"relatedInformation": true, "versionSupport": true},
				// Plain-text inserts only: snippet placeholders would be pasted
				// into the buffer verbatim, and the popup inserts InsertText.
				"completion": map[string]interface{}{
					"completionItem": map[string]interface{}{
						"snippetSupport":      false,
						"documentationFormat": []string{"markdown", "plaintext"},
					},
				},
				"hover":      map[string]interface{}{},
				"definition": map[string]interface{}{"linkSupport": true},
				// Literal support makes jdtls answer with CodeAction objects. Without
				// it every fix is converted to a Command and the ones it cannot map
				// are dropped, which leaves quick fixes empty.
				"codeAction": map[string]interface{}{
					"codeActionLiteralSupport": map[string]interface{}{
						"codeActionKind": map[string]interface{}{
							"valueSet": []string{"quickfix", "refactor", "refactor.extract", "refactor.inline", "refactor.rewrite", "source", "source.organizeImports"},
						},
					},
				},
			},
			"workspace": map[string]interface{}{
				"applyEdit":        true,
				"workspaceFolders": true,
				"configuration":    true,
				"symbol":           map[string]interface{}{},
			},
		},
	}, initializeRequestTimeout)
	if err != nil {
		return err
	}
	return c.notify("initialized", map[string]interface{}{})
}

func (s *IDEService) StopLSP() error {
	lspMu.Lock()
	client := activeLSP
	activeLSP = nil
	lspRunning = false
	lspStarting = false
	lspPhase = lspPhaseStopped
	// Invalidate a start that is still downloading or handshaking.
	lspStartGen++
	lspMu.Unlock()

	s.lspClient = nil
	if client != nil {
		_ = client.CloseServer()
	}
	// An explicit stop clears the actionable hint too: leaving the last
	// "preparing Java toolchain…" sentence behind reads as a live state.
	lspInfoMu.Lock()
	lspInfoHint = ""
	lspInfoAction = ""
	lspInfoMu.Unlock()

	st := currentLSPStatus()
	st.Phase = lspPhaseStopped
	st.Message = "stopped"
	emitLSPStatus(st)
	return nil
}

func (s *IDEService) LSPStatus() LSPStatus {
	return currentLSPStatus()
}
