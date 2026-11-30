package main

import (
	"path/filepath"
	"strings"
)

// maxSyncDocumentBytes mirrors ReadFile's guard: documents above this size are
// not pushed through JSON-RPC on every keystroke.
const maxSyncDocumentBytes = 2 * 1024 * 1024

// languageIDFor maps a file extension to the languageId a server expects.
func languageIDFor(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".java":
		return "java"
	case ".xml":
		return "xml"
	case ".json":
		return "json"
	case ".gradle":
		return "groovy"
	case ".yml", ".yaml":
		return "yaml"
	default:
		return "plaintext"
	}
}

// activeLSPClient returns the running session, if any.
func activeLSPClient() *LSPClient {
	lspMu.Lock()
	defer lspMu.Unlock()
	return activeLSP
}

// DocumentOpened announces an open buffer with its current text. Before
// StartLSP it is a no-op, so the frontend can call it unconditionally.
func (s *IDEService) DocumentOpened(path, content string) error {
	c := activeLSPClient()
	if c == nil || len(content) > maxSyncDocumentBytes {
		return nil
	}
	return c.DidOpen(path, content)
}

// DocumentChanged pushes the current buffer text after an edit.
func (s *IDEService) DocumentChanged(path, content string) error {
	c := activeLSPClient()
	if c == nil || len(content) > maxSyncDocumentBytes {
		return nil
	}
	return c.DidChange(path, content)
}

// DocumentSaved tells the server the buffer reached the disk.
func (s *IDEService) DocumentSaved(path, content string) error {
	c := activeLSPClient()
	if c == nil {
		return nil
	}
	return c.DidSave(path, content)
}

// DocumentClosed drops the buffer from the server session.
func (s *IDEService) DocumentClosed(path string) error {
	c := activeLSPClient()
	if c == nil {
		return nil
	}
	return c.DidClose(path)
}
