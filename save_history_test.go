package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Characterization tests for the save chain: the conflict guard's four
// outcomes and the local-history snapshot rules (skip rules, dedup, the
// 40-entry quota, the id format). They pin current behaviour before the chain
// moves behind an app service. tempProject() keeps history snapshots inside a
// throwaway config dir.

func TestSaveFileWritesMissingFileWithEmptyExpected(t *testing.T) {
	// A brand-new file has no "loaded" content: an empty expectation means
	// "I know this file does not exist yet", so the write must go through.
	dir := tempProject(t)
	path := filepath.Join(dir, "new.txt")
	service := newServiceWithRealAdapters()
	wrote, err := service.SaveFile(path, "fresh content", "")
	if err != nil {
		t.Fatalf("SaveFile: %v", err)
	}
	if !wrote {
		t.Fatal("a missing file with empty expectation must be written")
	}
	onDisk, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatalf("file was not created: %v", readErr)
	}
	if string(onDisk) != "fresh content" {
		t.Fatalf("content = %q", onDisk)
	}
}

func TestSaveFileRefusesMissingFileWithNonEmptyExpected(t *testing.T) {
	// The buffer claims it was loaded from a file that no longer exists:
	// someone deleted it while we held the buffer. Refuse instead of
	// resurrecting the file behind the user's back.
	dir := tempProject(t)
	path := filepath.Join(dir, "deleted.txt")
	service := newServiceWithRealAdapters()
	wrote, err := service.SaveFile(path, "stale buffer", "the loaded content")
	if err != nil {
		t.Fatalf("SaveFile: %v", err)
	}
	if wrote {
		t.Fatal("a vanished file with non-empty expectation must not be written")
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Fatal("the refused save must not create the file")
	}
}

// snapCount counts *.snap files under the whole temp root (history root and
// project files both live there while the env vars are redirected).
func snapCount(t *testing.T, root string) []string {
	t.Helper()
	var snaps []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".snap") {
			snaps = append(snaps, entry.Name())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return snaps
}

func TestSnapshotSkipsMissingAndOversizedFiles(t *testing.T) {
	dir := tempProject(t)
	// A missing file has nothing to preserve.
	if err := snapshotBeforeWrite(filepath.Join(dir, "not-there.txt")); err != nil {
		t.Fatalf("snapshotBeforeWrite on a missing file: %v", err)
	}
	// Oversized content is above the editor's own 2 MiB limit: never stored.
	big := filepath.Join(dir, "big.bin")
	if err := os.WriteFile(big, make([]byte, (2<<20)+1), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := snapshotBeforeWrite(big); err != nil {
		t.Fatalf("snapshotBeforeWrite on an oversized file: %v", err)
	}
	if snaps := snapCount(t, dir); len(snaps) != 0 {
		t.Fatalf("missing/oversized files must not produce snapshots, got %v", snaps)
	}
}

func TestSnapshotDedupsIdenticalContent(t *testing.T) {
	dir := tempProject(t)
	path := filepath.Join(dir, "Demo.java")
	if err := os.WriteFile(path, []byte("class Demo {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := snapshotBeforeWrite(path); err != nil {
		t.Fatalf("first snapshot: %v", err)
	}
	if err := snapshotBeforeWrite(path); err != nil {
		t.Fatalf("second snapshot: %v", err)
	}
	// Saving twice without changing the file must not add a duplicate entry.
	if snaps := snapCount(t, dir); len(snaps) != 1 {
		t.Fatalf("snapshots = %d, want 1 (identical content is not re-stored)", len(snaps))
	}
}

func TestSnapshotQuotaPrunesOldest(t *testing.T) {
	dir := tempProject(t)
	path := filepath.Join(dir, "Demo.java")
	if err := os.WriteFile(path, []byte("seed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Store 41 distinct snapshots: the oldest must be dropped.
	for i := 0; i < 41; i++ {
		content := []byte("version " + string(rune('A'+i%26)) + string(rune('0'+i/26)) + "\n")
		if err := os.WriteFile(path, content, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := snapshotBeforeWrite(path); err != nil {
			t.Fatalf("snapshot %d: %v", i, err)
		}
	}
	snaps := snapCount(t, dir)
	if len(snaps) != 40 {
		t.Fatalf("snapshots = %d, want 40 (quota prunes the oldest)", len(snaps))
	}
	for _, id := range snaps {
		if !regexp.MustCompile(`^\d{13}\.snap$`).MatchString(id) {
			t.Fatalf("snapshot id %q does not match the 13-digit millis format", id)
		}
	}
}
