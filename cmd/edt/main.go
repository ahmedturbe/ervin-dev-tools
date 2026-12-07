// Command edt is Ervin Dev Tools: containers, databases, phones and emulators for any project folder, in its own
// window (built with -tags window), or a window of the browser that is already on the computer.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ahmedturbe/ervin-dev-tools/internal/api"
	_ "github.com/ahmedturbe/ervin-dev-tools/internal/blueprint"
	"github.com/ahmedturbe/ervin-dev-tools/internal/config"
	_ "github.com/ahmedturbe/ervin-dev-tools/internal/db"
	_ "github.com/ahmedturbe/ervin-dev-tools/internal/dockerctl"
	_ "github.com/ahmedturbe/ervin-dev-tools/internal/mobile"
	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
	_ "github.com/ahmedturbe/ervin-dev-tools/internal/routes"
	"github.com/ahmedturbe/ervin-dev-tools/internal/server"
)

const usage = `usage: edt [folder] [--server] [--stop] [--port PORT] [--version]

Containers, databases, phones and emulators for any project folder.

  folder        a project folder to add and open
  --server      start only the server, print its address
  --stop        stop the running server
  --port PORT   the first port to try (default 47900)
  --version     print the version
`

type options struct {
	folder       string
	serverOnly   bool
	stop         bool
	port         int
	printVersion bool
}

func parse(args []string) (options, error) {
	var o options
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--server":
			o.serverOnly = true
		case arg == "--stop":
			o.stop = true
		case arg == "--version" || arg == "-V":
			o.printVersion = true
		case arg == "--help" || arg == "-h":
			fmt.Print(usage)
			os.Exit(0)
		case arg == "--port" || strings.HasPrefix(arg, "--port="):
			value := strings.TrimPrefix(arg, "--port=")
			if arg == "--port" {
				if i+1 >= len(args) {
					return o, fmt.Errorf("--port needs a number")
				}
				i++
				value = args[i]
			}
			port, err := strconv.Atoi(value)
			if err != nil || port < 1 || port > 65535 {
				return o, fmt.Errorf("--port: not a port number: %s", value)
			}
			o.port = port
		case strings.HasPrefix(arg, "-") && arg != "-":
			return o, fmt.Errorf("unknown option %s", arg)
		case o.folder == "":
			o.folder = arg
		default:
			return o, fmt.Errorf("one folder at a time (got %s and %s)", o.folder, arg)
		}
	}
	return o, nil
}

func browsers() []string {
	var found []string
	switch {
	case plat.Windows:
		for _, root := range []string{os.Getenv("PROGRAMFILES(X86)"), os.Getenv("PROGRAMFILES"), os.Getenv("LOCALAPPDATA")} {
			if root == "" {
				continue
			}
			for _, parts := range [][]string{{"Microsoft", "Edge", "Application", "msedge.exe"},
				{"Google", "Chrome", "Application", "chrome.exe"}, {"BraveSoftware", "Brave-Browser", "Application", "brave.exe"}} {
				if path := filepath.Join(append([]string{root}, parts...)...); plat.Exists(path) {
					found = append(found, path)
				}
			}
		}
		for _, name := range []string{"msedge", "chrome"} {
			if path := plat.Which(name); path != "" {
				found = append(found, path)
			}
		}
	case plat.Mac:
		for _, app := range []string{"Google Chrome", "Microsoft Edge", "Brave Browser", "Chromium", "Arc"} {
			if path := "/Applications/" + app + ".app/Contents/MacOS/" + app; plat.Exists(path) {
				found = append(found, path)
			}
		}
	default:
		for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "microsoft-edge",
			"microsoft-edge-stable", "brave-browser", "vivaldi"} {
			if path := plat.Which(name); path != "" {
				found = append(found, path)
			}
		}
	}
	return found
}

// ownWindow says whether the page opens in the app's own window: built with one, and not set to the browser.
func ownWindow() bool {
	window := config.Load().Window
	return nativeWindow && (window == "" || window == "app")
}

// openWindow opens the page as an app window of Chrome, Edge or Brave, or in the default browser.
func openWindow(url string) {
	if window := config.Load().Window; window == "" || window == "app" {
		for _, browser := range browsers() {
			if plat.Detach([]string{browser, "--app=" + url, "--window-size=1320,880", "--class=ervin-dev-tools"}, "") {
				return
			}
		}
	}
	plat.OpenURL(url)
}

type running struct {
	port int
	url  string
}

