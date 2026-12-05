package fileindex

import "testing"

func TestSkipDirName(t *testing.T) {
	skipped := []string{"node_modules", "target", "dist", "build", "out", "vendor", ".git", ".idea", ".gradle"}
	for _, name := range skipped {
		if !SkipDirName(name) {
			t.Fatalf("SkipDirName(%q) = false, want true", name)
		}
	}
	kept := []string{"src", "docs", "src2", "out2", "NODE_MODULES", "Target"}
	// The lookup is exact and case-sensitive: "builds" is a normal directory,
	// and "NODE_MODULES" is not on the list.
	for _, name := range kept {
		if SkipDirName(name) {
			t.Fatalf("SkipDirName(%q) = true, want false", name)
		}
	}
	// The rule is name-based and only ever fed directory names; a dot file
	// name passed here would be skipped, which is why the walker must not call
	// it for files.
	if !SkipDirName(".gitignore") {
		t.Fatal("SkipDirName is name-based; dot-prefixed names are skipped")
	}
}

func TestBuildSortsCaseInsensitively(t *testing.T) {
	// Note: sort.Slice is not stable, so case-variant duplicates of the same
	// lowercase name have unspecified relative order; the inputs here avoid
	// that so the order is fully pinned.
	idx := Build("/proj", []string{"b.java", "A.java", "a.txt"})
	want := []string{"A.java", "a.txt", "b.java"}
	if len(idx.Files) != len(want) {
		t.Fatalf("files = %v, want %v", idx.Files, want)
	}
	for i := range want {
		if idx.Files[i] != want[i] {
			t.Fatalf("files[%d] = %q, want %q (order: %v)", i, idx.Files[i], want[i], idx.Files)
		}
	}
	if idx.Truncated {
		t.Fatal("an index below the cap must not be truncated")
	}
	if idx.Root != "/proj" {
		t.Fatalf("root = %q", idx.Root)
	}
}

func TestBuildKeepsWalkOrderHeadWhenTruncating(t *testing.T) {
	files := make([]string, 0, Cap+5)
	for i := 0; i < Cap+5; i++ {
		files = append(files, string(rune('a'+i%26))+itoa(i)+".java")
	}
	idx := Build("/proj", files)
	if len(idx.Files) != Cap {
		t.Fatalf("files = %d, want %d", len(idx.Files), Cap)
	}
	if !idx.Truncated {
		t.Fatal("an index at/above the cap must be truncated")
	}
	// Truncation keeps the first Cap entries in walk order, then sorts: the
	// five overflow files must be absent no matter their names.
	seen := map[string]bool{}
	for _, f := range idx.Files {
		seen[f] = true
	}
	for i := Cap; i < Cap+5; i++ {
		if seen[files[i]] {
			t.Fatalf("overflow entry %q survived truncation", files[i])
		}
	}
}

func TestBuildAtExactCapIsFlaggedTruncated(t *testing.T) {
	// Historical behaviour pinned on purpose: the walker reported "truncated"
	// the moment it reached the cap, so an index of exactly Cap files also
	// carries Truncated=true even though nothing was cut.
	files := make([]string, 0, Cap)
	for i := 0; i < Cap; i++ {
		files = append(files, itoa(i)+".java")
	}
	idx := Build("/proj", files)
	if len(idx.Files) != Cap || !idx.Truncated {
		t.Fatalf("exactly Cap files: len=%d truncated=%v, want len=%d truncated=true", len(idx.Files), idx.Truncated, Cap)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	digits := []byte{}
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}
