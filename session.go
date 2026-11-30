package main

import (
	"sync"
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// The window close hook runs on the UI thread and cannot wait for the browser,
// so the frontend reports how many buffers are dirty and answers the resulting
// prompt with ConfirmClose().
var (
	unsavedMu        sync.Mutex
	unsavedFileCount int
	closeAllowed     atomic.Bool
)

// SetUnsavedFileCount records how many open editor tabs hold unsaved changes.
// The frontend calls it whenever the dirty set changes.
func (s *IDEService) SetUnsavedFileCount(count int) {
	if count < 0 {
		count = 0
	}
	unsavedMu.Lock()
	unsavedFileCount = count
	unsavedMu.Unlock()
}

// ConfirmClose acknowledges the "unsaved changes" prompt and quits the app.
func (s *IDEService) ConfirmClose() {
	closeAllowed.Store(true)
	if app := application.Get(); app != nil {
		app.Quit()
	}
}

// UnsavedFileCount exposes the last reported count (also handy for debugging).
func (s *IDEService) UnsavedFileCount() int {
	return currentUnsavedFileCount()
}

func currentUnsavedFileCount() int {
	unsavedMu.Lock()
	defer unsavedMu.Unlock()
	return unsavedFileCount
}

// shouldBlockClose reports whether closing the window would discard edits.
func shouldBlockClose() bool {
	return !closeAllowed.Load() && currentUnsavedFileCount() > 0
}
