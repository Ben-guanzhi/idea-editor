package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// A project watcher keeps the tree, the buffers and git status honest when
// something other than the editor writes a file: a git checkout, a Maven build,
// a teammate's tool. It is event driven (no polling) and only exists while a
// project is open, so an idle editor still costs nothing.

const (
	// A save bursts into several events (create/rename/write); one refresh per
	// burst is enough.
	watchDebounce = 400 * time.Millisecond
	// Nothing in these trees is worth repainting, and some of them are huge.
	watchIgnoredDirs = ".git,target,node_modules,build,dist,out,bin,.gradle,.idea"
)

var (
	watchMu      sync.Mutex
	watchCancel  chan struct{}
	watchWorkdir string
)

func watchIgnored(path string) bool {
	name := filepath.Base(path)
	// Our own atomic writes land as a temporary sibling first.
	if strings.HasPrefix(name, ".idea-editor-") || strings.HasSuffix(name, ".tmp") {
		return true
	}
	for _, dir := range strings.Split(watchIgnoredDirs, ",") {
		if name == dir {
			return true
		}
	}
	return false
}

// StartWatch begins watching a project root, replacing any previous watch.
func (s *IDEService) StartWatch(root string) error {
	root = strings.TrimSpace(root)
	if root == "" {
		return fmt.Errorf("no project root")
	}
	_ = s.StopWatch()
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	if err := addWatchDirs(watcher, root); err != nil {
		watcher.Close()
		return err
	}
	cancel := make(chan struct{})
	watchMu.Lock()
	watchCancel = cancel
	watchWorkdir = root
	watchMu.Unlock()
	go watchLoop(watcher, cancel)
	return nil
}

// StopWatch ends the current watch. It is safe to call when none is running.
func (s *IDEService) StopWatch() error {
	watchMu.Lock()
	cancel := watchCancel
	watchCancel = nil
	watchWorkdir = ""
	watchMu.Unlock()
	if cancel != nil {
		close(cancel)
	}
	return nil
}

// addWatchDirs registers every existing directory under root, skipping the
// ignored trees. New directories are added as they appear.
func addWatchDirs(watcher *fsnotify.Watcher, root string) error {
	return filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !entry.IsDir() {
			return nil
		}
		if path != root && watchIgnored(path) {
			return filepath.SkipDir
		}
		_ = watcher.Add(path)
		return nil
	})
}

func watchLoop(watcher *fsnotify.Watcher, cancel <-chan struct{}) {
	defer watcher.Close()
	pending := make(map[string]bool)
	timer := time.NewTimer(time.Hour)
	if !timer.Stop() {
		<-timer.C
	}
	flush := func() {
		if len(pending) == 0 {
			return
		}
		paths := make([]string, 0, len(pending))
		for path := range pending {
			paths = append(paths, path)
		}
		pending = make(map[string]bool)
		sort.Strings(paths)
		if app := application.Get(); app != nil {
			_ = app.Event.Emit("files:changed", paths)
		}
	}
	for {
		select {
		case <-cancel:
			return
		case event, ok := <-watcher.Events:
			if !ok {
				return
			}
			if watchIgnored(event.Name) {
				continue
			}
			if event.Op&fsnotify.Create != 0 {
				if info, err := os.Stat(event.Name); err == nil && info.IsDir() {
					if err := addWatchDirs(watcher, event.Name); err == nil {
						// The new directory may already hold files; report it.
						pending[event.Name] = true
					}
				}
			}
			pending[event.Name] = true
			timer.Reset(watchDebounce)
		case <-timer.C:
			flush()
		case _, ok := <-watcher.Errors:
			if !ok {
				return
			}
			// A dropped event is not fatal; the next one re-reports the tree.
		}
	}
}
