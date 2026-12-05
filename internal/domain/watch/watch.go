// Package watch holds the project watcher's ignore rule. It is deliberately
// narrower than the file index's rule: it matches whole names from its own
// list plus the editor's own temporary files, and it never skips arbitrary
// dot directories. Both rules are kept as they behave today; unifying them
// would change which events the UI refreshes on.
package watch

import (
	"path/filepath"
	"strings"
)

// ignoredDirs are trees whose events are never worth repainting, and some of
// them are huge.
const ignoredDirs = ".git,target,node_modules,build,dist,out,bin,.gradle,.idea"

// Ignored reports whether an event for this path is dropped. Our own atomic
// writes land as a temporary sibling first.
func Ignored(path string) bool {
	name := filepath.Base(path)
	if strings.HasPrefix(name, ".idea-editor-") || strings.HasSuffix(name, ".tmp") {
		return true
	}
	for _, dir := range strings.Split(ignoredDirs, ",") {
		if name == dir {
			return true
		}
	}
	return false
}
