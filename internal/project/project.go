// Package project is a folder the user added: what the scan found, the folder's `.edt.json` and its jobs.
package project

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ahmedturbe/ervin-dev-tools/internal/config"
	"github.com/ahmedturbe/ervin-dev-tools/internal/detect"
	"github.com/ahmedturbe/ervin-dev-tools/internal/jobs"
	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
	"github.com/ahmedturbe/ervin-dev-tools/internal/presets"
)

var (
	projects = map[string]*Project{}
	lock     sync.Mutex
)

// ID is a project's id: the same as the Python version gave, so its jobs and logs are found again.
func ID(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	if plat.Windows {
		abs = strings.ToLower(strings.ReplaceAll(abs, "/", `\`))
	}
	sum := sha1.Sum([]byte(abs))
	return hex.EncodeToString(sum[:])[:12]
}

type Project struct {
	Path        string
	ID          string
	defaultName string
	Jobs        *jobs.Jobs

	mu        sync.RWMutex
	facts     detect.Facts
	overrides map[string]any
	preset    string
	name      string
	scannedAt float64
}

func newProject(path, name string) *Project {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	p := &Project{Path: path, ID: ID(path), defaultName: name}
	p.Jobs = jobs.New(p.ID)
	p.Rescan()
	return p
}

// Rescan reads the folder again.
func (p *Project) Rescan() {
	own := config.ProjectOverrides(p.Path)
	depth := 4
	if value, ok := own["scan_depth"].(float64); ok {
		depth = int(value)
	}
	facts := detect.Scan(p.Path, depth, 40_000)
	// A known project (one with a preset) gets its settings; the folder's own file still wins.
	overrides := own
	if _, broken := own["_error"]; !broken {
		overrides = presets.Apply(p.Path, facts, own)
	}
	preset, _ := overrides["_preset"].(string)
	name, _ := overrides["name"].(string)
	if name == "" {
		p.mu.RLock()
		name = p.defaultName
		p.mu.RUnlock()
	}
	if name == "" {
		name = filepath.Base(strings.TrimRight(p.Path, `\/`))
	}
	p.mu.Lock()
	p.facts, p.overrides, p.preset, p.name = facts, overrides, preset, name
	p.scannedAt = float64(time.Now().UnixNano()) / 1e9
	p.mu.Unlock()
}

func (p *Project) Facts() detect.Facts {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.facts
}

func (p *Project) Overrides() map[string]any {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.overrides
}

func (p *Project) Name() string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.name
}

// Section is one object of the settings (containers, mobile, …); empty when missing.
func (p *Project) Section(name string) map[string]any {
	if section, ok := p.Overrides()[name].(map[string]any); ok {
		return section
	}
	return map[string]any{}
}

// Resolve is a path from the settings: relative ones are relative to the project folder.
func (p *Project) Resolve(path string) string { return config.Resolve(p.Path, path) }

// ComposeDirs are the Compose stacks: the ones `.edt.json` names under containers.compose_dirs, else every one found.
func (p *Project) ComposeDirs() []string {
	if named, ok := p.Section("containers")["compose_dirs"].([]any); ok && len(named) > 0 {
		dirs := []string{}
		for _, item := range named {
			if path, ok := item.(string); ok {
				if dir := p.Resolve(path); dir != "" && isDir(dir) {
					dirs = append(dirs, dir)
				}
			}
		}
		return dirs
	}
	dirs := []string{}
	for _, item := range p.Facts().Compose {
		dirs = append(dirs, item.Dir.Dir)
	}
	return dirs
}

func isDir(path string) bool { return dirExists(path) }

func dirExists(path string) bool {
	info, err := statDir(path)
	return err == nil && info
}

// Pages are the app's pages this project has, in menu order.
func (p *Project) Pages() []string {
	facts, overrides := p.Facts(), p.Overrides()
	pages := []string{"overview"}
	// Project setup: compose stacks, apps and a phone for this folder, made from a short form. First in the menu
	// while the folder has nothing to run yet.
	empty := len(facts.Compose) == 0 && len(facts.Node) == 0 && len(facts.Composer) == 0 && len(facts.Python) == 0 && len(facts.Mobile) == 0
	if empty {
		pages = append(pages, "wizard")
	}
	if len(facts.Compose) > 0 || len(p.Section("containers")) > 0 {
		pages = append(pages, "containers")
	}
	if len(facts.Compose) > 0 || len(facts.EnvDBs) > 0 || len(facts.SQLite) > 0 || truthy(overrides["databases"]) {
		pages = append(pages, "database")
	}
	if len(facts.Mobile) > 0 || len(p.Section("mobile")) > 0 {
		pages = append(pages, "mobile")
	}
	if len(facts.Node) > 0 || len(facts.Composer) > 0 || len(facts.Make) > 0 || len(facts.Python) > 0 || truthy(overrides["tasks"]) {
		pages = append(pages, "tasks")
	}
	if len(facts.Git) > 0 {
		pages = append(pages, "git")
	}
	if !empty {
		pages = append(pages, "wizard")
	}
	return append(pages, "ports")
}

func truthy(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return v != ""
	case []any:
		return len(v) > 0
	case map[string]any:
		return len(v) > 0
	case float64:
		return v != 0
	}
	return true
}

// Summary is the project for the page.
type Summary struct {
	ID        string       `json:"id"`
	Name      string       `json:"name"`
	Path      string       `json:"path"`
	Pages     []string     `json:"pages"`
	Facts     detect.Facts `json:"facts"`
	Error     any          `json:"error"`
	Links     any          `json:"links"`
	HasConfig bool         `json:"has_config"`
	Preset    *string      `json:"preset"`
	ScannedAt float64      `json:"scanned_at"`
}

func (p *Project) Summary() Summary {
	overrides := p.Overrides()
	links := overrides["links"]
	if !truthy(links) {
		links = []any{}
	}
	p.mu.RLock()
	var preset *string
	if p.preset != "" {
		value := p.preset
		preset = &value
	}
	scannedAt := p.scannedAt
	p.mu.RUnlock()
	return Summary{ID: p.ID, Name: p.Name(), Path: p.Path, Pages: p.Pages(), Facts: detect.Public(p.Facts()),
		Error: overrides["_error"], Links: links, HasConfig: plat.Exists(filepath.Join(p.Path, config.ProjectFile)),
		Preset: preset, ScannedAt: scannedAt}
}

// ErrUnknown: the id is not one of the user's folders.
var ErrUnknown = errors.New("Unknown project; add its folder first.")

// Get finds a project by id, made from the user's folder list on first use.
func Get(id string) (*Project, error) {
	lock.Lock()
	if p := projects[id]; p != nil {
		lock.Unlock()
		return p, nil
	}
	lock.Unlock()
	for _, workspace := range config.Load().Workspaces {
		if ID(workspace.Path) == id {
			p := newProject(workspace.Path, workspace.Name)
			lock.Lock()
			defer lock.Unlock()
			if existing := projects[id]; existing != nil {
				return existing, nil
			}
			projects[id] = p
			return p, nil
		}
	}
	return nil, ErrUnknown
}

// Loaded are the projects opened since the app started.
func Loaded() []*Project {
	lock.Lock()
	defer lock.Unlock()
	list := make([]*Project, 0, len(projects))
	for _, p := range projects {
		list = append(list, p)
	}
	return list
}

// Forget drops a removed folder.
func Forget(path string) {
	lock.Lock()
	defer lock.Unlock()
	delete(projects, ID(path))
}

func statDir(path string) (bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	return info.IsDir(), nil
}

// Rename gives the project the user's own name and reads the folder again.
func (p *Project) Rename(name string) {
	p.mu.Lock()
	p.defaultName = name
	p.mu.Unlock()
	p.Rescan()
}
