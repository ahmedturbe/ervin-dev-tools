// Package server is the local web server: the page and the API, on 127.0.0.1 only, for the user who started it.
//
// Every API call needs the user's key (a cookie the launcher's link sets, or the X-EDT-Token header), comes to
// the right Host (so another site can't reach it through DNS rebinding) and, when it changes something, from the
// app's own page (Origin) as JSON.
package server

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ahmedturbe/ervin-dev-tools/internal/api"
	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
	"github.com/ahmedturbe/ervin-dev-tools/internal/project"
	"github.com/ahmedturbe/ervin-dev-tools/web"
)

const cookieName = "edt"

var (
	StateFile = filepath.Join(plat.Cache, "server.json")
	TokenFile = filepath.Join(plat.Config, "token")
	fixed     = map[string]string{".html": "text/html; charset=utf-8", ".js": "application/javascript; charset=utf-8",
		".css": "text/css; charset=utf-8", ".svg": "image/svg+xml; charset=utf-8", ".json": "application/json; charset=utf-8",
		".png": "image/png", ".ico": "image/x-icon", ".woff2": "font/woff2"}
)

// Token is one key per user, kept between starts so an open window keeps working after the server restarts.
func Token() string {
	if data, err := os.ReadFile(TokenFile); err == nil {
		if value := strings.TrimSpace(string(data)); len(value) >= 32 {
			return value
		}
	}
	random := make([]byte, 32)
	_, _ = rand.Read(random)
	value := base64.RawURLEncoding.EncodeToString(random)
	_ = os.MkdirAll(plat.Config, 0o755)
	_ = os.WriteFile(TokenFile, []byte(value), 0o600)
	_ = os.Chmod(TokenFile, 0o600)
	return value
}

// State is what server.json says about the running server.
type State struct {
	Port    int     `json:"port"`
	Pid     int     `json:"pid"`
	Started float64 `json:"started"`
}

func ReadState() *State {
	data, err := os.ReadFile(StateFile)
	if err != nil {
		return nil
	}
	state := &State{}
	if json.Unmarshal(data, state) != nil || state.Port == 0 {
		return nil
	}
	return state
}

func writeState(port int) {
	_ = os.MkdirAll(plat.Cache, 0o755)
	data, _ := json.Marshal(State{Port: port, Pid: os.Getpid(), Started: float64(time.Now().UnixNano()) / 1e9})
	_ = os.WriteFile(StateFile, data, 0o644)
}

func clearState() {
	if state := ReadState(); state != nil && state.Pid == os.Getpid() {
		_ = os.Remove(StateFile)
	}
}

// Server is the running server.
type Server struct {
	Port        int
	token       string
	hosts       map[string]bool
	origins     map[string]bool
	lastRequest atomic.Int64
	http        *http.Server
	static      fs.FS
}

// URL is the address to open; with the key, it sets the cookie and goes on to the page.
func (s *Server) URL(withToken bool) string {
	url := fmt.Sprintf("http://127.0.0.1:%d/", s.Port)
	if withToken {
		url += "?t=" + s.token
	}
	return url
}

func header(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob:; style-src 'self' 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'")
}

