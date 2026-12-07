// Package api is the route registry: each page's routes register themselves with Route in an init function.
package api

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/ahmedturbe/ervin-dev-tools/internal/project"
)

// Version of the app; releases set it with -ldflags "-X …/internal/api.Version=…".
var Version = "0.2.0-dev"

// Quit stops the server; set by the server when it starts.
var Quit func()

// Commands are long jobs the page starts as `edt <name> …` (a download, a build), so their output shows in the
// log drawer and the server never waits on them. Each package registers its own in an init function.
var Commands = map[string]func(args []string) int{}

// Command registers one of them.
func Command(name string, run func(args []string) int) { Commands[name] = run }

// Error is an answer with a status other than 200 and a message for the page.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string { return e.Message }

// Fail is a 400 with a message for the page.
func Fail(format string, args ...any) error {
	return &Error{400, fmt.Sprintf(format, args...)}
}

// FailStatus is an answer with another status (404, 409, …).
func FailStatus(status int, format string, args ...any) error {
	return &Error{status, fmt.Sprintf(format, args...)}
}

// StatusOf is the status for an error a handler returned.
func StatusOf(err error) (int, string) {
	var e *Error
	if errors.As(err, &e) {
		return e.Status, e.Message
	}
	return 500, err.Error()
}

// Request is one API call: query parameters, the JSON body and the pattern's groups.
type Request struct {
	Method string
	Path   string
	Params map[string]string
	Body   map[string]any
	Match  []string
}

// Get is a value from the body, else from the query.
func (r *Request) Get(name string) any {
	if value, ok := r.Body[name]; ok {
		return value
	}
	if value, ok := r.Params[name]; ok {
		return value
	}
	return nil
}

// Has says whether the body or the query has the name.
func (r *Request) Has(name string) bool { return r.Get(name) != nil }

// Str is a value as text ("" when missing).
func (r *Request) Str(name string) string {
	switch v := r.Get(name).(type) {
	case nil:
		return ""
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		if v {
			return "True"
		}
		return "False"
	default:
		return fmt.Sprint(v)
	}
}

// Need is a value as text that must be there.
func (r *Request) Need(name string) (string, error) {
	value := r.Str(name)
	if value == "" {
		return "", Fail("Missing %s.", name)
	}
	return value, nil
}

// Int is a value as a whole number, fallback when missing or not a number.
func (r *Request) Int(name string, fallback int) int {
	switch v := r.Get(name).(type) {
	case float64:
		return int(v)
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return n
		}
	case bool:
		if v {
			return 1
		}
		return 0
	}
	return fallback
}

// Bool is a value as true or false, the way Python's bool() reads it.
func (r *Request) Bool(name string) bool {
	switch v := r.Get(name).(type) {
	case bool:
		return v
	case float64:
		return v != 0
	case string:
		return v != ""
	case []any:
		return len(v) > 0
	case map[string]any:
		return len(v) > 0
	}
	return false
}

// List is a value as a list of texts.
func (r *Request) List(name string) []string {
	list, _ := r.Get(name).([]any)
	out := make([]string, 0, len(list))
	for _, item := range list {
		out = append(out, fmt.Sprint(item))
	}
	return out
}

// Object is a value as a JSON object (empty when it is something else).
func (r *Request) Object(name string) map[string]any {
	if m, ok := r.Get(name).(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

// Project is the project the call names.
func (r *Request) Project() (*project.Project, error) {
	id, err := r.Need("project")
	if err != nil {
		return nil, err
	}
	p, err := project.Get(id)
	if err != nil {
		return nil, FailStatus(404, "%s", err.Error())
	}
	return p, nil
}

// Handler answers a call with a value that becomes JSON, or an error.
type Handler func(*Request) (any, error)

type entry struct {
	method  string
	pattern *regexp.Regexp
	handler Handler
}

var routes []entry

// Route registers a handler for a method and a path pattern (a regular expression for the whole path).
func Route(method, pattern string, handler Handler) {
	routes = append(routes, entry{method, regexp.MustCompile("^" + pattern + "$"), handler})
}

// Find is the handler for a call, with the pattern's groups.
func Find(method, path string) (Handler, []string) {
	for _, route := range routes {
		if route.method != method {
			continue
		}
		if match := route.pattern.FindStringSubmatch(path); match != nil {
			return route.handler, match
		}
	}
	return nil, nil
}

// M is a JSON object.
type M = map[string]any
