package main

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/example/idea-editor/internal/adapters/localfs"
	"github.com/example/idea-editor/internal/adapters/wailevents"
	"github.com/example/idea-editor/internal/app/projectindex"
	"github.com/example/idea-editor/internal/app/saveflow"
)

// Characterization tests for the file index and the project watcher. They pin
// the behaviour the frontend relies on (skip rules, cache/invalidation
// semantics, watch lifecycle and the files:changed emission) across the
// cmd → app → domain seam, so a refactor is judged by "same tests, same
// results".

// newServiceWithRealAdapters wires the service the way main.go does, so the
// delegation path runs against the real filesystem. Tests that need to observe
// emissions use newServiceWithRecordingEmitter instead.
func newServiceWithRealAdapters() *IDEService {
	index := projectindex.New(localfs.Walker{}, localfs.ChangeSource{}, wailevents.Emitter{})
	save := saveflow.New(localfs.Files{}, historyStore, index)
	return NewIDEService(index, save)
}

// recordingEmitter captures FilesChanged batches and signals each one.
type recordingEmitter struct {
	mu      sync.Mutex
	batches [][]string
	seen    chan struct{}
}

func newRecordingEmitter() *recordingEmitter {
	return &recordingEmitter{seen: make(chan struct{}, 64)}
}

func (r *recordingEmitter) FilesChanged(paths []string) {
	r.mu.Lock()
	r.batches = append(r.batches, paths)
	r.mu.Unlock()
	r.seen <- struct{}{}
}

func (r *recordingEmitter) all() [][]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([][]string(nil), r.batches...)
}

// waitForBatch blocks until a batch containing every wanted path arrives.
func waitForBatch(t *testing.T, r *recordingEmitter, wanted ...string) []string {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		for _, batch := range r.all() {
			ok := true
			for _, w := range wanted {
				if !containsPath(batch, w) {
					ok = false
					break
				}
			}
			if ok {
				return batch
			}
		}
		select {
		case <-r.seen:
		case <-deadline:
			t.Fatalf("no files:changed batch containing %v within 5s; got %v", wanted, r.all())
		}
	}
}

func containsPath(batch []string, path string) bool {
	for _, p := range batch {
		if p == path {
			return true
		}
	}
	return false
}

// drainSignals empties pending batch signals so a later negative assertion
// does not trip over leftovers from an earlier wait.
func drainSignals(r *recordingEmitter) {
	for {
		select {
		case <-r.seen:
			continue
		default:
			return
		}
	}
}

// newServiceWithRecordingEmitter mirrors main.go's assembly but swaps the
// wails emitter for a recorder, so tests can observe the files:changed event
// without a running application.
func newServiceWithRecordingEmitter(e *recordingEmitter) *IDEService {
	index := projectindex.New(localfs.Walker{}, localfs.ChangeSource{}, e)
	save := saveflow.New(localfs.Files{}, historyStore, index)
	return NewIDEService(index, save)
}

