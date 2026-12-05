package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The edit engine is the only place the app rewrites source code by itself, so
// its position maths is pinned here: LSP counts UTF-16 code units, files on
// disk can be CRLF, and a wrong offset silently corrupts an import.

func edit(startLine, startChar, endLine, endChar int, text string) WorkspaceEditEntry {
	return WorkspaceEditEntry{
		Range: EditRange{
			Start: EditPosition{Line: startLine, Character: startChar},
			End:   EditPosition{Line: endLine, Character: endChar},
		},
		NewText: text,
	}
}

func TestApplyTextEditsInsertsImport(t *testing.T) {
	content := "package demo;\n\npublic class Demo {\n}\n"
	got, err := applyTextEdits(content, []WorkspaceEditEntry{edit(0, 0, 0, 0, "import java.util.List;\n\n")})
	if err != nil {
		t.Fatalf("applyTextEdits: %v", err)
	}
	want := "import java.util.List;\n\npackage demo;\n\npublic class Demo {\n}\n"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestApplyTextEditsCountsUTF16Units(t *testing.T) {
	// "注释" is three CJK characters = three UTF-16 units but nine bytes, so a
	// byte-based offset would replace the wrong text.
	content := "int a; // 注释\nint b;\n"
	got, err := applyTextEdits(content, []WorkspaceEditEntry{edit(0, 11, 0, 12, "计")})
	if err != nil {
		t.Fatalf("applyTextEdits: %v", err)
	}
	want := "int a; // 注计\nint b;\n"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestApplyTextEditsCountsSurrogatePairs(t *testing.T) {
	// An emoji outside the BMP is two UTF-16 code units (four bytes).
	content := "// 😀 ok\nnext\n"
	got, err := applyTextEdits(content, []WorkspaceEditEntry{edit(0, 5, 0, 5, "X")})
	if err != nil {
		t.Fatalf("applyTextEdits: %v", err)
	}
	want := "// 😀X ok\nnext\n"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestApplyTextEditsKeepsCRLF(t *testing.T) {
	content := "package demo;\r\n\r\nclass A {}\r\n"
	got, err := applyTextEdits(content, []WorkspaceEditEntry{edit(0, 0, 0, 0, "import java.util.List;\r\n\r\n")})
	if err != nil {
		t.Fatalf("applyTextEdits: %v", err)
	}
	want := "import java.util.List;\r\n\r\npackage demo;\r\n\r\nclass A {}\r\n"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if strings.Contains(strings.ReplaceAll(got, "\r\n", ""), "\n") {
		t.Fatalf("CRLF was mixed with bare LF: %q", got)
	}
}

func TestApplyTextEditsAppliesMultipleEditsInOrder(t *testing.T) {
	content := "one\ntwo\nthree\n"
	got, err := applyTextEdits(content, []WorkspaceEditEntry{
		edit(0, 0, 0, 3, "ONE"),
		edit(2, 0, 2, 5, "THREE"),
	})
	if err != nil {
		t.Fatalf("applyTextEdits: %v", err)
	}
	want := "ONE\ntwo\nTHREE\n"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestApplyTextEditsRejectsOverlap(t *testing.T) {
	content := "abcdef\n"
	_, err := applyTextEdits(content, []WorkspaceEditEntry{
		edit(0, 0, 0, 4, "x"),
		edit(0, 2, 0, 6, "y"),
	})
	if err == nil {
		t.Fatal("overlapping edits must fail instead of corrupting the file")
	}
}

func TestOffsetForRejectsLinePastEnd(t *testing.T) {
	if _, err := offsetFor("one\ntwo\n", EditPosition{Line: 7, Character: 0}); err == nil {
		t.Fatal("a line past the end of the file must be an error")
	}
}

func TestOffsetForClampsCharacterPastLineEnd(t *testing.T) {
	content := "abc\ndef\n"
	got, err := offsetFor(content, EditPosition{Line: 0, Character: 99})
	if err != nil {
		t.Fatalf("offsetFor: %v", err)
	}
	if got != 3 {
		t.Fatalf("offset = %d, want 3 (end of first line)", got)
	}
}

func TestOffsetForHandlesLastLineWithoutNewline(t *testing.T) {
	content := "abc"
	got, err := offsetFor(content, EditPosition{Line: 0, Character: 3})
	if err != nil {
		t.Fatalf("offsetFor: %v", err)
	}
	if got != 3 {
		t.Fatalf("offset = %d, want 3", got)
	}
}

func TestOffsetForEmptyFile(t *testing.T) {
	got, err := offsetFor("", EditPosition{Line: 0, Character: 0})
	if err != nil {
		t.Fatalf("offsetFor: %v", err)
	}
	if got != 0 {
		t.Fatalf("offset = %d, want 0", got)
	}
}

// tempProject keeps local-history snapshots out of the real profile while a
// test exercises a writer.
func tempProject(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("AppData", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
	return dir
}

func TestApplyWorkspaceEditWritesAndReportsFiles(t *testing.T) {
	dir := tempProject(t)
	path := filepath.Join(dir, "Demo.java")
	if err := os.WriteFile(path, []byte("class Demo {\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	client := NewLSPClient()
	files, err := client.applyWorkspaceEdit(&WorkspaceEdit{
		Changes: map[string][]WorkspaceEditEntry{
			fileURI(path): {edit(0, 0, 0, 0, "import java.util.List;\n\n")},
		},
	})
	if err != nil {
		t.Fatalf("applyWorkspaceEdit: %v", err)
	}
	if len(files) != 1 || files[0].Path != path {
		t.Fatalf("reported %+v, want one entry for %s", files, path)
	}
	onDisk, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(onDisk) != files[0].Content {
		t.Fatalf("reported content does not match the disk: %q vs %q", files[0].Content, onDisk)
	}
	if !strings.HasPrefix(files[0].Content, "import java.util.List;") {
		t.Fatalf("import was not written: %q", files[0].Content)
	}
}

// A "create class" fix arrives as a create operation followed by a text edit of
// the file it just made, so the operations have to run in order.
func TestApplyWorkspaceEditCreatesThenEdits(t *testing.T) {
	dir := tempProject(t)
	path := filepath.Join(dir, "nested", "Created.java")
	client := NewLSPClient()
	version := 1
	_, err := client.applyWorkspaceEdit(&WorkspaceEdit{DocumentChanges: []DocumentChange{
		{Kind: "create", URI: fileURI(path), Options: &ResourceOptions{IgnoreIfExists: true}},
		{
			TextDocument: &struct {
				URI     string `json:"uri"`
				Version *int   `json:"version"`
			}{URI: fileURI(path), Version: &version},
			Edits: []WorkspaceEditEntry{edit(0, 0, 0, 0, "class Created {}\n")},
		},
	}})
	if err != nil {
		t.Fatalf("applyWorkspaceEdit: %v", err)
	}
	onDisk, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatalf("create operation did not create the file: %v", readErr)
	}
	if string(onDisk) != "class Created {}\n" {
		t.Fatalf("created file content = %q", onDisk)
	}
}

func TestApplyWorkspaceEditLeavesFileUntouchedOnBadRanges(t *testing.T) {
	dir := tempProject(t)
	path := filepath.Join(dir, "Demo.java")
	before := "class Demo {\n}\n"
	if err := os.WriteFile(path, []byte(before), 0o644); err != nil {
		t.Fatal(err)
	}
	client := NewLSPClient()
	_, err := client.applyWorkspaceEdit(&WorkspaceEdit{
		Changes: map[string][]WorkspaceEditEntry{
			fileURI(path): {
				edit(0, 0, 0, 4, "x"),
				edit(0, 2, 0, 6, "y"),
			},
		},
	})
	if err == nil {
		t.Fatal("overlapping edits must fail")
	}
	after, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(after) != before {
		t.Fatalf("a failed edit changed the file: %q", after)
	}
}

// Files are written in name order, so a bad range in the second one lands after
// the first was already rewritten. A half-applied refactor would leave the
// workspace inconsistent, so the first file has to go back as it was.
func TestApplyWorkspaceEditRollsBackEarlierFiles(t *testing.T) {
	dir := tempProject(t)
	first := filepath.Join(dir, "A.java")
	second := filepath.Join(dir, "B.java")
	beforeA := "class A {\n}\n"
	beforeB := "class B {\n}\n"
	for path, content := range map[string]string{first: beforeA, second: beforeB} {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	client := NewLSPClient()
	files, err := client.applyWorkspaceEdit(&WorkspaceEdit{
		Changes: map[string][]WorkspaceEditEntry{
			fileURI(first):  {edit(0, 0, 0, 0, "// touched\n")},
			fileURI(second): {edit(0, 0, 0, 4, "x"), edit(0, 2, 0, 6, "y")},
		},
	})
	if err == nil {
		t.Fatal("overlapping edits must fail")
	}
	if len(files) != 0 {
		t.Fatalf("a rolled-back edit reported written files: %+v", files)
	}
	for path, want := range map[string]string{first: beforeA, second: beforeB} {
		after, readErr := os.ReadFile(path)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if string(after) != want {
			t.Fatalf("%s was not rolled back: %q", filepath.Base(path), after)
		}
	}
}

// A rename is reported with its old path so the editor can move the tab rather
// than close it, and the new path carries the file's content.
func TestApplyWorkspaceEditReportsRename(t *testing.T) {
	dir := tempProject(t)
	from := filepath.Join(dir, "Old.java")
	to := filepath.Join(dir, "renamed", "New.java")
	if err := os.WriteFile(from, []byte("class Old {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	client := NewLSPClient()
	files, err := client.applyWorkspaceEdit(&WorkspaceEdit{DocumentChanges: []DocumentChange{
		{Kind: "rename", OldURI: fileURI(from), NewURI: fileURI(to)},
	}})
	if err != nil {
		t.Fatalf("applyWorkspaceEdit: %v", err)
	}
	if len(files) != 1 || files[0].Path != to || files[0].RenamedFrom != from {
		t.Fatalf("reported %+v, want %s renamed from %s", files, to, from)
	}
	if files[0].Content != "class Old {}\n" {
		t.Fatalf("renamed file content = %q", files[0].Content)
	}
}

// Saving is the last place a stale buffer could destroy someone else's work: a
// file changed outside the editor is reported instead of overwritten.
func TestSaveFileRefusesToOverwriteExternalChange(t *testing.T) {
	dir := tempProject(t)
	path := filepath.Join(dir, "Demo.java")
	if err := os.WriteFile(path, []byte("class Demo {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	service := newServiceWithRealAdapters()

	wrote, err := service.SaveFile(path, "class Demo { int x; }\n", "class Demo {}\n")
	if err != nil {
		t.Fatalf("SaveFile: %v", err)
	}
	if !wrote {
		t.Fatal("an unchanged file must be written")
	}

	if err := os.WriteFile(path, []byte("class Formatted {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wrote, err = service.SaveFile(path, "class Demo { int x; }\n", "class Demo { int x; }\n")
	if err != nil {
		t.Fatalf("SaveFile: %v", err)
	}
	if wrote {
		t.Fatal("a file changed on disk must not be overwritten silently")
	}
	onDisk, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(onDisk) != "class Formatted {}\n" {
		t.Fatalf("the external change was lost: %q", onDisk)
	}
}
