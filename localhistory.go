package main

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Local history keeps a copy of a file right before each save, so an edit can
// be reviewed and restored even when the project is not under git.
//
// Snapshots live outside the project (in the user config dir) so they never
// show up in the project tree, Quick Open or git status.

const (
	historyMaxEntries  = 40
	historyMaxFileSize = maxEditorFileSize
	historySuffix      = ".snap"
	historyTimeLayout  = "2006-01-02 15:04:05"
)

// HistoryEntry is one stored snapshot of a file.
type HistoryEntry struct {
	ID      string `json:"id"`
	Path    string `json:"path"`
	SavedAt string `json:"savedAt"`
	Millis  int64  `json:"millis"`
	Size    int64  `json:"size"`
}

func historyRootPath() string {
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "idea-editor", "history")
}

// historyDirFor maps one file to its snapshot directory. The absolute path is
// hashed so different projects cannot collide on a relative name.
func historyDirFor(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	sum := sha1.Sum([]byte(abs))
	return filepath.Join(historyRootPath(), hex.EncodeToString(sum[:])[:16]), nil
}

// snapshotBeforeWrite stores the current file content before it is overwritten.
// It is best effort: a history failure must never fail a save.
func snapshotBeforeWrite(path string) error {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() > historyMaxFileSize {
		return nil
	}
	current, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	dir, err := historyDirFor(path)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}

	// Saving twice without touching the file should not add a duplicate entry.
	if latest, err := readLatestSnapshot(dir); err == nil && string(latest) == string(current) {
		return nil
	}
	// Keep the original path readable when someone opens the history folder.
	_ = os.WriteFile(filepath.Join(dir, "path.txt"), []byte(path), 0644)

	stamp := time.Now().UnixMilli()
	for attempt := int64(0); attempt < 100; attempt++ {
		name := filepath.Join(dir, fmt.Sprintf("%013d%s", stamp+attempt, historySuffix))
		file, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if err != nil {
			if os.IsExist(err) {
				continue
			}
			return err
		}
		_, writeErr := file.Write(current)
		closeErr := file.Close()
		if writeErr != nil {
			return writeErr
		}
		if closeErr != nil {
			return closeErr
		}
		pruneHistory(dir)
		return nil
	}
	return nil
}

// snapshotIDs lists a file's snapshot ids, newest first.
func snapshotIDs(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), historySuffix) {
			continue
		}
		ids = append(ids, entry.Name())
	}
	sort.Sort(sort.Reverse(sort.StringSlice(ids)))
	return ids
}

func readLatestSnapshot(dir string) ([]byte, error) {
	ids := snapshotIDs(dir)
	if len(ids) == 0 {
		return nil, fmt.Errorf("no snapshots yet")
	}
	return os.ReadFile(filepath.Join(dir, ids[0]))
}

// pruneHistory drops the oldest entries once a file exceeds its quota.
func pruneHistory(dir string) {
	ids := snapshotIDs(dir)
	if len(ids) <= historyMaxEntries {
		return
	}
	for _, id := range ids[historyMaxEntries:] {
		_ = os.Remove(filepath.Join(dir, id))
	}
}

func snapshotIDMillis(id string) (int64, bool) {
	raw := strings.TrimSuffix(id, historySuffix)
	millis, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, false
	}
	return millis, true
}

// validSnapshotID rejects anything that could escape the snapshot directory.
func validSnapshotID(id string) bool {
	return id != "" &&
		filepath.Base(id) == id &&
		strings.HasSuffix(id, historySuffix) &&
		!strings.ContainsAny(id, `/\`)
}

func readSnapshot(path, id string) ([]byte, error) {
	if !validSnapshotID(id) {
		return nil, fmt.Errorf("invalid history entry %q", id)
	}
	dir, err := historyDirFor(path)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(filepath.Join(dir, id))
}

// LocalHistoryList returns the snapshots stored for one file, newest first.
func (s *IDEService) LocalHistoryList(path string) ([]HistoryEntry, error) {
	if strings.TrimSpace(path) == "" {
		return []HistoryEntry{}, nil
	}
	dir, err := historyDirFor(path)
	if err != nil {
		return nil, err
	}
	infos, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []HistoryEntry{}, nil
		}
		return nil, err
	}
	entries := make([]HistoryEntry, 0, len(infos))
	for _, info := range infos {
		id := info.Name()
		if info.IsDir() || !strings.HasSuffix(id, historySuffix) {
			continue
		}
		millis, ok := snapshotIDMillis(id)
		if !ok {
			continue
		}
		var size int64
		if stat, statErr := info.Info(); statErr == nil {
			size = stat.Size()
		}
		entries = append(entries, HistoryEntry{
			ID:      id,
			Path:    path,
			Millis:  millis,
			SavedAt: time.UnixMilli(millis).Format(historyTimeLayout),
			Size:    size,
		})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Millis > entries[j].Millis })
	if len(entries) > historyMaxEntries {
		entries = entries[:historyMaxEntries]
	}
	return entries, nil
}

// LocalHistoryRead returns the stored content of one snapshot.
func (s *IDEService) LocalHistoryRead(path, id string) (string, error) {
	content, err := readSnapshot(path, id)
	if err != nil {
		return "", err
	}
	return string(content), nil
}

// LocalHistoryRestore writes a snapshot back to the file and returns its
// content. The replaced content is itself snapshotted, so restoring is undoable.
func (s *IDEService) LocalHistoryRestore(path, id string) (string, error) {
	content, err := readSnapshot(path, id)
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
