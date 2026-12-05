package main

import (
	"testing"
)

// Characterization tests for the porcelain=v1 -z parser. The status window's
// per-file actions depend on this mapping, and the -z format exists precisely
// so spaces and unicode survive unquoted — so those cases are pinned first.
// parsePorcelain is the pure part of GitStatusDetailed (no git invocation).

func TestParsePorcelainModifiedAndUntracked(t *testing.T) {
	// " M path" = worktree modified; "?? path" = untracked.
	out := " M src/App.java\x00?? notes.md\x00"
	changes := parsePorcelain(out)
	if len(changes) != 2 {
		t.Fatalf("changes = %d, want 2: %+v", len(changes), changes)
	}
	if c := changes[0]; c.Path != "src/App.java" || c.IndexStatus != " " || c.WorktreeStatus != "M" ||
		c.Staged || c.Untracked || c.Conflicted {
		t.Fatalf("worktree-modified entry = %+v", c)
	}
	if c := changes[1]; c.Path != "notes.md" || !c.Untracked || c.Staged {
		t.Fatalf("untracked entry = %+v", c)
	}
}

func TestParsePorcelainStaged(t *testing.T) {
	// "M  path" = staged; "MM" = staged and further modified.
	changes := parsePorcelain("M  A.java\x00MM B.java\x00")
	if len(changes) != 2 {
		t.Fatalf("changes = %d", len(changes))
	}
	if c := changes[0]; !c.Staged || c.IndexStatus != "M" || c.WorktreeStatus != " " {
		t.Fatalf("staged entry = %+v", c)
	}
	if c := changes[1]; !c.Staged || c.IndexStatus != "M" || c.WorktreeStatus != "M" {
		t.Fatalf("staged+modified entry = %+v", c)
	}
}

func TestParsePorcelainRenameKeepsOriginalPath(t *testing.T) {
	// A rename entry is followed by a second NUL-separated field: the original
	// path. The parser must consume it and not emit it as its own change.
	changes := parsePorcelain("R  new/Name.java\x00old/Name.java\x00 M other.txt\x00")
	if len(changes) != 2 {
		t.Fatalf("changes = %d, want 2 (rename must not leak a third entry): %+v", len(changes), changes)
	}
	if c := changes[0]; c.Path != "new/Name.java" || c.OrigPath != "old/Name.java" || c.IndexStatus != "R" {
		t.Fatalf("rename entry = %+v", c)
	}
	if c := changes[1]; c.Path != "other.txt" || c.OrigPath != "" {
		t.Fatalf("entry after rename = %+v", c)
	}
}

func TestParsePorcelainCopyKeepsOriginalPath(t *testing.T) {
	changes := parsePorcelain("C  copy.java\x00source.java\x00")
	if len(changes) != 1 {
		t.Fatalf("changes = %d, want 1", len(changes))
	}
	if c := changes[0]; c.IndexStatus != "C" || c.OrigPath != "source.java" {
		t.Fatalf("copy entry = %+v", c)
	}
}

func TestParsePorcelainKeepsSpacesAndUnicode(t *testing.T) {
	// The -z format exists so these paths need no quoting.
	changes := parsePorcelain(" M path with spaces/文件 名.java\x00")
	if len(changes) != 1 {
		t.Fatalf("changes = %d", len(changes))
	}
	if got := changes[0].Path; got != "path with spaces/文件 名.java" {
		t.Fatalf("path = %q, spaces/unicode were mangled", got)
	}
}

func TestParsePorcelainConflictMatrix(t *testing.T) {
	conflicted := []string{"DD", "AA", "UU", "AU", "UA", "DU", "UD"}
	for _, pair := range conflicted {
		changes := parsePorcelain(pair + " f.txt\x00")
		if len(changes) != 1 {
			t.Fatalf("%s: changes = %d", pair, len(changes))
		}
		if !changes[0].Conflicted {
			t.Fatalf("%s: Conflicted = false, want true", pair)
		}
	}
	// A plain modification is not a conflict.
	if c := parsePorcelain(" M f.txt\x00"); c[0].Conflicted {
		t.Fatal("a worktree modification must not be reported as a conflict")
	}
}

func TestParsePorcelainIgnoresShortEntries(t *testing.T) {
	// Fewer than four bytes cannot be a valid entry; they are skipped rather
	// than producing a bogus path.
	if changes := parsePorcelain("M\x00\x00"); len(changes) != 0 {
		t.Fatalf("short entries produced changes: %+v", changes)
	}
}

func TestParsePorcelainEmptyIsClean(t *testing.T) {
	if changes := parsePorcelain(""); len(changes) != 0 {
		t.Fatalf("empty output produced changes: %+v", changes)
	}
}

func TestParsePorcelainRenameWithoutOriginalDoesNotPanic(t *testing.T) {
	// A truncated stream (rename entry at the very end) must not index past
	// the slice.
	changes := parsePorcelain("R  lonely.java\x00")
	if len(changes) != 1 {
		t.Fatalf("changes = %d", len(changes))
	}
	if changes[0].OrigPath != "" {
		t.Fatalf("OrigPath = %q, want empty when the stream is truncated", changes[0].OrigPath)
	}
}
