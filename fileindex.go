package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// FileIndex is a snapshot of a project's files, used by Quick Open.
type FileIndex struct {
	Root      string   `json:"root"`
	Files     []string `json:"files"`
	Truncated bool     `json:"truncated"`
}

const fileIndexCap = 20000

// Directories that never belong in Quick Open: dependency caches, build output
// and tool metadata. Anything dot-prefixed is skipped by the walker as well.
var indexSkipDirs = map[string]bool{
	"node_modules": true,
	"target":       true,
	"dist":         true,
	"build":        true,
	"out":          true,
	"vendor":       true,
}

var (
	fileIndexMu    sync.Mutex
	fileIndexRoot  string
	fileIndexFiles []string
	fileIndexTrunc bool
	fileIndexStale bool
)

// BuildFileIndex walks the project once and caches the relative file list.
// Repeated calls are cheap until the index is invalidated.
func (s *IDEService) BuildFileIndex(root string) (FileIndex, error) {
	if strings.TrimSpace(root) == "" {
		return FileIndex{}, fmt.Errorf("no project selected")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return FileIndex{}, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return FileIndex{}, err
	}
	if !info.IsDir() {
		return FileIndex{}, fmt.Errorf("%s is not a directory", root)
	}

	fileIndexMu.Lock()
	if fileIndexRoot == abs && !fileIndexStale {
		cached := FileIndex{
			Root:      abs,
			Files:     append([]string(nil), fileIndexFiles...),
			Truncated: fileIndexTrunc,
		}
		fileIndexMu.Unlock()
		return cached, nil
	}
	fileIndexMu.Unlock()

	files := make([]string, 0, 1024)
	truncated := false
	_ = filepath.WalkDir(abs, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if entry != nil && entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			if path != abs {
				if indexSkipDirs[entry.Name()] || strings.HasPrefix(entry.Name(), ".") {
					return fs.SkipDir
				}
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		rel, relErr := filepath.Rel(abs, path)
		if relErr != nil {
			return nil
		}
		files = append(files, filepath.ToSlash(rel))
		if len(files) >= fileIndexCap {
			truncated = true
			return fs.SkipAll
		}
		return nil
	})

	sort.Slice(files, func(i, j int) bool {
		return strings.ToLower(files[i]) < strings.ToLower(files[j])
	})

	fileIndexMu.Lock()
	fileIndexRoot = abs
	fileIndexFiles = files
	fileIndexTrunc = truncated
	fileIndexStale = false
	index := FileIndex{Root: abs, Files: append([]string(nil), files...), Truncated: truncated}
	fileIndexMu.Unlock()
	return index, nil
}

// touchFileIndex invalidates the cache when a written path is not indexed yet
// (new file, or a project that was never indexed).
func touchFileIndex(path string) {
	fileIndexMu.Lock()
	defer fileIndexMu.Unlock()
	if fileIndexRoot == "" {
		return
	}
	rel, err := filepath.Rel(fileIndexRoot, path)
	if err != nil {
		fileIndexStale = true
		return
	}
	relSlash := filepath.ToSlash(rel)
	for _, existing := range fileIndexFiles {
		if existing == relSlash {
			return
		}
	}
	fileIndexStale = true
}

// invalidateFileIndex forces the next BuildFileIndex call to re-walk.
func invalidateFileIndex() {
	fileIndexMu.Lock()
	fileIndexStale = true
	fileIndexMu.Unlock()
}
