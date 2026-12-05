package main

// The project watcher keeps the tree, the buffers and git status honest when
// something other than the editor writes a file: a git checkout, a Maven
// build, a teammate's tool. It is event driven (no polling) and only exists
// while a project is open, so an idle editor still costs nothing. The
// mechanics live in internal/app/projectindex and its adapters; these methods
// are the transport bindings the frontend calls.

// StartWatch begins watching a project root, replacing any previous watch.
func (s *IDEService) StartWatch(root string) error {
	return s.index.StartWatch(root)
}

// StopWatch ends the current watch. It is safe to call when none is running.
func (s *IDEService) StopWatch() error {
	return s.index.StopWatch()
}
