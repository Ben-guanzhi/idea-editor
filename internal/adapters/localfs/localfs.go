// Package localfs implements the projectindex ports against the real
// filesystem: a directory walk for the index and fsnotify for change events.
// It is the only place in this slice that touches disk watching.
package localfs

import (
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"github.com/example/idea-editor/internal/domain/fileindex"
	"github.com/example/idea-editor/internal/domain/watch"
	"github.com/fsnotify/fsnotify"
)

// Walker collects relative file paths for the Quick Open index.
type Walker struct{}

// RelativeFiles walks root in lexical order, skipping index-excluded
// directories, and returns slash-separated paths relative to root. A walk
// error (for example a directory that vanished mid-walk) is tolerated the way
// the previous in-service walker tolerated it: the readable part is returned.
func (Walker) RelativeFiles(root string) ([]string, error) {
	files := make([]string, 0, 1024)
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if entry != nil && entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			if path != root && fileindex.SkipDirName(entry.Name()) {
				return fs.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return nil
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	return files, nil
}

// ChangeSource streams raw fsnotify event paths for a watched root.
type ChangeSource struct{}

// Watch registers every existing directory under root (skipping ignored
// trees), expands into directories created later, and forwards each event
// path on the returned stream. The stream closes when the watch is stopped.
func (ChangeSource) Watch(root string) (<-chan string, func() error, error) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, nil, err
	}
	if err := addWatchDirs(watcher, root); err != nil {
		watcher.Close()
		return nil, nil, err
	}
	stream := make(chan string)
	stop := make(chan struct{})
	var once sync.Once
	go func() {
		defer close(stream)
		for {
			select {
			case <-stop:
				return
			case event, ok := <-watcher.Events:
				if !ok {
					return
				}
				if watch.Ignored(event.Name) {
					continue
				}
				if event.Op&fsnotify.Create != 0 {
					// A new directory may already hold files; watch its tree.
					if info, err := os.Stat(event.Name); err == nil && info.IsDir() {
						addWatchDirs(watcher, event.Name)
					}
				}
				stream <- event.Name
			case _, ok := <-watcher.Errors:
				if !ok {
					return
				}
				// A dropped event is not fatal; the next one re-reports the tree.
			}
		}
	}()
	halt := func() error {
		once.Do(func() {
			close(stop)
			watcher.Close()
		})
		return nil
	}
	return stream, halt, nil
}

// addWatchDirs registers every existing directory under root, skipping the
// ignored trees. Add errors on individual directories are ignored the same way
// the previous loop ignored them.
func addWatchDirs(watcher *fsnotify.Watcher, root string) error {
	return filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !entry.IsDir() {
			return nil
		}
		if path != root && watch.Ignored(path) {
			return filepath.SkipDir
		}
		_ = watcher.Add(path)
		return nil
	})
}