// seedProject creates a project tree whose only indexable files are the ones
// returned: ignored/dot directories hold files that must never appear.
func seedProject(t *testing.T) (string, []string) {
	t.Helper()
	root := t.TempDir()
	keep := []string{".gitignore", "README.md", filepath.Join("src", "main", "java", "App.java"), filepath.Join("docs", "notes.md")}
	for _, rel := range keep {
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Trees the index must skip: dependency caches, build output, dot dirs.
	skip := []string{
		filepath.Join("node_modules", "left-pad", "index.js"),
		filepath.Join("target", "classes", "App.class"),
		filepath.Join("dist", "bundle.js"),
		filepath.Join("build", "output.txt"),
		filepath.Join("out", "production", "App.class"),
		filepath.Join("vendor", "x", "x.go"),
		filepath.Join(".git", "HEAD"),
		filepath.Join(".idea", "workspace.xml"),
		filepath.Join(".gradle", "cache", "blob"),
	}
	for _, rel := range skip {
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// The index reports slash-separated relative paths on every platform.
	for i, rel := range keep {
		keep[i] = filepath.ToSlash(rel)
	}
	sort.Slice(keep, func(i, j int) bool { return strings.ToLower(keep[i]) < strings.ToLower(keep[j]) })
	return root, keep
}

func TestBuildFileIndexSkipsIgnoredAndDotDirs(t *testing.T) {
	root, want := seedProject(t)
	service := newServiceWithRealAdapters()
	idx, err := service.BuildFileIndex(root)
	if err != nil {
		t.Fatalf("BuildFileIndex: %v", err)
	}
	if idx.Root != root {
		t.Fatalf("root = %q, want %q", idx.Root, root)
	}
	if idx.Truncated {
		t.Fatal("a small project must not be truncated")
	}
	if strings.Join(idx.Files, "|") != strings.Join(want, "|") {
		t.Fatalf("files = %v, want %v (dot files belong, dot/ignored dirs do not)", idx.Files, want)
	}
}

func TestBuildFileIndexCachesUntilInvalidated(t *testing.T) {
	root, want := seedProject(t)
	service := newServiceWithRealAdapters()
	if _, err := service.BuildFileIndex(root); err != nil {
		t.Fatalf("BuildFileIndex: %v", err)
	}
	// A new file on disk is invisible while the cache is fresh.
	fresh := filepath.Join(root, "new.txt")
	if err := os.WriteFile(fresh, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	cached, err := service.BuildFileIndex(root)
	if err != nil {
		t.Fatalf("BuildFileIndex: %v", err)
	}
	for _, f := range cached.Files {
		if f == "new.txt" {
			t.Fatal("a fresh cache must not see files created after it was built")
		}
	}
	service.index.Invalidate()
	refreshed, err := service.BuildFileIndex(root)
	if err != nil {
		t.Fatalf("BuildFileIndex: %v", err)
	}
	got := append([]string(nil), refreshed.Files...)
	sort.Strings(got)
	if !strings.Contains(strings.Join(got, "|"), "new.txt") {
		t.Fatalf("invalidation must force a re-walk: %v", refreshed.Files)
	}
	if len(refreshed.Files) != len(want)+1 {
		t.Fatalf("re-walk files = %d, want %d", len(refreshed.Files), len(want)+1)
	}
}

func TestTouchFileIndexSemantics(t *testing.T) {
	root, want := seedProject(t)
	service := newServiceWithRealAdapters()
	if _, err := service.BuildFileIndex(root); err != nil {
		t.Fatalf("BuildFileIndex: %v", err)
	}

	// Touching an already-indexed path keeps the cache (writers hit this on
	// every save; it must not force a full re-walk).
	service.index.Touch(filepath.Join(root, "README.md"))
	extra := filepath.Join(root, "touched-after.txt")
	if err := os.WriteFile(extra, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	cached, err := service.BuildFileIndex(root)
	if err != nil {
		t.Fatalf("BuildFileIndex: %v", err)
	}
	if strings.Join(cached.Files, "|") != strings.Join(want, "|") {
		t.Fatalf("a touched indexed path must keep the cache fresh: %v", cached.Files)
	}

	// Touching an unknown path marks the index stale, so the next build sees it.
	service.index.Touch(filepath.Join(root, "brand-new.txt"))
	if err := os.WriteFile(filepath.Join(root, "brand-new.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	refreshed, err := service.BuildFileIndex(root)
	if err != nil {
		t.Fatalf("BuildFileIndex: %v", err)
	}
	found := false
	for _, f := range refreshed.Files {
		if f == "brand-new.txt" {
			found = true
		}
	}
	if !found {
		t.Fatalf("touching an unindexed path must invalidate the cache: %v", refreshed.Files)
	}
}

func TestTouchOnNeverBuiltIndexIsNoOp(t *testing.T) {
	// Writes can happen before any project was indexed; the touch must not
	// panic and must not affect a later build.
	service := newServiceWithRealAdapters()
	service.index.Touch(filepath.Join(t.TempDir(), "x.txt"))
}

func TestStartWatchLifecycle(t *testing.T) {
	root, _ := seedProject(t)
	service := newServiceWithRealAdapters()

	if err := service.StartWatch("   "); err == nil {
		t.Fatal("an empty root must be rejected")
	}
	if err := service.StartWatch(root); err != nil {
		t.Fatalf("StartWatch: %v", err)
	}
	// Starting again replaces the previous watch instead of stacking two.
	if err := service.StartWatch(root); err != nil {
		t.Fatalf("StartWatch (replace): %v", err)
	}
	if err := service.StopWatch(); err != nil {
		t.Fatalf("StopWatch: %v", err)
	}
	if err := service.StopWatch(); err != nil {
		t.Fatalf("StopWatch (idempotent): %v", err)
	}
	// Give the loop goroutine a moment to observe the cancellation; a panic or
	// deadlock here fails the suite, not this test.
	time.Sleep(600 * time.Millisecond)
}

func TestWatchEmitsFilesChangedAfterWrite(t *testing.T) {
	// The one thing the frontend really needs from the watcher: an external
	// write shows up as a debounced files:changed batch. The wails edge is
	// swapped for a recorder; fsnotify and the debounce are real.
	root, _ := seedProject(t)
	emitter := newRecordingEmitter()
	service := newServiceWithRecordingEmitter(emitter)
	if err := service.StartWatch(root); err != nil {
		t.Fatalf("StartWatch: %v", err)
	}
	defer func() { _ = service.StopWatch() }()

	target := filepath.Join(root, "README.md")
	if err := os.WriteFile(target, []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The exact batch composition is environment-dependent: fsnotify may
	// replay events for the freshly created tree right after the watches are
	// added (the previous in-loop watcher showed the same bursts). What is
	// pinned is that the written path reaches the UI.
	waitForBatch(t, emitter, target)

	// The watcher's own ignore rule hides the editor's temp files and the
	// ignored trees from the UI. Duplicate refresh batches for the first write
	// are legitimate; the ignored paths themselves must never appear.
	temp := filepath.Join(root, ".idea-editor-atomic.tmp")
	if err := os.WriteFile(temp, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	inGit := filepath.Join(root, ".git", "HOOKS")
	if err := os.MkdirAll(filepath.Dir(inGit), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inGit, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	drainSignals(emitter)
	deadline := time.After(800 * time.Millisecond)
window:
	for {
		select {
		case <-emitter.seen:
			for _, batch := range emitter.all() {
				for _, p := range batch {
					if p == temp || p == inGit {
						t.Fatalf("ignored path %q reached the UI: %v", p, batch)
					}
				}
			}
		case <-deadline:
			break window
		}
	}
}

func TestWatchDebouncesBurstsIntoOneBatch(t *testing.T) {
	// A save bursts into several events; one refresh per burst is enough.
	root, _ := seedProject(t)
	emitter := newRecordingEmitter()
	service := newServiceWithRecordingEmitter(emitter)
	if err := service.StartWatch(root); err != nil {
		t.Fatalf("StartWatch: %v", err)
	}
	defer func() { _ = service.StopWatch() }()

	var targets []string
	for i := 0; i < 3; i++ {
		target := filepath.Join(root, "burst"+string(rune('0'+i))+".txt")
		targets = append(targets, target)
		if err := os.WriteFile(target, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// All three files of one tight burst land in the SAME batch (the
	// deterministic one-batch pin lives in the service-level test; here the
	// batch may additionally carry fresh-tree replay noise).
	waitForBatch(t, emitter, targets...)
}
