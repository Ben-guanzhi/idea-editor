package localfs

import (
	"os"
	"path/filepath"
)

// Files implements the saveflow.Files port against the real filesystem.
// The adapter imports no app package: satisfying the port is proven where it
// matters, in main.go's assembly (a broken signature fails to compile there).
type Files struct{}

// Read returns the raw file content; missing files surface as fs.ErrNotExist
// so the save rule can tell the vanished-file cases apart.
func (Files) Read(path string) ([]byte, error) {
	return os.ReadFile(path)
}

// Write replaces a file, creating parent directories first (new files can
// appear in not-yet-existing folders).
func (Files) Write(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0644)
}
