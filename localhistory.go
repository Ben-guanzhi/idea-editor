package main

import (
	"sort"
	"strings"
	"time"

	"github.com/example/idea-editor/internal/adapters/localfs"
	"github.com/example/idea-editor/internal/domain/save"
)

// Local history keeps a copy of a file right before each save, so an edit can
// be reviewed and restored even when the project is not under git.
//
// Snapshots live outside the project (in the user config dir) so they never
// show up in the project tree, Quick Open or git status. The store lives in
// internal/adapters/localfs and the rules in internal/domain/save; these
// bindings are the transport the frontend calls.

// historyTimeLayout is how the history panel presents a snapshot timestamp.
const historyTimeLayout = "2006-01-02 15:04:05"

// historyStore is the app-wide local-history adapter. It is stateless, so the
// package-level binding and the assembled save service can share one value.
var historyStore = localfs.HistoryStore{MaxBytes: maxEditorFileSize}

// snapshotBeforeWrite stores the current file content before it is
// overwritten. Kept as a package function because both the save service and
// the workspace-edit applier snapshot through it.
func snapshotBeforeWrite(path string) error {
	return historyStore.Store(path)
}

// HistoryEntry is one stored snapshot of a file.
type HistoryEntry struct {
	ID      string `json:"id"`
	Path    string `json:"path"`
	SavedAt string `json:"savedAt"`
	Millis  int64  `json:"millis"`
	Size    int64  `json:"size"`
}

// The json shape above is part of the generated bindings contract: this DTO
// stays in package main and its tags do not change.

// LocalHistoryList returns the snapshots stored for one file, newest first.
func (s *IDEService) LocalHistoryList(path string) ([]HistoryEntry, error) {
	if strings.TrimSpace(path) == "" {
		return []HistoryEntry{}, nil
	}
	snapshots, err := historyStore.Snapshots(path)
	if err != nil {
		return nil, err
	}
	entries := make([]HistoryEntry, 0, len(snapshots))
	for _, snap := range snapshots {
		entries = append(entries, HistoryEntry{
			ID:      snap.ID,
			Path:    path,
			Millis:  snap.Millis,
			SavedAt: time.UnixMilli(snap.Millis).Format(historyTimeLayout),
			Size:    snap.Size,
		})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Millis > entries[j].Millis })
	if len(entries) > save.MaxEntries {
		entries = entries[:save.MaxEntries]
	}
	return entries, nil
}

// LocalHistoryRead returns the stored content of one snapshot.
func (s *IDEService) LocalHistoryRead(path, id string) (string, error) {
	content, err := historyStore.Read(path, id)
	if err != nil {
		return "", err
	}
	return string(content), nil
}

// LocalHistoryRestore writes a snapshot back to the file and returns its
// content. The replaced content is itself snapshotted, so restoring is undoable.
func (s *IDEService) LocalHistoryRestore(path, id string) (string, error) {
	content, err := historyStore.Read(path, id)
	if err != nil {
		return "", err
	}
	if err := s.WriteFile(path, string(content)); err != nil {
		return "", err
	}
	return string(content), nil
}

// LocalHistorySnapshot creates a snapshot of the current file content for undo support.
// This is best-effort and should be called before applying workspace edits.
func (s *IDEService) LocalHistorySnapshot(path string) error {
	return snapshotBeforeWrite(path)
}
