//go:build window

package main

// The app's own window: the system's web view (WebKitGTK on Linux, WebView2 on Windows, WKWebView on macOS) on the
// local server's page, through Wails. Built with -tags window (and gtk3 on Linux, production for a release).

import (
	"log/slog"
	"os"
	"runtime"
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/ahmedturbe/ervin-dev-tools/internal/api"
)

const nativeWindow = true

var (
	// own is the window of this process's server, while it is open or hidden.
	own     *application.WebviewWindow
	ownLock sync.Mutex
)

func init() {
	// The window must run on the main thread (GTK and Cocoa): main() stays on it.
	runtime.LockOSThread()
	// Opening the app again shows the window that was closed (hidden) instead of starting another process.
	api.Route("POST", "/api/window/show", func(*api.Request) (any, error) {
		ownLock.Lock()
		window := own
		ownLock.Unlock()
		if window == nil {
			return api.M{"shown": false}, nil
		}
		window.Show()
		window.UnMinimise()
		window.Focus()
		return api.M{"shown": true}, nil
	})
}

// runWindow shows url in the app's own window. With quit (the window of this process's server), closing the window
// only hides it: the server stays up as it did for a browser window, and the window ends when quit is closed. Without
// quit (a window on another process's server), closing it ends the process.
func runWindow(url string, quit <-chan struct{}) error {
	app := application.New(application.Options{
		Name:        "Ervin Dev Tools",
		Description: "Containers, databases, phones and emulators for any project folder.",
		Logger:      slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: logLevel()})),
		Linux:       application.LinuxOptions{ProgramName: "ervin-dev-tools"},
		Mac:         application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: true},
	})
	window := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title: "Ervin Dev Tools", Width: 1320, Height: 880, MinWidth: 760, MinHeight: 520, URL: url,
	})
	if quit != nil {
		window.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
			event.Cancel()
			window.Hide()
		})
		ownLock.Lock()
		own = window
		ownLock.Unlock()
		go func() { <-quit; app.Quit() }()
		// macOS: a click on the Dock icon of the running app shows the window again.
		app.Event.OnApplicationEvent(events.Mac.ApplicationShouldHandleReopen, func(*application.ApplicationEvent) {
			window.Show()
			window.Focus()
		})
	}
	return app.Run()
}

// logLevel: Wails' own messages are shown from warnings on; EDT_WINDOW_DEBUG=1 shows all of them.
func logLevel() slog.Level {
	if os.Getenv("EDT_WINDOW_DEBUG") != "" {
		return slog.LevelDebug
	}
	return slog.LevelWarn
}
