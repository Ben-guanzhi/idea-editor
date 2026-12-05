package main

import (
	"fmt"
	"strings"

	"github.com/example/idea-editor/internal/domain/gitstatus"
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
	changes := parsePorcelain(out)
	return GitStatusResult{
		Branch:  gitBranchName(repo),
		Changes: changes,
		Clean:   len(changes) == 0,
	}, nil
}

// parsePorcelain maps porcelain output to the frontend-facing DTO. The rules
// live in internal/domain/gitstatus (pure text-to-structure); this wrapper
// keeps the DTO and its json contract in the transport package.
func parsePorcelain(out string) []GitFileChange {
	changes := gitstatus.Parse(out)
	result := make([]GitFileChange, 0, len(changes))
	for _, c := range changes {
		result = append(result, GitFileChange{
			Path:           c.Path,
			OrigPath:       c.OrigPath,
			IndexStatus:    c.IndexStatus,
			WorktreeStatus: c.WorktreeStatus,
			Staged:         c.Staged,
			Untracked:      c.Untracked,
			Conflicted:     c.Conflicted,
		})
	}
	return result
}

func gitBranchName(repo string) string {
	out, _, err := runGit(repo, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}
