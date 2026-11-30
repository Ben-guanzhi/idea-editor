package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"unicode/utf8"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// EditPosition is a line/character pair inside an edit range. Character is an
// LSP offset: UTF-16 code units inside the line, never bytes.
type EditPosition struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

// EditRange is the half-open range an edit replaces.
type EditRange struct {
	Start EditPosition `json:"start"`
	End   EditPosition `json:"end"`
}

// WorkspaceEditEntry represents a single file edit.
type WorkspaceEditEntry struct {
	Range   EditRange `json:"range"`
	NewText string    `json:"newText"`
}

// ResourceOptions mirrors the LSP file-operation options.
type ResourceOptions struct {
	Overwrite      bool `json:"overwrite,omitempty"`
	IgnoreIfExists bool `json:"ignoreIfExists,omitempty"`
	Recursive      bool `json:"recursive,omitempty"`
}

// DocumentChange is one entry of WorkspaceEdit.documentChanges: either a
// versioned TextDocumentEdit (textDocument + edits) or a file operation
// (kind plus uri / oldUri / newUri). One struct covers both shapes because the
// list is heterogeneous.
type DocumentChange struct {
	TextDocument *struct {
		URI     string `json:"uri"`
		Version *int   `json:"version"`
	} `json:"textDocument,omitempty"`
	Edits []WorkspaceEditEntry `json:"edits,omitempty"`

	Kind    string           `json:"kind,omitempty"`
	URI     string           `json:"uri,omitempty"`
	OldURI  string           `json:"oldUri,omitempty"`
	NewURI  string           `json:"newUri,omitempty"`
	Options *ResourceOptions `json:"options,omitempty"`
}

// WorkspaceEdit represents a workspace edit from the language server. Servers
// use either the simple `changes` map or the ordered `documentChanges` list
// (versioned edits plus file creation/rename/delete); jdtls uses both, and
// "create class"/"move" fixes only exist in the second shape.
type WorkspaceEdit struct {
	Changes         map[string][]WorkspaceEditEntry `json:"changes,omitempty"`
	DocumentChanges []DocumentChange                `json:"documentChanges,omitempty"`
}

// WrittenFile is one file a workspace edit left behind. The content is what is
// now on disk, so the editor can adopt it without a second read (and without
// guessing whether its own buffer was still authoritative).
type WrittenFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Deleted bool   `json:"deleted"`
	// RenamedFrom is the path this file had before a workspace edit renamed it.
	// The editor moves the tab instead of losing it, so an open file keeps its
	// caret, its scroll position and its place in the tab strip.
	RenamedFrom string `json:"renamedFrom,omitempty"`
}

// editJournal collects the files one edit wrote, in order and without repeats.
type editJournal struct {
	files []WrittenFile
	index map[string]int
}

func newEditJournal() *editJournal {
	return &editJournal{index: make(map[string]int)}
}

// noteMoved records a rename as one entry: the old path is gone, the new one
// holds the same file, and the editor needs both facts to move a tab.
func (j *editJournal) noteMoved(from, to, content string) {
	if from == "" || to == "" {
		return
	}
	delete(j.index, from)
	j.note(to, content, false)
	if at, ok := j.index[to]; ok {
		j.files[at].RenamedFrom = from
	}
}

func (j *editJournal) note(path, content string, deleted bool) {
	if path == "" {
		return
	}
	file := WrittenFile{Path: path, Content: content, Deleted: deleted}
	if at, ok := j.index[path]; ok {
		j.files[at] = file
		return
	}
	j.index[path] = len(j.files)
	j.files = append(j.files, file)
}

func writtenPaths(files []WrittenFile) []string {
	out := make([]string, 0, len(files))
	for _, file := range files {
		out = append(out, file.Path)
	}
	return out
}

// emitFilesChanged tells the UI which files were rewritten by someone other
// than the caller that asked for it. An action with an inline edit returns its
// files to the caller instead; only a command-driven edit (the server sends
// workspace/applyEdit as a request) needs this event because nothing waits for
// its result.
func emitFilesChanged(paths []string) {
	if len(paths) == 0 {
		return
	}
	if app := application.Get(); app != nil {
		_ = app.Event.Emit("files:changed", paths)
	}
}

