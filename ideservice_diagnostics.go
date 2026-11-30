package main

import (
	"github.com/wailsapp/wails/v3/pkg/application"
)

// DiagnosticItem is the frontend-facing diagnostic shape emitted by LSP events.
type DiagnosticItem struct {
	Message  string         `json:"message,omitempty"`
	Severity DiagnosticKind `json:"severity,omitempty"`
	Line     int            `json:"line"`
	Column   int            `json:"column"`
}

// DiagnosticKind mirrors LSP's DiagnosticSeverity so the frontend can drive
// icon/colour decisions without depending on LSP constants.
type DiagnosticKind int

const (
	DiagnosticKindError   DiagnosticKind = DiagnosticKind(DiagnosticSeverityError)
	DiagnosticKindWarning DiagnosticKind = DiagnosticKind(DiagnosticSeverityWarning)
	DiagnosticKindInfo    DiagnosticKind = DiagnosticKind(DiagnosticSeverityInfo)
	DiagnosticKindHint    DiagnosticKind = DiagnosticKind(DiagnosticSeverityHint)
)

// severityKind maps a wire severity onto our DiagnosticKind.
func severityKind(sev int) DiagnosticKind {
	switch DiagnosticSeverity(sev) {
	case DiagnosticSeverityWarning:
		return DiagnosticKindWarning
	case DiagnosticSeverityInfo:
		return DiagnosticKindInfo
	case DiagnosticSeverityHint:
		return DiagnosticKindHint
	default:
		return DiagnosticKindError
	}
}

// DiagnosticEvent is the Wails event payload emitted for each file's diagnostics.
// Version is the document version the batch belongs to (0 when the server does
// not report one); the UI uses it to drop batches that arrive out of order.
type DiagnosticEvent struct {
	URI     string           `json:"uri"`
	Version int              `json:"version,omitempty"`
	Items   []DiagnosticItem `json:"items"`
}

// diagnosticHooks holds the callbacks bridged to the frontend LSP diagnostics
// listener. They are package-level so any IDEService instance can route an
// incoming textDocument/publishDiagnostics notification into the UI.
var diagnosticHooks []func(ev *DiagnosticEvent)

// AddDiagnosticHook registers a callback that runs for every diagnostics batch.
// Hooks run synchronously inside EmitDiagnostics, so keep them fast.
func AddDiagnosticHook(fn func(ev *DiagnosticEvent)) {
	diagnosticHooks = append(diagnosticHooks, fn)
}

// DiagnosticHooks returns the current hook list (useful for tests).
func DiagnosticHooks() []func(ev *DiagnosticEvent) {
	return diagnosticHooks
}

// EmitDiagnostics emits a diagnostics event for the given URI. It is the
// shared entrypoint used both by the LSP notification reader and by tests.
func EmitDiagnostics(uri string, items []DiagnosticItem) {
	EmitDiagnosticsVersion(uri, 0, items)
}

// EmitDiagnosticsVersion is EmitDiagnostics carrying the document version the
// batch was computed from, so stale batches can be ignored by the UI.
func EmitDiagnosticsVersion(uri string, version int, items []DiagnosticItem) {
	ev := &DiagnosticEvent{URI: uri, Version: version, Items: items}
	for _, fn := range diagnosticHooks {
		fn(ev)
	}
	if app := application.Get(); app != nil {
		_ = app.Event.Emit("lsp:diagnostics", ev)
	}
}

// PublishDiagnostics is the public entrypoint for forwarding a parsed
// textDocument/publishDiagnostics notification into the diagnostic pipeline.
func (s *IDEService) PublishDiagnostics(uri string, diagnostics []Diagnostic) error {
	items := make([]DiagnosticItem, 0, len(diagnostics))
	for _, d := range diagnostics {
		items = append(items, DiagnosticItem{
			Message:  d.Message,
			Severity: severityKind(d.Severity),
			Line:     d.Line,
			Column:   d.Column,
		})
	}
	EmitDiagnostics(uri, items)
	return nil
}
