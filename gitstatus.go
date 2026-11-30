package main

import (
	"fmt"
	"strings"
)

// GitFileChange is one parsed `git status --porcelain=v1` entry.
type GitFileChange struct {
	Path           string `json:"path"`
	OrigPath       string `json:"origPath"`
	IndexStatus    string `json:"indexStatus"`
	WorktreeStatus string `json:"worktreeStatus"`
	Staged         bool   `json:"staged"`
	Untracked      bool   `json:"untracked"`
	Conflicted     bool   `json:"conflicted"`
}

// GitStatusResult is the structured status used by the Git tool window.
type GitStatusResult struct {
	Branch  string          `json:"branch"`
	Changes []GitFileChange `json:"changes"`
	Clean   bool            `json:"clean"`
}

// GitStatusDetailed parses porcelain output into per-file changes. The frontend
// needs per-path actions, which the raw status string cannot express.
func (s *IDEService) GitStatusDetailed(repo string) (GitStatusResult, error) {
	out, errb, err := runGit(repo, "status", "--porcelain=v1", "-z", "-uall")
	if err != nil {
		return GitStatusResult{}, fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
	}

	result := GitStatusResult{Branch: gitBranchName(repo)}
	// -z separates entries with NUL and appends the original path after a
	// rename or copy entry, which keeps spaces and unicode unquoted.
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
		change := GitFileChange{
			Path:           path,
			OrigPath:       orig,
			IndexStatus:    string(index),
			WorktreeStatus: string(worktree),
			Staged:         index != ' ' && index != '?',
			Untracked:      index == '?' && worktree == '?',
			Conflicted:     isConflictStatus(index, worktree),
		}
		result.Changes = append(result.Changes, change)
	}
	result.Clean = len(result.Changes) == 0
	return result, nil
}

func isConflictStatus(index, worktree byte) bool {
	pair := string([]byte{index, worktree})
	switch pair {
	case "DD", "AA", "UU", "AU", "UA", "DU", "UD":
		return true
	}
	return false
}

func gitBranchName(repo string) string {
	out, _, err := runGit(repo, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}
