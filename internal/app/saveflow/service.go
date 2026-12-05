// Package saveflow orchestrates the guarded save chain: decide whether the
// buffer may replace the disk, snapshot the replaced content into local
// history, write, then tell the file index. It depends only on its ports and
// the domain rules; the cmd layer wires real adapters.
package saveflow

import (
	"os"

	"github.com/example/idea-editor/internal/domain/save"
)

// Files is the disk port: raw read and a write that creates parent dirs.
type Files interface {
	Read(path string) ([]byte, error)
	Write(path string, data []byte) error
}

// HistoryStore snapshots the current disk content of a path before it is
// overwritten. Store is best effort by contract: implementations report
// failures, the caller decides whether to ignore them (saves must never be
// blocked by history).
type HistoryStore interface {
	Store(path string) error
}

// IndexToucher receives the path of every successful write (the file index
// marks unknown paths stale). *projectindex.Service satisfies it directly.
type IndexToucher interface {
	Touch(path string)
}

// Service is the save chain orchestration.
type Service struct {
	files   Files
	history HistoryStore
	index   IndexToucher
}

// New wires the service to its adapters.
func New(f Files, h HistoryStore, i IndexToucher) *Service {
	return &Service{files: f, history: h, index: i}
}

// Save writes content only while the file on disk still holds the content the
// buffer was loaded from. It returns false without writing when something
// else changed the file — a formatter, a build, a checkout, another editor —
// because writing then is the last way this editor can silently destroy
// someone's work.
func (s *Service) Save(path, content, expected string) (bool, error) {
	disk, err := s.files.Read(path)
	exists := err == nil
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	// The domain rule covers all four outcomes: unchanged disk writes, a
	// disk changed by something else refuses, a vanished file writes only
	// when the buffer claims empty content (a brand-new file), and a
	// vanished file with a non-empty expectation refuses (someone deleted
	// it while the buffer held it).
	if save.Decide(exists, disk, expected) == save.Refuse {
		return false, nil
	}
	if err := s.Write(path, content); err != nil {
		return false, err
	}
	return true, nil
}

// Write replaces a file unconditionally: the caller has already confirmed
// (Save refused, or the user accepted the overwrite). The replaced content is
// snapshotted first — history must never block a save, so a Store failure is
// ignored on purpose — and the index hears about the write only after it
// succeeded.
func (s *Service) Write(path, content string) error {
	_ = s.history.Store(path)
	if err := s.files.Write(path, []byte(content)); err != nil {
		return err
	}
	s.index.Touch(path)
	return nil
}
