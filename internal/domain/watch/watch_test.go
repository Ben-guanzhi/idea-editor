package watch

import (
	"path/filepath"
	"testing"
)

func TestIgnored(t *testing.T) {
	ignored := []string{".git", "target", "node_modules", "build", "dist", "out", "bin", ".gradle", ".idea", ".idea-editor-save.tmp", "notes.tmp"}
	for _, name := range ignored {
		if !Ignored(filepath.Join("some", "project", name)) {
			t.Fatalf("Ignored(%q) = false, want true", name)
		}
	}
	kept := []string{"src", "main.go", ".github", ".env", "builds", "gitignore"}
	for _, name := range kept {
		if Ignored(filepath.Join("some", "project", name)) {
			t.Fatalf("Ignored(%q) = true, want false", name)
		}
	}
}
