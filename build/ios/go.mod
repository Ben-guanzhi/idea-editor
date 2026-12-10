// Nested module for the iOS build stubs (Series 8 disposition P-S8-2 option 1R).
//
// Why: build/ios contains wails iOS *library stubs* (package main with
// WailsIOSMain, invoked by WailsAppDelegate in a c-archive build) - it is not
// a standalone desktop program, so `go build ./...` from the repo root failed
// with "function main is undeclared in the main package". A nested go.mod makes
// the Go tool stop at this directory for the parent's ./... patterns, so the
// desktop build is clean while the iOS build keeps working from the repo root
// (it compiles the root main package with -overlay; this directory is not part
// of that package's build).
//
// The stubs import only github.com/wailsapp/wails/v3/pkg/application, so this
// module requires nothing from the parent module.
module github.com/example/idea-editor/build/ios

go 1.26.0

require github.com/wailsapp/wails/v3 v3.1.0

require (
	github.com/coder/websocket v1.8.14 // indirect
	github.com/ebitengine/purego v0.11.1 // indirect
	github.com/go-ole/go-ole v1.3.0 // indirect
	github.com/godbus/dbus/v5 v5.2.2 // indirect
	golang.org/x/sys v0.48.0 // indirect
	golang.org/x/term v0.46.0 // indirect
)
