package main

import (
	"embed"
	"log"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/example/idea-editor/internal/adapters/localfs"
	"github.com/example/idea-editor/internal/adapters/wailevents"
	"github.com/example/idea-editor/internal/app/projectindex"
	"github.com/example/idea-editor/internal/app/saveflow"
)

// Wails uses Go's `embed` package to embed the frontend files into the binary.
// Any files in the frontend/dist folder will be embedded into the binary and
// made available to the frontend.
// See https://pkg.go.dev/embed for more information.

//go:embed all:frontend/dist
var assets embed.FS

// main function serves as the application's entry point. It initializes the application, creates a window,
// and starts a goroutine that emits a time-based event every second. It subsequently runs the application and
// logs any error that might occur.
func main() {

	// Assemble the app services: adapters implement the ports and only the
	// cmd layer knows the concrete types.
	index := projectindex.New(localfs.Walker{}, localfs.ChangeSource{}, wailevents.Emitter{})
	save := saveflow.New(localfs.Files{}, historyStore, index)
	svc := NewIDEService(index, save)

	// Optional MCP stdio server (Series 3): OFF by default, enabled with
	// IDEA_MCP=1. Read-only tools only; see internal/mcpserver for the
	// security boundary (sensitive-path blacklist, no TCP).
	maybeStartMCPServer(svc)

	// Create a new Wails application by providing the necessary options.
	// Variables 'Name' and 'Description' are for application metadata.
	// 'Assets' configures the asset server with the 'FS' variable pointing to the frontend files.
	// 'Bind' is a list of Go struct instances. The frontend has access to the methods of these instances.
	// 'Mac' options tailor the application when running an macOS.
	app := application.New(application.Options{
		Name:        "idea-editor",
		Description: "A demo of using raw HTML & CSS",
		Services: []application.Service{
			application.NewService(svc),
		},
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
		},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: true,
		},
	})

	// Create a new window with the necessary options.
	// 'Title' is the title of the window.
	// 'Mac' options tailor the window when running on macOS.
	// 'BackgroundColour' is the background colour of the window.
	// 'URL' is the URL that will be loaded into the webview.
	window := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title: "Window 1",
		// Window sized to the golden ratio (1000 / 618 ≈ 1.618).
		Width:  1280,
		Height: 800,
		Mac: application.MacWindow{
			InvisibleTitleBarHeight: 50,
			Backdrop:                application.MacBackdropTranslucent,
			TitleBar:                application.MacTitleBarHiddenInset,
		},
		BackgroundColour: application.NewRGB(6, 7, 15),
		URL:              "/",
	})

	// Closing the window with unsaved buffers must ask first: cancel the close
	// and let the frontend confirm through ConfirmClose().
	window.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		if !shouldBlockClose() {
			return
		}
		event.Cancel()
		app.Event.Emit("app:close-requested")
	})

	// Run the application. This blocks until the application has been exited.
	err := app.Run()

	// If an error occurred while running the application, log it and exit.
	if err != nil {
		log.Fatal(err)
	}
}
