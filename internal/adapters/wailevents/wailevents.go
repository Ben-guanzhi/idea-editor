// Package wailevents forwards app-side change notifications to the Wails
// frontend. The event names are part of the frontend contract; do not rename
// them.
package wailevents

import "github.com/wailsapp/wails/v3/pkg/application"

// Emitter emits UI events. It is safe to use before the application exists
// (and in tests): a nil application silently drops the event.
type Emitter struct{}

// FilesChanged tells the frontend which paths changed on disk.
func (Emitter) FilesChanged(paths []string) {
	if app := application.Get(); app != nil {
		_ = app.Event.Emit("files:changed", paths)
	}
}
