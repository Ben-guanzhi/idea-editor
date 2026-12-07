package mcpserver

// Backend is the read-only projection idea-editor exposes to MCP clients.
// It is deliberately tiny: the server depends on this interface, never on the
// IDEService type, so the boundary (R8) stays intact and tests can inject
// fakes. Implementations live in main (wiring), not in this package.
type Backend interface {
	// ListProjectFiles returns the indexed file paths of the current project.
	ListProjectFiles() ([]string, error)
	// Diagnostics returns the latest known LSP diagnostics snapshot.
	Diagnostics() []Diagnostic
}

// Diagnostic is the MCP-facing projection of an LSP diagnostic.
type Diagnostic struct {
	URI      string `json:"uri"`
	Line     int    `json:"line"`
	Column   int    `json:"column"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
}
