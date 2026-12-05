// Package fileindex holds the pure model of the Quick Open index: which
// directories belong in it, how entries are ordered and when it is truncated.
// No filesystem access happens here — an adapter collects relative paths and
// hands them to Build, so the rules stay unit-testable without a disk.
package fileindex

import (
	"sort"
	"strings"
)

// Index is the result of indexing a project: slash-separated paths relative to
// the project root, sorted case-insensitively.
type Index struct {
	Root      string
	Files     []string
	Truncated bool
}

// Cap is the hard limit on indexed files; reaching it marks the index
// truncated. Note the historical wart: an index of exactly Cap files is also
// flagged truncated, because the walker reported the limit the moment it was
// reached — Build preserves that behaviour.
const Cap = 20000

// skipDirs are directories that never belong in Quick Open: dependency caches,
// build output and tool metadata.
var skipDirs = map[string]bool{
	"node_modules": true,
	"target":       true,
	"dist":         true,
	"build":        true,
	"out":          true,
	"vendor":       true,
}

// SkipDirName reports whether a directory with this name is excluded from the
// index. Anything dot-prefixed is skipped as well. The rule is name-based and
// is only ever fed directory names: dot files such as .gitignore stay indexed.
func SkipDirName(name string) bool {
	return skipDirs[name] || strings.HasPrefix(name, ".")
}

// Build sorts the walked files (case-insensitive) and applies the cap. The
// result is a copy; the input slice is not retained. Truncation keeps the
// first Cap files in walk order, matching the previous walker's early stop.
func Build(root string, files []string) Index {
	truncated := len(files) >= Cap
	if truncated {
		files = files[:Cap]
	}
	sorted := append([]string(nil), files...)
	sort.Slice(sorted, func(i, j int) bool {
		return strings.ToLower(sorted[i]) < strings.ToLower(sorted[j])
	})
	return Index{Root: root, Files: sorted, Truncated: truncated}
}