func send(w http.ResponseWriter, status int, body []byte, contentType string) {
	header(w)
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", fmt.Sprint(len(body)))
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func sendJSON(w http.ResponseWriter, status int, data any) {
	body, err := json.Marshal(data)
	if err != nil {
		status, body = 500, []byte(fmt.Sprintf(`{"error":%q}`, "Answer is not JSON: "+err.Error()))
	}
	send(w, status, body, "application/json; charset=utf-8")
}

func same(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

func (s *Server) authorized(r *http.Request) bool {
	if value := r.Header.Get("X-EDT-Token"); value != "" && same(value, s.token) {
		return true
	}
	cookie, err := r.Cookie(cookieName)
	return err == nil && same(cookie.Value, s.token)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !s.hosts[r.Host] {
		send(w, 421, []byte("Wrong host"), "text/plain")
		return
	}
	method := r.Method
	if method == http.MethodHead {
		method = http.MethodGet
	}
	params := map[string]string{}
	for key, values := range r.URL.Query() {
		for _, value := range values {
			if value != "" { // like Python's parse_qs: an empty value counts as missing
				params[key] = value
				break
			}
		}
	}
	if strings.HasPrefix(r.URL.Path, "/api/") {
		if !s.authorized(r) {
			sendJSON(w, 401, api.M{"error": "Open the app from its launcher (the link has the key)."})
			return
		}
		body := map[string]any{}
		if method == http.MethodPost {
			if origin := r.Header.Get("Origin"); origin != "" && !s.origins[origin] {
				sendJSON(w, 403, api.M{"error": "Not from the app's page."})
				return
			}
			if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") && r.Header.Get("X-EDT-Token") == "" {
				sendJSON(w, 415, api.M{"error": "JSON only."})
				return
			}
			data, err := io.ReadAll(io.LimitReader(r.Body, 64<<20))
			if err != nil {
				sendJSON(w, 400, api.M{"error": "Body could not be read."})
				return
			}
			if len(strings.TrimSpace(string(data))) > 0 {
				var parsed any
				if json.Unmarshal(data, &parsed) != nil {
					sendJSON(w, 400, api.M{"error": "Body is not JSON."})
					return
				}
				object, ok := parsed.(map[string]any)
				if !ok {
					sendJSON(w, 400, api.M{"error": "Body must be an object."})
					return
				}
				body = object
			}
		}
		s.lastRequest.Store(time.Now().Unix())
		s.call(w, method, r.URL.Path, params, body)
		return
	}
	if method != http.MethodGet {
		send(w, 405, nil, "text/plain")
		return
	}
	if t, ok := params["t"]; ok {
		if !same(t, s.token) {
			send(w, 403, []byte("Wrong key"), "text/plain")
			return
		}
		header(w)
		w.Header().Set("Set-Cookie", cookieName+"="+s.token+"; Path=/; HttpOnly; SameSite=Strict; Max-Age=31536000")
		w.Header().Set("Location", "/")
		w.Header().Set("Content-Length", "0")
		w.WriteHeader(302)
		return
	}
	s.serveFile(w, r.URL.Path)
}

func (s *Server) call(w http.ResponseWriter, method, urlPath string, params map[string]string, body map[string]any) {
	handler, match := api.Find(method, urlPath)
	if handler == nil {
		sendJSON(w, 404, api.M{"error": fmt.Sprintf("No API %s %s", method, urlPath)})
		return
	}
	defer func() {
		// A bug in one route is shown on the page instead of a dead request or a stopped server.
		if failure := recover(); failure != nil {
			log.Printf("%s %s: %v\n%s", method, urlPath, failure, debug.Stack())
			sendJSON(w, 500, api.M{"error": fmt.Sprint(failure)})
		}
	}()
	result, err := handler(&api.Request{Method: method, Path: urlPath, Params: params, Body: body, Match: match})
	if err != nil {
		status, message := api.StatusOf(err)
		sendJSON(w, status, api.M{"error": message})
		return
	}
	sendJSON(w, 200, result)
}

func (s *Server) serveFile(w http.ResponseWriter, urlPath string) {
	if urlPath == "" || urlPath == "/" {
		urlPath = "/index.html"
	}
	name := strings.TrimPrefix(path.Clean(urlPath), "/")
	if name == "embed.go" || strings.HasSuffix(name, ".go") {
		send(w, 404, []byte("Not found"), "text/plain")
		return
	}
	data, err := fs.ReadFile(s.static, name)
	if err != nil {
		send(w, 404, []byte("Not found"), "text/plain")
		return
	}
	// Fixed types for the page's own files: on Windows the registry may say .js is text/plain, and with nosniff
	// the browser would then refuse to run the page.
	contentType := fixed[strings.ToLower(path.Ext(name))]
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	send(w, 200, data, contentType)
}

// ShutdownJobs stops the followers (container logs, logcat); servers, Metro and emulators keep running.
func ShutdownJobs() {
	for _, p := range project.Loaded() {
		func() {
			defer func() { _ = recover() }()
			p.Jobs.StopFollowers()
		}()
	}
}

// Serve listens on the first free port from port on, calls ready, and runs until /api/quit, a signal through stop,
// or (idleMinutes > 0) no call for that long.
func Serve(port int, idleMinutes int, ready func(*Server), stop <-chan struct{}) error {
	var listener net.Listener
	var err error
	for candidate := port; candidate < port+20; candidate++ {
		if listener, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", candidate)); err == nil {
			break
		}
	}
	if listener == nil {
		return fmt.Errorf("No free port between %d and %d.", port, port+19)
	}
	s := &Server{Port: listener.Addr().(*net.TCPAddr).Port, token: Token(), static: web.Files}
	s.hosts = map[string]bool{fmt.Sprintf("127.0.0.1:%d", s.Port): true, fmt.Sprintf("localhost:%d", s.Port): true}
	s.origins = map[string]bool{}
	for host := range s.hosts {
		s.origins["http://"+host] = true
	}
	s.lastRequest.Store(time.Now().Unix())
	s.http = &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second, ErrorLog: log.New(io.Discard, "", 0)}
	writeState(s.Port)
	done := make(chan struct{})
	var once atomic.Bool
	finished := make(chan struct{})
	shutdown := func() {
		if once.CompareAndSwap(false, true) {
			go func() {
				defer close(finished)
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = s.http.Shutdown(ctx)
			}()
		}
	}
	api.Quit = shutdown
	go func() {
		// With no window open nothing calls the API; the server then quits so nothing is left running for nothing.
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-stop:
				shutdown()
				return
			case <-ticker.C:
				if idleMinutes > 0 && time.Since(time.Unix(s.lastRequest.Load(), 0)) > time.Duration(idleMinutes)*time.Minute {
					shutdown()
					return
				}
			}
		}
	}()
	if ready != nil {
		go ready(s)
	}
	err = s.http.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		// Serve returns as soon as Shutdown starts; the answers still being written (the quit call's own) finish
		// before the program may end.
		<-finished
	}
	close(done)
	ShutdownJobs()
	clearState()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