// applyWorkspaceEdit writes a workspace edit to disk and returns what it wrote.
// workspace/applyEdit is a request the *server* sends to the client, not the
// other way round: jdtls answers it with "Unsupported request method", so the
// client owns the applying.
//
// File operations run in the order the server listed them (a "create class"
// fix creates the file and then edits it), text edits for one file are applied
// together, and every overwritten file is snapshotted into local history first
// so Ctrl+Shift+H can walk back over an automatic rewrite.
func (c *LSPClient) applyWorkspaceEdit(edit *WorkspaceEdit) ([]WrittenFile, error) {
	if edit == nil {
		return nil, nil
	}
	journal := newEditJournal()
	pending := make(map[string][]WorkspaceEditEntry)

	// Every path the edit may touch is captured before anything is written, so
	// a failure halfway through (a stale version, a range that no longer fits, a
	// rename onto an existing file) can put the whole workspace back instead of
	// leaving half a refactor on disk.
	snapshots := snapshotEditPaths(edit)
	fail := func(err error) ([]WrittenFile, error) {
		restoreEditSnapshots(snapshots)
		return nil, err
	}

	for _, change := range edit.DocumentChanges {
		switch change.Kind {
		case "create":
			if err := applyCreateFile(change); err != nil {
				return fail(err)
			}
			journal.note(pathFromURI(change.URI), "", false)
		case "rename":
			if err := applyRenameFile(change); err != nil {
				return fail(err)
			}
			oldPath, newPath := pathFromURI(change.OldURI), pathFromURI(change.NewURI)
			// The moved file's content rides along so the editor can re-open the
			// tab at its new path without a second round trip.
			content, _ := os.ReadFile(newPath)
			journal.noteMoved(oldPath, newPath, string(content))
		case "delete":
			if err := applyDeleteFile(change); err != nil {
				return fail(err)
			}
			journal.note(pathFromURI(change.URI), "", true)
		default:
			if change.TextDocument != nil {
				uri := change.TextDocument.URI
				// A version newer than the one we sent means the server edited a
				// document we have not caught up with; applying its ranges to our
				// text would hit the wrong place.
				if version := change.TextDocument.Version; version != nil {
					c.mu.Lock()
					known, open := c.docs[uri]
					c.mu.Unlock()
					if open && *version > known {
						return fail(fmt.Errorf("%s is newer on the server (v%d) than here (v%d)", filepath.Base(pathFromURI(uri)), *version, known))
					}
				}
				pending[uri] = append(pending[uri], change.Edits...)
			}
		}
	}
	for uri, edits := range edit.Changes {
		pending[uri] = append(pending[uri], edits...)
	}

	// Map iteration is random; sorting keeps multi-file edits deterministic,
	// which matters when a later file was created by this same edit.
	uris := make([]string, 0, len(pending))
	for uri := range pending {
		uris = append(uris, uri)
	}
	sort.Strings(uris)

	for _, uri := range uris {
		path := pathFromURI(uri)
		original, err := os.ReadFile(path)
		if err != nil {
			return fail(fmt.Errorf("cannot read %s: %w", filepath.Base(path), err))
		}
		updated, err := applyTextEdits(string(original), pending[uri])
		if err != nil {
			return fail(fmt.Errorf("%s: %w", filepath.Base(path), err))
		}
		// Best effort: a history failure must not block the fix.
		_ = snapshotBeforeWrite(path)
		if err := writeFileAtomic(path, []byte(updated)); err != nil {
			return fail(err)
		}
		// Keep the server's copy of the buffer in step with what is on disk.
		_ = c.syncDocument(path, updated)
		journal.note(path, updated, false)
	}

	return journal.files, nil
}

// editSnapshot is what one path held before an edit touched it. A missing file
// is itself information: undoing the edit has to remove what was created.
type editSnapshot struct {
	path    string
	content []byte
	exists  bool
}

// snapshotEditPaths reads every path a workspace edit mentions. The paths are
// collected from both shapes of the edit and from every file operation, so an
// undo covers creates, renames and deletes as well as text edits.
func snapshotEditPaths(edit *WorkspaceEdit) []editSnapshot {
	seen := make(map[string]bool)
	snapshots := make([]editSnapshot, 0, len(edit.Changes))
	add := func(path string) {
		if path == "" || seen[path] {
			return
		}
		seen[path] = true
		content, err := os.ReadFile(path)
		if err != nil {
			snapshots = append(snapshots, editSnapshot{path: path})
			return
		}
		snapshots = append(snapshots, editSnapshot{path: path, content: content, exists: true})
	}
	for _, change := range edit.DocumentChanges {
		add(pathFromURI(change.URI))
		add(pathFromURI(change.OldURI))
		add(pathFromURI(change.NewURI))
		if change.TextDocument != nil {
			add(pathFromURI(change.TextDocument.URI))
		}
	}
	for uri := range edit.Changes {
		add(pathFromURI(uri))
	}
	return snapshots
}

// restoreEditSnapshots puts every captured path back. It runs in reverse so a
// file this edit renamed is restored before the path it came from is written.
// A recursive directory delete cannot be undone this way; it is the one shape
// the snapshot misses, and it stays last in the server's list.
func restoreEditSnapshots(snapshots []editSnapshot) {
	for index := len(snapshots) - 1; index >= 0; index-- {
		snapshot := snapshots[index]
		if !snapshot.exists {
			_ = os.Remove(snapshot.path)
			continue
		}
		_ = writeFileAtomic(snapshot.path, snapshot.content)
	}
}

