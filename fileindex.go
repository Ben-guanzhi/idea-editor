package main

// FileIndex is a snapshot of a project's files, used by Quick Open.
type FileIndex struct {
	Root      string   `json:"root"`
	Files     []string `json:"files"`
	Truncated bool     `json:"truncated"`
}

// The json shape above is part of the generated bindings contract: the type
// stays in package main and its tags do not change. The rules and the cache
// live in internal/app/projectindex; this file is the transport binding the
// frontend calls.

// BuildFileIndex walks the project once and caches the relative file list.
// Repeated calls are cheap until the index is invalidated.
func (s *IDEService) BuildFileIndex(root string) (FileIndex, error) {
	idx, err := s.index.BuildIndex(root)
	if err != nil {
		return FileIndex{}, err
	}
	return FileIndex{Root: idx.Root, Files: idx.Files, Truncated: idx.Truncated}, nil
}
