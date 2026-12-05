package projectindex

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"
)

// Port-level tests for the service orchestration: cache/invalidation counting,
// exact validation errors and the debounced batch emission. The filesystem and
// fsnotify are faked here so timing stays deterministic; the real end-to-end
// path (real walk + real fsnotify + debounce) is covered by the cmd-level
// characterization tests.

type fakeWalker struct {
	walks int
	files []string
}

func (f *fakeWalker) RelativeFiles(root string) ([]string, error) {
	f.walks++
	return append([]string(nil), f.files...), nil
}

type fakeChanges struct {
	stream chan string
	stop   func() error
	calls  int
}

func (f *fakeChanges) Watch(root string) (<-chan string, func() error, error) {
	f.calls++
	if f.stream == nil {
		f.stream = make(chan string)
	}
	stop := f.stop
	if stop == nil {
		stop = func() error { return nil }
	}
	return f.stream, stop, nil
}

type fakeEmitter struct {
	signal  chan struct{}
	batches [][]string
}

func newFakeEmitter() (*fakeEmitter, <-chan struct{}) {
	signal := make(chan struct{}, 64)
	return &fakeEmitter{signal: signal}, signal
}

func (f *fakeEmitter) FilesChanged(paths []string) {
	f.batches = append(f.batches, paths)
	f.signal <- struct{}{}
}

func TestBuildIndexCachesUntilInvalidated(t *testing.T) {
	// The walker is fake but the root must be a real directory: the service
	// validates it with a real os.Stat before walking.
	root := t.TempDir()
	walker := &fakeWalker{files: []string{"a.txt", "b.txt"}}
	service := New(walker, &fakeChanges{}, &fakeEmitter{})

	if _, err := service.BuildIndex(root); err != nil {
		t.Fatalf("BuildIndex: %v", err)
	}
	if _, err := service.BuildIndex(root); err != nil {
		t.Fatalf("BuildIndex (cached): %v", err)
	}
	if walker.walks != 1 {
		t.Fatalf("walks = %d, want 1 (second call must hit the cache)", walker.walks)
	}

	service.Touch(filepath.Join(root, "b.txt")) // already indexed: cache stays fresh
	if _, err := service.BuildIndex(root); err != nil {
		t.Fatalf("BuildIndex: %v", err)
	}
	if walker.walks != 1 {
		t.Fatalf("walks = %d, want 1 (touching an indexed path keeps the cache)", walker.walks)
	}

	service.Touch(filepath.Join(root, "c.txt")) // unknown: marks stale
	if _, err := service.BuildIndex(root); err != nil {
		t.Fatalf("BuildIndex: %v", err)
	}
	if walker.walks != 2 {
		t.Fatalf("walks = %d, want 2 (touching an unknown path invalidates)", walker.walks)
	}

	service.Invalidate()
	if _, err := service.BuildIndex(root); err != nil {
		t.Fatalf("BuildIndex: %v", err)
	}
	if walker.walks != 3 {
		t.Fatalf("walks = %d, want 3 (Invalidate forces a re-walk)", walker.walks)
	}
}

func TestBuildIndexSwitchingRootsReWalks(t *testing.T) {
	walker := &fakeWalker{files: []string{"a.txt"}}
	service := New(walker, &fakeChanges{}, &fakeEmitter{})
	if _, err := service.BuildIndex(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if _, err := service.BuildIndex(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if walker.walks != 2 {
		t.Fatalf("walks = %d, want 2 (a different root is never cached)", walker.walks)
	}
}

func TestBuildIndexValidationErrors(t *testing.T) {
	service := New(&fakeWalker{}, &fakeChanges{}, &fakeEmitter{})

	if _, err := service.BuildIndex("   "); err == nil || err.Error() != "no project selected" {
		t.Fatalf("empty root error = %v, want %q", err, "no project selected")
	}
	file := filepath.Join(t.TempDir(), "file.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := service.BuildIndex(file)
	if err == nil || err.Error() != fmt.Sprintf("%s is not a directory", file) {
		t.Fatalf("file root error = %v, want %q", err, fmt.Sprintf("%s is not a directory", file))
	}
	if _, err := service.BuildIndex(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("a missing root must be an error")
	}
}

func TestTouchWithoutProjectIsNoOp(t *testing.T) {
	walker := &fakeWalker{}
	service := New(walker, &fakeChanges{}, &fakeEmitter{})
	service.Touch(filepath.Join(t.TempDir(), "x.txt"))
	if walker.walks != 0 {
		t.Fatalf("touch before any build must not schedule work (walks=%d)", walker.walks)
	}
}

func TestWatchLoopBatchesAndSorts(t *testing.T) {
	emitter, signal := newFakeEmitter()
	service := New(&fakeWalker{}, &fakeChanges{}, emitter)

	stream := make(chan string, 8)
	changes := &fakeChanges{stream: stream}
	service.changes = changes
	if err := service.StartWatch("/proj"); err != nil {
		t.Fatalf("StartWatch: %v", err)
	}

	// A burst of paths lands as exactly one sorted batch after the debounce.
	stream <- "z.txt"
	stream <- "a.txt"
	stream <- "m.txt"
	select {
	case <-signal:
	case <-time.After(3 * time.Second):
		t.Fatal("no batch emitted within 3s")
	}
	if len(emitter.batches) != 1 {
		t.Fatalf("batches = %v, want exactly one", emitter.batches)
	}
	if !sort.StringsAreSorted(emitter.batches[0]) || len(emitter.batches[0]) != 3 {
		t.Fatalf("batch = %v, want three sorted paths", emitter.batches[0])
	}
	if err := service.StopWatch(); err != nil {
		t.Fatalf("StopWatch: %v", err)
	}
}

func TestStartWatchReplacesAndRejectsEmptyRoot(t *testing.T) {
	changes := &fakeChanges{}
	service := New(&fakeWalker{}, changes, &fakeEmitter{})
	if err := service.StartWatch("  "); err == nil || err.Error() != "no project root" {
		t.Fatalf("empty root error = %v, want %q", err, "no project root")
	}
	if err := service.StartWatch("/proj1"); err != nil {
		t.Fatal(err)
	}
	if err := service.StartWatch("/proj2"); err != nil {
		t.Fatal(err)
	}
	if changes.calls != 2 {
		t.Fatalf("Watch calls = %d, want 2", changes.calls)
	}
	if err := service.StopWatch(); err != nil {
		t.Fatal(err)
	}
}

func TestChangeSourceWatchErrorIsPropagated(t *testing.T) {
	want := errors.New("no watcher backend")
	service := New(&fakeWalker{}, failingChanges{err: want}, &fakeEmitter{})
	if err := service.StartWatch("/proj"); !errors.Is(err, want) {
		t.Fatalf("StartWatch error = %v, want %v", err, want)
	}
}

type failingChanges struct{ err error }

func (f failingChanges) Watch(root string) (<-chan string, func() error, error) {
	return nil, nil, f.err
}
