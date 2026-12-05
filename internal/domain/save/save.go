// Package save holds the pure rules of the save chain: when a buffer may
// replace the file on disk, and which snapshots belong in local history. No
// filesystem access happens here — an adapter performs the IO and applies
// these rules, so the rules stay unit-testable without a disk.
package save

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

// Decision is the verdict of the save guard.
type Decision int

const (
	// Write means the disk still holds what the buffer was loaded from.
	Write Decision = iota
	// Refuse means something else changed (or removed) the file since it was
	// loaded; replacing it silently could destroy work.
	Refuse
)

// Decide pins the guard's four outcomes: the disk may be replaced only while
// it still holds exactly the content the buffer was loaded from. A vanished
// file is writable only when the buffer claims empty content — a non-empty
// expectation means someone deleted it while the buffer held it, and the
// editor must not resurrect the file behind the user's back.
func Decide(diskExists bool, disk []byte, expected string) Decision {
	if !diskExists {
		if expected == "" {
			return Write
		}
		return Refuse
	}
	if string(disk) != expected {
		return Refuse
	}
	return Write
}

// MaxEntries is the per-file snapshot quota; storing one more drops the
// oldest.
const MaxEntries = 40

// SnapshotSuffix is the file-name suffix of a stored snapshot.
const SnapshotSuffix = ".snap"

// ExcessIDs returns the ids beyond the quota. ids must be newest-first (the
// store keeps them in reverse-lexical order, which for 13-digit millisecond
// names is newest-first); the returned tail is the oldest surplus to delete.
func ExcessIDs(ids []string, max int) []string {
	if len(ids) <= max {
		return nil
	}
	return ids[max:]
}

// ValidID rejects anything that could escape the snapshot directory: no
// separators, no traversal, nothing but a bare snapshot file name.
func ValidID(id string) bool {
	return id != "" &&
		filepath.Base(id) == id &&
		strings.HasSuffix(id, SnapshotSuffix) &&
		!strings.ContainsAny(id, `/\`)
}

// MillisFromID parses the unix-millis timestamp carried by a snapshot id.
func MillisFromID(id string) (int64, bool) {
	raw := strings.TrimSuffix(id, SnapshotSuffix)
	millis, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, false
	}
	return millis, true
}

// SnapshotName formats a snapshot id from a unix-millis timestamp: zero
// padded to 13 digits, so reverse-lexical order is newest-first and two
// snapshots in the same millisecond can be told apart by the +attempt walk.
func SnapshotName(millis int64) string {
	return fmt.Sprintf("%013d%s", millis, SnapshotSuffix)
}

// IsDuplicate reports whether the content to store is byte-identical to the
// newest snapshot already kept: saving twice without touching the file must
// not add a duplicate entry.
func IsDuplicate(content []byte, latest []byte) bool {
	return string(content) == string(latest)
}
