package main

import (
	"testing"
)

func TestPublishDiagnosticsHooks(t *testing.T) {
	// Exercise the diagnostics path without starting a real LSP server.
	s := &IDEService{}

	caught := make([]*DiagnosticEvent, 0)
	before := len(DiagnosticHooks())
	AddDiagnosticHook(func(ev *DiagnosticEvent) {
		caught = append(caught, ev)
	})
	t.Cleanup(func() { diagnosticHooks = diagnosticHooks[:before] })

	if err := s.PublishDiagnostics("file:///x/Hello.java", []Diagnostic{
		{Message: "cannot find symbol"},
	}); err != nil {
		t.Fatalf("PublishDiagnostics returned error: %v", err)
	}

	if len(caught) != 1 {
		t.Fatalf("expected 1 hooked diagnostic, got %d", len(caught))
	}
	if want, got := "file:///x/Hello.java", caught[0].URI; want != got {
		t.Errorf("URI = %q, want %q", got, want)
	}
	if len(caught[0].Items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(caught[0].Items))
	}
	item := caught[0].Items[0]
	if want := "cannot find symbol"; item.Message != want {
		t.Errorf("message = %q, want %q", item.Message, want)
	}
	if got := item.Severity; got != DiagnosticKindError {
		t.Errorf("severity = %v, want %v", got, DiagnosticKindError)
	}
}
