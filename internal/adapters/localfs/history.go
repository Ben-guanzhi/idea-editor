package localfs

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/example/idea-editor/internal/domain/save"
)

// HistoryStore keeps a copy of a file right before each save, so an edit can
// be reviewed and restored even when the project is not under git.
//
// Snapshots live outside the project (in the user config dir) so they never
// show up in the project tree, Quick Open or git status. This adapter owns
// the IO; the rules (quota, dedup, id format, traversal guard) live in
// internal/domain/save.

// SnapshotInfo is one stored snapshot as the store sees it: identity and
// facts only, no presentation.
type SnapshotInfo struct {
	ID     string
	Millis int64
	Size   int64
}

// HistoryStore is the local-history adapter. MaxBytes caps what is worth
// snapshotting; the cmd layer wires it to the editor's own file-size limit so
// the two cannot drift apart.
type HistoryStore struct {
	MaxBytes int64
}

// historyRootPath keeps snapshots in the user config dir (falling back to the
// temp dir when no config dir exists, e.g. under tests).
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

// Store records the current disk content of path before it is overwritten.
// Missing files, directories and oversized files have nothing worth keeping.
// Storing the same content twice adds nothing. Best effort by contract: the
// returned error is informational, callers decide to ignore it.
func (h HistoryStore) Store(path string) error {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() > h.MaxBytes {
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
	if latest, err := h.latest(dir); err == nil && save.IsDuplicate(current, latest) {
		return nil
	}
	// Keep the original path readable when someone opens the history folder.
	_ = os.WriteFile(filepath.Join(dir, "path.txt"), []byte(path), 0644)

	stamp := time.Now().UnixMilli()
	for attempt := int64(0); attempt < 100; attempt++ {
		file, err := os.OpenFile(filepath.Join(dir, save.SnapshotName(stamp+attempt)), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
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
		h.prune(dir)
		return nil
	}
	return nil
}

// snapshotIDs lists a directory's snapshot ids, newest first. Reverse-lexical
// order works because ids are zero-padded 13-digit millis stamps.
func (h HistoryStore) snapshotIDs(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), save.SnapshotSuffix) {
			continue
		}
		ids = append(ids, entry.Name())
	}
	sort.Sort(sort.Reverse(sort.StringSlice(ids)))
	return ids
}

func (h HistoryStore) latest(dir string) ([]byte, error) {
	ids := h.snapshotIDs(dir)
	if len(ids) == 0 {
		return nil, fmt.Errorf("no snapshots yet")
	}
	return os.ReadFile(filepath.Join(dir, ids[0]))
}

// prune drops the oldest entries once a file exceeds its quota.
func (h HistoryStore) prune(dir string) {
	for _, id := range save.ExcessIDs(h.snapshotIDs(dir), save.MaxEntries) {
		_ = os.Remove(filepath.Join(dir, id))
	}
}

// Read returns the stored content of one snapshot. Untrusted ids are checked
// by the domain rule before they ever touch a path.
func (HistoryStore) Read(path, id string) ([]byte, error) {
	if !save.ValidID(id) {
		return nil, fmt.Errorf("invalid history entry %q", id)
	}
	dir, err := historyDirFor(path)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(filepath.Join(dir, id))
}

// Snapshots lists a file's stored snapshots with their facts. A file without
// history yields an empty list, not an error. Order is unspecified here; the
// presentation layer decides how to sort and cap.
func (HistoryStore) Snapshots(path string) ([]SnapshotInfo, error) {
	dir, err := historyDirFor(path)
	if err != nil {
		return nil, err
	}
	infos, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	entries := make([]SnapshotInfo, 0, len(infos))
	for _, info := range infos {
		id := info.Name()
		if info.IsDir() || !strings.HasSuffix(id, save.SnapshotSuffix) {
			continue
		}
		millis, ok := save.MillisFromID(id)
		if !ok {
			continue
		}
		var size int64
		if stat, statErr := info.Info(); statErr == nil {
			size = stat.Size()
		}
		entries = append(entries, SnapshotInfo{ID: id, Millis: millis, Size: size})
	}
	return entries, nil
}