// writeFileAtomic replaces a file through a temporary sibling, so an
// interrupted write can never leave a half-written source file.
func writeFileAtomic(path string, data []byte) error {
	info, err := os.Stat(path)
	mode := os.FileMode(0o644)
	if err == nil {
		mode = info.Mode().Perm()
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".idea-editor-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}

func applyCreateFile(change DocumentChange) error {
	path := pathFromURI(change.URI)
	if path == "" {
		return fmt.Errorf("create file without a path")
	}
	options := change.Options
	if _, err := os.Stat(path); err == nil {
		if options != nil && options.IgnoreIfExists {
			return nil
		}
		if options == nil || !options.Overwrite {
			return fmt.Errorf("%s already exists", filepath.Base(path))
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	return file.Close()
}

func applyRenameFile(change DocumentChange) error {
	from, to := pathFromURI(change.OldURI), pathFromURI(change.NewURI)
	if from == "" || to == "" {
		return fmt.Errorf("rename without both paths")
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	if _, err := os.Stat(to); err == nil && (change.Options == nil || !change.Options.Overwrite) {
		return fmt.Errorf("%s already exists", filepath.Base(to))
	}
	return os.Rename(from, to)
}

func applyDeleteFile(change DocumentChange) error {
	path := pathFromURI(change.URI)
	if path == "" {
		return nil
	}
	if change.Options != nil && change.Options.Recursive {
		return os.RemoveAll(path)
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// applyTextEdits applies edits in reverse document order so earlier offsets
// stay valid while the later ones are rewritten.
func applyTextEdits(content string, edits []WorkspaceEditEntry) (string, error) {
	type span struct {
		start int
		end   int
		text  string
	}
	spans := make([]span, 0, len(edits))
	for _, edit := range edits {
		start, err := offsetFor(content, edit.Range.Start)
		if err != nil {
			return "", err
		}
		end, err := offsetFor(content, edit.Range.End)
		if err != nil {
			return "", err
		}
		if end < start {
			start, end = end, start
		}
		spans = append(spans, span{start, end, edit.NewText})
	}
	sort.SliceStable(spans, func(i, j int) bool {
		if spans[i].start == spans[j].start {
			return spans[i].end > spans[j].end
		}
		return spans[i].start > spans[j].start
	})
	// Overlapping edits mean the ranges do not describe this text any more;
	// applying them anyway would silently duplicate or drop code.
	for i := 0; i+1 < len(spans); i++ {
		if spans[i+1].end > spans[i].start {
			return "", fmt.Errorf("overlapping edits at byte %d", spans[i+1].end)
		}
	}
	for _, item := range spans {
		if item.start < 0 || item.end > len(content) || item.start > item.end {
			return "", fmt.Errorf("edit range out of bounds")
		}
		content = content[:item.start] + item.text + content[item.end:]
	}
	return content, nil
}

// splitLineSpans returns the byte span of every line, terminator excluded (a
// CRLF's "\r" is not part of the line). A trailing newline produces a final
// empty line, which is a legal position for the server to reference.
func splitLineSpans(content string) [][2]int {
	spans := make([][2]int, 0, 128)
	start := 0
	for index := 0; index < len(content); index++ {
		if content[index] != '\n' {
			continue
		}
		end := index
		if end > start && content[end-1] == '\r' {
			end--
		}
		spans = append(spans, [2]int{start, end})
		start = index + 1
	}
	spans = append(spans, [2]int{start, len(content)})
	return spans
}

// offsetFor converts an LSP position into a byte offset. LSP counts characters
// in UTF-16 code units, so a CJK character or an emoji before the caret makes a
// byte count wrong — the same class of mistake silently corrupts an import that
// lands on a line with a Chinese comment.
//
// A line past the end of the file is an error: appending there would put code
// in a place the server never meant. A character past the end of its line is
// clamped to the line end, because that is what servers mean by it.
func offsetFor(content string, position EditPosition) (int, error) {
	spans := splitLineSpans(content)
	line := position.Line
	if line < 0 {
		line = 0
	}
	if line >= len(spans) {
		return 0, fmt.Errorf("position line %d is past the end of the file (%d lines)", position.Line, len(spans))
	}
	base, end := spans[line][0], spans[line][1]
	if position.Character <= 0 {
		return base, nil
	}
	units := 0
	offset := base
	for _, r := range content[base:end] {
		if units >= position.Character {
			break
		}
		units += utf16Length(r)
		offset += utf8.RuneLen(r)
	}
	if offset > end {
		offset = end
	}
	return offset, nil
}

// utf16Length is the number of UTF-16 code units one rune occupies.
func utf16Length(r rune) int {
	if r >= 0x10000 {
		return 2
	}
	return 1
}

// decodeWorkspaceEdit reads an edit payload that may arrive either as the
// result of textDocument/rename or inside workspace/applyEdit params.
func decodeWorkspaceEdit(raw json.RawMessage) (*WorkspaceEdit, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var edit WorkspaceEdit
	if err := json.Unmarshal(raw, &edit); err != nil {
		return nil, err
	}
	if len(edit.Changes) == 0 && len(edit.DocumentChanges) == 0 {
		return nil, nil
	}
	return &edit, nil
}
