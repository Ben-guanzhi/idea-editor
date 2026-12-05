// Package projectindex owns the open project's file index and its watcher:
// build/cache/invalidate semantics plus the debounced files:changed stream.
// It depends only on its ports and the pure domain rules; the cmd layer wires
// real adapters (filesystem walker, fsnotify source, wails emitter).
package projectindex

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/example/idea-editor/internal/domain/fileindex"
)

// FileWalker collects the indexable files of a project as slash-separated
// paths relative to root, in lexical walk order.
type FileWalker interface {
	RelativeFiles(root string) ([]string, error)
}

// ChangeSource streams raw filesystem event paths for a watched root. The
// returned stop function is idempotent and always returns nil.
type ChangeSource interface {
	Watch(root string) (<-chan string, func() error, error)
}

// Emitter forwards debounced change batches to the UI.
type Emitter interface {
	FilesChanged(paths []string)
}

// debounce: a save bursts into several events (create/rename/write); one
// refresh per burst is enough.
const debounce = 400 * time.Millisecond

// Service holds the cached index of the open project and its watch loop.
type Service struct {
	walker  FileWalker
	changes ChangeSource
	emit    Emitter

	mu        sync.Mutex
	root      string   // absolute root the cache belongs to
	files     []string // slash-relative paths, sorted
	truncated bool
	stale     bool

	watchStop func() error
}

// New wires the service to its adapters.
func New(w FileWalker, c ChangeSource, e Emitter) *Service {
	return &Service{walker: w, changes: c, emit: e}
}

// BuildIndex walks the project once and caches the relative file list.
// Repeated calls are cheap until the index is invalidated.
func (s *Service) BuildIndex(root string) (fileindex.Index, error) {
	if strings.TrimSpace(root) == "" {
		return fileindex.Index{}, fmt.Errorf("no project selected")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return fileindex.Index{}, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return fileindex.Index{}, err
	}
	if !info.IsDir() {
		return fileindex.Index{}, fmt.Errorf("%s is not a directory", root)
	}

	s.mu.Lock()
	if s.root == abs && !s.stale {
		cached := fileindex.Index{
			Root:      abs,
			Files:     append([]string(nil), s.files...),
			Truncated: s.truncated,
		}
		s.mu.Unlock()
		return cached, nil
	}
	s.mu.Unlock()

	files, err := s.walker.RelativeFiles(abs)
	if err != nil {
		return fileindex.Index{}, err
	}
	idx := fileindex.Build(abs, files)

	s.mu.Lock()
	s.root = abs
	s.files = idx.Files
	s.truncated = idx.Truncated
	s.stale = false
	s.mu.Unlock()
	return idx, nil
}

// Touch marks the cache stale when a written path is not indexed yet (new
// file, or a project that was never indexed).
func (s *Service) Touch(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.root == "" {
		return
	}
	rel, err := filepath.Rel(s.root, path)
	if err != nil {
		s.stale = true
		return
	}
	relSlash := filepath.ToSlash(rel)
	for _, existing := range s.files {
		if existing == relSlash {
			return
		}
	}
	s.stale = true
}

// Invalidate forces the next BuildIndex call to re-walk.
func (s *Service) Invalidate() {
	s.mu.Lock()
	s.stale = true
	s.mu.Unlock()
}

// StartWatch begins watching a project root, replacing any previous watch.
func (s *Service) StartWatch(root string) error {
	root = strings.TrimSpace(root)
	if root == "" {
		return fmt.Errorf("no project root")
	}
	_ = s.StopWatch()
	stream, stop, err := s.changes.Watch(root)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.watchStop = stop
	s.mu.Unlock()
	go s.watchLoop(stream)
	return nil
}

// StopWatch ends the current watch. It is safe to call when none is running.
func (s *Service) StopWatch() error {
	s.mu.Lock()
	stop := s.watchStop
	s.watchStop = nil
	s.mu.Unlock()
	if stop != nil {
		return stop()
	}
	return nil
}

func (s *Service) watchLoop(stream <-chan string) {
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
		s.emit.FilesChanged(paths)
	}
	for {
		select {
		case path, ok := <-stream:
			if !ok {
				return
			}
			pending[path] = true
			timer.Reset(debounce)
		case <-timer.C:
			flush()
		}
	}
}
