package main

import (
	"fmt"
	"strings"
)

func (s *IDEService) GitBlame(repo, file string) (string, error) {
	out, errb, err := runGit(repo, "blame", "--date=short", file)
	if err != nil {
		return "", fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
	}
	return out, nil
}

func (s *IDEService) GitFileHistory(repo, file string, limit int) (string, error) {
	if limit <= 0 {
		limit = 30
	}
	out, errb, err := runGit(repo, "log", fmt.Sprintf("--max-count=%d", limit), "--pretty=format:%H|%an|%ad|%s", "--date=short", "--", file)
	if err != nil {
		return "", fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
	}
	return out, nil
}

func (s *IDEService) GitWorktreeList(repo string) (string, error) {
	out, errb, err := runGit(repo, "worktree", "list", "--porcelain")
	if err != nil {
		return "", fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
	}
	return out, nil
}

func (s *IDEService) GitWorktreeAdd(repo, path, branch string) error {
	args := []string{"worktree", "add", path}
	if branch != "" {
		args = append(args, branch)
	}
	_, errb, err := runGit(repo, args...)
	if err != nil {
		return fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
	}
	return nil
}

func (s *IDEService) GitWorktreeRemove(repo, path string) error {
	_, errb, err := runGit(repo, "worktree", "remove", path)
	if err != nil {
		return fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
	}
	return nil
}

func (s *IDEService) GitShowCommit(repo, commit string) (string, error) {
	out, errb, err := runGit(repo, "show", "--stat", "--oneline", commit)
	if err != nil {
		return "", fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
	}
	return out, nil
}

func (s *IDEService) GitDiffCommit(repo, commit string) (string, error) {
	out, errb, err := runGit(repo, "show", commit)
	if err != nil {
		return "", fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
	}
	return out, nil
}
