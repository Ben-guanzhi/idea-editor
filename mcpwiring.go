package main

// mcpwiring.go bridges the IDEService surface into the internal/mcpserver
// Backend interface. The server is OFF by default and only runs when the
// IDEA_MCP environment variable is set to 1; it speaks MCP over stdin/stdout
// (no TCP listener) and serves read-only project data with the sensitive-path
// blacklist applied inside internal/mcpserver.

import (
	"log"
	"os"
	"strings"
	"sync"

	"github.com/example/idea-editor/internal/mcpserver"
)

// mcpBackend implements mcpserver.Backend on top of IDEService primitives.
type mcpBackend struct {
	svc *IDEService

	mu     sync.Mutex
	latest []mcpserver.Diagnostic
}

// newMCPBackend creates the backend and subscribes to the diagnostics event
// pipeline, keeping the newest snapshot per URI. Subscribing via
// AddDiagnosticHook requires no change to existing contracts.
func newMCPBackend(svc *IDEService) *mcpBackend {
	b := &mcpBackend{svc: svc, latest: []mcpserver.Diagnostic{}}
	AddDiagnosticHook(func(ev *DiagnosticEvent) {
		b.mu.Lock()
		defer b.mu.Unlock()
		// Replace any previous snapshot for this URI, keep the rest.
		kept := b.latest[:0]
		for _, d := range b.latest {
			if d.URI != ev.URI {
				kept = append(kept, d)
			}
		}
		for _, item := range ev.Items {
			kept = append(kept, mcpserver.Diagnostic{
				URI:      ev.URI,
				Line:     item.Line,
				Column:   item.Column,
				Severity: severityString(item.Severity),
				Message:  item.Message,
			})
		}
		b.latest = kept
	})
	return b
}

func severityString(k DiagnosticKind) string {
	switch k {
	case DiagnosticKindWarning:
		return "warning"
	case DiagnosticKindInfo:
		return "info"
	case DiagnosticKindHint:
		return "hint"
	default:
		return "error"
	}
}

// ListProjectFiles walks the current working directory (read-only) and
// returns relative file paths.
func (b *mcpBackend) ListProjectFiles() ([]string, error) {
	node, err := b.svc.ReadDirTree(".", 6)
	if err != nil {
		return nil, err
	}
	var files []string
	var flatten func(n FileNode)
	flatten = func(n FileNode) {
		if !n.IsDir {
			files = append(files, n.Path)
		}
		for _, c := range n.Children {
			flatten(c)
		}
	}
	flatten(node)
	return files, nil
}

// Diagnostics returns the latest snapshot.
func (b *mcpBackend) Diagnostics() []mcpserver.Diagnostic {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]mcpserver.Diagnostic, len(b.latest))
	copy(out, b.latest)
	return out
}

// maybeStartMCPServer starts the MCP stdio server when IDEA_MCP=1. It runs in
// the background: the app keeps its GUI lifecycle while the MCP session lives
// on the process's stdin/stdout. Default is OFF.
func maybeStartMCPServer(svc *IDEService) {
	if os.Getenv("IDEA_MCP") != "1" {
		return
	}
	backend := newMCPBackend(svc)
	go func() {
		// A GUI process usually has no meaningful stdin; Serve returns on EOF
		// or error either way, and stderr notes why (diagnostics only, never
		// tool payloads).
		if err := mcpserver.ServeWith(os.Stdin, os.Stdout, backend); err != nil && !strings.Contains(err.Error(), "EOF") {
			log.Println("mcp server ended:", err)
		}
	}()
}
