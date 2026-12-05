package localfs

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The adapter contract the service depends on: real fsnotify events arrive on
// the stream, ignored names are dropped, and stopping closes the stream.
func TestChangeSourceWatchStreamsAndStops(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}

	source := ChangeSource{}
	stream, stop, err := source.Watch(root)
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}

	target := filepath.Join(root, "src", "App.java")
	if err := os.WriteFile(target, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(5 * time.Second)
	for {
		select {
		case path, ok := <-stream:
			if !ok {
				t.Fatal("stream closed before the expected event arrived")
			}
			if path == target {
				goto found
			}
		case <-deadline:
			t.Fatalf("event for %s did not arrive within 5s", target)
		}
	}
found:
	// Ignored names never reach the stream. The window may legitimately carry
	// duplicate events for the first write (fsnotify can report a write
	// twice); only the ignored name itself is a failure.
	if err := os.WriteFile(filepath.Join(root, "scratch.tmp"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	deadline = time.After(800 * time.Millisecond)
	for {
		select {
		case path, ok := <-stream:
			if !ok {
				t.Fatal("stream closed during the ignore window")
			}
			if filepath.Base(path) == "scratch.tmp" {
				t.Fatalf("ignored path %q reached the stream", path)
			}
		case <-deadline:
			goto windowDone
		}
	}
windowDone:
	if err := stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}
	// Stopping twice is fine and the stream closes.
	if err := stop(); err != nil {
		t.Fatalf("stop (idempotent): %v", err)
	}
	select {
	case _, ok := <-stream:
		if ok {
			t.Fatal("stream still open after stop")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stream did not close within 2s of stop")
	}
}

// RelativeFiles skips index-excluded directories and dot dirs, and keeps dot
// files, reporting slash-separated relative paths.
func TestWalkerRelativeFiles(t *testing.T) {
	root := t.TempDir()
	kept := []string{"README.md", ".gitignore", "src/main/java/App.java"}
	skipped := []string{
		"node_modules/x/index.js",
		"target/classes/App.class",
		"dist/bundle.js",
		"build/output.txt",
		"out/production/App.class",
		"vendor/x/x.go",
		".git/HEAD",
		".idea/workspace.xml",
		"custom/.hidden-dir/file.txt", // any dot dir is skipped
	}
	for _, rel := range append(append([]string(nil), kept...), skipped...) {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	files, err := Walker{}.RelativeFiles(root)
	if err != nil {
		t.Fatalf("RelativeFiles: %v", err)
	}
	got := map[string]bool{}
	for _, f := range files {
		got[f] = true
	}
	for _, rel := range kept {
		if !got[rel] {
			t.Fatalf("file %q missing from index: %v", rel, files)
		}
	}
	for _, rel := range skipped {
		if got[rel] {
			t.Fatalf("file %q must not be indexed: %v", rel, files)
		}
	}
}