// runningServer is the server already running for this user, if any.
func runningServer() *running {
	state := server.ReadState()
	if state == nil {
		return nil
	}
	request, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/api/ping", state.Port), nil)
	request.Header.Set("X-EDT-Token", server.Token())
	response, err := (&http.Client{Timeout: 2 * time.Second}).Do(request)
	if err != nil {
		return nil
	}
	defer response.Body.Close()
	var answer struct {
		App string `json:"app"`
	}
	if json.NewDecoder(response.Body).Decode(&answer) != nil || answer.App != "ervin-dev-tools" {
		return nil
	}
	return &running{state.Port, fmt.Sprintf("http://127.0.0.1:%d/?t=%s", state.Port, server.Token())}
}

func call(r *running, path string) error {
	request, _ := http.NewRequest("POST", fmt.Sprintf("http://127.0.0.1:%d%s", r.port, path), bytes.NewReader([]byte("{}")))
	request.Header.Set("X-EDT-Token", server.Token())
	request.Header.Set("Content-Type", "application/json")
	response, err := (&http.Client{Timeout: 10 * time.Second}).Do(request)
	if err != nil {
		return err
	}
	response.Body.Close()
	return nil
}

// showWindow asks the running app to show its own window again; false when it has none.
func showWindow(r *running) bool {
	request, _ := http.NewRequest("POST", fmt.Sprintf("http://127.0.0.1:%d/api/window/show", r.port), bytes.NewReader([]byte("{}")))
	request.Header.Set("X-EDT-Token", server.Token())
	request.Header.Set("Content-Type", "application/json")
	response, err := (&http.Client{Timeout: 10 * time.Second}).Do(request)
	if err != nil {
		return false
	}
	defer response.Body.Close()
	var answer struct {
		Shown bool `json:"shown"`
	}
	return response.StatusCode == 200 && json.NewDecoder(response.Body).Decode(&answer) == nil && answer.Shown
}

func main() {
	if len(os.Args) > 1 {
		if run, ok := api.Commands[os.Args[1]]; ok {
			plat.PrepareEnvironment()
			os.Exit(run(os.Args[2:]))
		}
	}
	o, err := parse(os.Args[1:])
	if err != nil {
		fmt.Fprintf(os.Stderr, "edt: %v\n\n%s", err, usage)
		os.Exit(2)
	}
	if o.printVersion {
		fmt.Println("ervin-dev-tools " + api.Version)
		return
	}
	plat.PrepareEnvironment()
	if o.folder != "" {
		if _, err := config.AddWorkspace(o.folder, ""); err != nil {
			fmt.Fprintln(os.Stderr, "edt:", err)
			os.Exit(1)
		}
	}
	existing := runningServer()
	if o.stop {
		if existing != nil {
			_ = call(existing, "/api/quit")
			fmt.Println("Ervin Dev Tools stopped.")
		} else {
			fmt.Println("Ervin Dev Tools is not running.")
		}
		return
	}
	if existing != nil {
		if o.folder != "" {
			_ = call(existing, "/api/workspaces/reload")
		}
		switch {
		case o.serverOnly:
			fmt.Println(existing.url)
		case ownWindow():
			if showWindow(existing) {
				return
			}
			// The running server has no window of its own (it runs as --server): a window on it, in this process.
			if err := runWindow(existing.url, nil); err != nil {
				fmt.Fprintln(os.Stderr, "edt:", err)
				os.Exit(1)
			}
		default:
			openWindow(existing.url)
		}
		return
	}
	port := o.port
	if port == 0 {
		port = config.Load().Port
	}
	stop := make(chan struct{})
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	go func() { <-signals; close(stop) }()
	// --server runs until stopped; a window's server quits on its own once no window has asked anything for a while.
	idle := 20
	if o.serverOnly {
		idle = 0
	}
	if o.serverOnly || !ownWindow() {
		ready := func(s *server.Server) {
			if o.serverOnly {
				fmt.Println("Ervin Dev Tools: " + s.URL(true))
			} else {
				openWindow(s.URL(true))
			}
		}
		if err := server.Serve(port, idle, ready, stop); err != nil {
			fmt.Fprintln(os.Stderr, "edt:", err)
			os.Exit(1)
		}
		return
	}
	// The own window runs on the main thread, the server next to it. Closing the window hides it and leaves the
	// server up for a while, as with a browser window: opening the app again shows the window at once.
	urls, served, stopped := make(chan string, 1), make(chan error, 1), make(chan struct{})
	go func() {
		served <- server.Serve(port, idle, func(s *server.Server) { urls <- s.URL(true) }, stop)
		close(stopped)
	}()
	select {
	case url := <-urls:
		if err := runWindow(url, stopped); err != nil {
			fmt.Fprintln(os.Stderr, "edt:", err)
		}
	case <-stopped:
	}
	if err := <-served; err != nil {
		fmt.Fprintln(os.Stderr, "edt:", err)
		os.Exit(1)
	}
}
