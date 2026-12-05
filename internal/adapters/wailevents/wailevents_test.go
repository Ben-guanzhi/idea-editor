package wailevents

import "testing"

// The emitter must be safe before any application exists: tests and early
// startup call it with a nil app, which silently drops the event.
func TestFilesChangedWithoutApplicationIsNoOp(t *testing.T) {
	Emitter{}.FilesChanged([]string{"a.txt", "b.txt"})
	Emitter{}.FilesChanged(nil)
}
