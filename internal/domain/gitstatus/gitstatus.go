// Package gitstatus parses `git status --porcelain=v1 -z` output into the
// per-file facts the Git tool window needs. It is pure text-to-structure
// mapping: no process is started here, so the rules are testable against
// recorded output and stay independent of how git is invoked.
package gitstatus

import "strings"

// Change is one parsed porcelain entry.
type Change struct {
	Path           string
	OrigPath       string
	IndexStatus    string
	WorktreeStatus string
	Staged         bool
	Untracked      bool
	Conflicted     bool
}

// Parse maps -z separated porcelain output to changes. The -z format separates
// entries with NUL and appends the original path after a rename or copy entry,
// which keeps spaces and unicode unquoted.
func Parse(out string) []Change {
	var changes []Change
	fields := strings.Split(out, "\x00")
	for i := 0; i < len(fields); i++ {
		entry := fields[i]
		if len(entry) < 4 {
			continue
		}
		index := entry[0]
		worktree := entry[1]
		path := entry[3:]
		orig := ""
		if index == 'R' || index == 'C' {
			if i+1 < len(fields) {
				orig = fields[i+1]
				i++
			}
		}
		changes = append(changes, Change{
			Path:           path,
			OrigPath:       orig,
			IndexStatus:    string(index),
			WorktreeStatus: string(worktree),
			Staged:         index != ' ' && index != '?',
			Untracked:      index == '?' && worktree == '?',
			Conflicted:     IsConflict(index, worktree),
		})
	}
	return changes
}

// IsConflict reports whether an index/worktree status pair denotes an
// unmerged (conflicted) file.
func IsConflict(index, worktree byte) bool {
	switch string([]byte{index, worktree}) {
	case "DD", "AA", "UU", "AU", "UA", "DU", "UD":
		return true
	}
	return false
}
