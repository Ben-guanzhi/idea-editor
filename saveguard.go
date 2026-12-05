package main

// SaveFile writes a buffer only while the file on disk still holds the content
// the buffer was loaded from.
//
// It returns false without writing when something else changed the file since
// it was opened — a formatter, a build, a checkout, another editor — because
// writing the buffer then is the last way this editor can silently destroy
// someone's work. The caller asks the user and forces the write with WriteFile,
// which still snapshots the replaced content into local history.
func (s *IDEService) SaveFile(path, content, expected string) (bool, error) {
	// The decision rule and the history quota live in internal/domain/save;
	// the orchestration in internal/app/saveflow; this method is the
	// transport binding the frontend calls.
	return s.save.Save(path, content, expected)
}
