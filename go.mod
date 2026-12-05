module github.com/example/idea-editor

go 1.26.0

// Pin the build toolchain to a release whose standard library carries no known
// advisories. The `go` directive above states the language requirement (left
// untouched); this line only says which toolchain to build with, so a
// GOWORK=off build does not fall back to an older, vulnerable base install.
// govulncheck: default base toolchain reported 11 stdlib vulnerabilities,
// go1.27.4 reports none.
toolchain go1.27.4

require (
	github.com/fsnotify/fsnotify v1.10.1
	github.com/wailsapp/wails/v3 v3.1.0
)

require (
	github.com/coder/websocket v1.8.14 // indirect
	github.com/ebitengine/purego v0.11.1 // indirect
	github.com/go-ole/go-ole v1.3.0 // indirect
	github.com/godbus/dbus/v5 v5.2.2 // indirect
	golang.org/x/sys v0.48.0 // indirect
	golang.org/x/term v0.46.0 // indirect
)
