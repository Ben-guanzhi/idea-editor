package main

import "os"

// SaveFile writes a buffer only while the file on disk still holds the content
// the buffer was loaded from.
//
// It returns false without writing when something else changed the file since
// it was opened — a formatter, a build, a checkout, another editor — because
// writing the buffer then is the last way this editor can silently destroy
// someone's work. The caller asks the user and forces the write with WriteFile,
// which still snapshots the replaced content into local history.
func (s *IDEService) SaveFile(path, content, expected string) (bool, error) {
	current, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			return false, err
		}
		// The file is gone: only an empty buffer can claim to be its content.
		if expected != "" {
			return false, nil
		}
	}
	if err == nil && string(current) != expected {
		return false, nil
	}
	if err := s.WriteFile(path, content); err != nil {
		return false, err
	}
	return true, nil
}
