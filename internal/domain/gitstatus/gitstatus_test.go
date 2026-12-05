package gitstatus

import "testing"

func TestParseBasicEntries(t *testing.T) {
	changes := Parse(" M src/App.java\x00?? notes.md\x00")
	if len(changes) != 2 {
		t.Fatalf("changes = %d: %+v", len(changes), changes)
	}
	if c := changes[0]; c.Path != "src/App.java" || c.Staged || c.Untracked || c.Conflicted {
		t.Fatalf("worktree entry = %+v", c)
	}
	if c := changes[1]; c.Path != "notes.md" || !c.Untracked || c.Staged {
		t.Fatalf("untracked entry = %+v", c)
	}
}

func TestParseStaged(t *testing.T) {
	changes := Parse("M  A.java\x00MM B.java\x00")
	if !changes[0].Staged || changes[0].WorktreeStatus != " " {
		t.Fatalf("staged = %+v", changes[0])
	}
	if !changes[1].Staged || changes[1].WorktreeStatus != "M" {
		t.Fatalf("staged+modified = %+v", changes[1])
	}
}

func TestParseRenameAndCopy(t *testing.T) {
	renamed := Parse("R  new/Name.java\x00old/Name.java\x00 M other.txt\x00")
	if len(renamed) != 2 {
		t.Fatalf("rename leaked an entry: %+v", renamed)
	}
	if renamed[0].OrigPath != "old/Name.java" || renamed[1].OrigPath != "" {
		t.Fatalf("rename mapping = %+v", renamed)
	}
	copied := Parse("C  copy.java\x00source.java\x00")
	if len(copied) != 1 || copied[0].OrigPath != "source.java" {
		t.Fatalf("copy mapping = %+v", copied)
	}
}

func TestParseKeepsSpacesAndUnicode(t *testing.T) {
	changes := Parse(" M path with spaces/文件 名.java\x00")
	if got := changes[0].Path; got != "path with spaces/文件 名.java" {
		t.Fatalf("path = %q", got)
	}
}

func TestParseConflictMatrix(t *testing.T) {
	for _, pair := range []string{"DD", "AA", "UU", "AU", "UA", "DU", "UD"} {
		if !IsConflict(pair[0], pair[1]) {
			t.Errorf("IsConflict(%q) = false", pair)
		}
	}
	for _, pair := range []string{" M", "M ", "??", "A ", "D "} {
		if IsConflict(pair[0], pair[1]) {
			t.Errorf("IsConflict(%q) = true, want false", pair)
		}
	}
}

func TestParseEdgeCases(t *testing.T) {
	if got := Parse(""); len(got) != 0 {
		t.Fatalf("empty output = %+v", got)
	}
	if got := Parse("M\x00\x00"); len(got) != 0 {
		t.Fatalf("short entries = %+v", got)
	}
	// Truncated stream: a rename at the very end has no original path.
	got := Parse("R  lonely.java\x00")
	if len(got) != 1 || got[0].OrigPath != "" {
		t.Fatalf("truncated rename = %+v", got)
	}
}
