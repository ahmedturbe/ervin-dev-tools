package routes

import (
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ahmedturbe/ervin-dev-tools/internal/api"
	"github.com/ahmedturbe/ervin-dev-tools/internal/config"
	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
	"github.com/ahmedturbe/ervin-dev-tools/internal/presets"
	"github.com/ahmedturbe/ervin-dev-tools/internal/project"
)

// Project folders: the list, adding one (the system's folder window or the app's own browser), opening a project,
// and opening a link, a folder, an editor or a terminal.

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func workspaceList() api.M {
	s := config.Load()
	items := []api.M{}
	var last any
	lastID := ""
	if s.Last != nil {
		lastID = project.ID(*s.Last)
	}
	for _, w := range s.Workspaces {
		name := w.Name
		if name == "" {
			name = filepath.Base(w.Path)
		}
		id := project.ID(w.Path)
		if id == lastID {
			last = id
		}
		items = append(items, api.M{"id": id, "name": name, "path": w.Path, "exists": isDir(w.Path)})
	}
	return api.M{"workspaces": items, "last": last}
}

func merge(a, b api.M) api.M {
	for key, value := range b {
		a[key] = value
	}
	return a
}

func absolute(path string) string {
	if abs, err := filepath.Abs(config.ExpandUser(strings.TrimSpace(path))); err == nil {
		return abs
	}
	return path
}

func renameWorkspace(id, name string) error {
	_, err := config.Update(func(s *config.Settings) {
		for i := range s.Workspaces {
			if project.ID(s.Workspaces[i].Path) == id {
				s.Workspaces[i].Name = name
			}
		}
	})
	return err
}

var markers = [][2]string{{"docker-compose.yml", "compose"}, {"compose.yaml", "compose"}, {"compose.yml", "compose"},
	{"package.json", "node"}, {"composer.json", "php"}, {"pubspec.yaml", "flutter"}, {"pyproject.toml", "python"},
	{"settings.gradle", "android"}, {".git", "git"}}

func looksLikeProject(path string) any {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil
	}
	names := map[string]bool{}
	for _, entry := range entries {
		names[entry.Name()] = true
	}
	for _, marker := range markers {
		if names[marker[0]] {
			return marker[1]
		}
	}
	return nil
}

func init() {
	// On the very first start the known projects on this computer (those with a preset) are found and added, so
	// the app opens ready; done once, so a folder the user removes later stays removed.
	api.Route("GET", "/api/workspaces", func(*api.Request) (any, error) {
		if s := config.Load(); len(s.Workspaces) == 0 && !s.Discovered {
			for _, item := range presets.Discover(6000) {
				_, _ = config.AddWorkspace(item.Path, item.Name)
			}
			_, _ = config.Update(func(s *config.Settings) { s.Discovered = true })
		}
		return workspaceList(), nil
	})

	api.Route("POST", "/api/workspaces/reload", func(*api.Request) (any, error) { return workspaceList(), nil })

	api.Route("POST", "/api/workspaces/add", func(r *api.Request) (any, error) {
		raw, err := r.Need("path")
		if err != nil {
			return nil, err
		}
		path := absolute(raw)
		if _, err := config.AddWorkspace(path, r.Str("name")); err != nil {
			return nil, api.Fail("%s", err.Error())
		}
		// The list may keep the folder under another spelling (macOS: projects and Projects).
		if s := config.Load(); s.Last != nil {
			path = *s.Last
		}
		project.Forget(path)
		p, err := project.Get(project.ID(path))
		if err != nil {
			return nil, err
		}
		// A name from the folder's own settings beats the folder name, unless the user gave one.
		if name, _ := p.Overrides()["name"].(string); r.Str("name") == "" && name != "" {
			if err := renameWorkspace(p.ID, p.Name()); err != nil {
				return nil, err
			}
		}
		return merge(api.M{"project": p.Summary()}, workspaceList()), nil
	})

	api.Route("POST", "/api/workspaces/remove", func(r *api.Request) (any, error) {
		p, err := r.Project()
		if err != nil {
			return nil, err
		}
		if _, err := config.RemoveWorkspace(p.Path); err != nil {
			return nil, err
		}
		project.Forget(p.Path)
		return merge(api.M{"message": p.Name() + " is off the list. Nothing in the folder was changed."}, workspaceList()), nil
	})

	api.Route("POST", "/api/workspaces/rename", func(r *api.Request) (any, error) {
		p, err := r.Project()
		if err != nil {
			return nil, err
		}
		name, err := r.Need("name")
		if err != nil {
			return nil, err
		}
		name = strings.TrimSpace(name)
		if runes := []rune(name); len(runes) > 80 {
			name = string(runes[:80])
		}
		if err := renameWorkspace(p.ID, name); err != nil {
			return nil, err
		}
		p.Rename(name)
		return workspaceList(), nil
	})

	api.Route("POST", "/api/workspaces/pick", func(r *api.Request) (any, error) {
		start := r.Str("start")
		if start != "" && isDir(start) {
			start = filepath.Dir(start)
		} else {
			start = plat.Home
		}
		path, dialog := plat.PickFolder(start)
		var picked any
		if path != "" {
			picked = path
		}
		return api.M{"path": picked, "dialog": dialog, "home": start}, nil
	})

	// Subfolders of a folder, for the app's own folder browser. Hidden folders are left out.
	api.Route("GET", "/api/fs/list", func(r *api.Request) (any, error) {
		raw := r.Str("path")
		if raw == "" {
			raw = plat.Home
		}
		if plat.Windows && (raw == `\` || raw == "/") {
			folders := []api.M{}
			for _, letter := range "CDEFGHIJKLMNOPQRSTUVWXYZ" {
				if drive := string(letter) + `:\`; plat.Exists(drive) {
					folders = append(folders, api.M{"name": drive, "path": drive, "project": nil})
				}
			}
			return api.M{"path": `\`, "parent": nil, "folders": folders}, nil
		}
		path := absolute(raw)
		if !isDir(path) {
			return nil, api.Fail("Not a folder: %s", path)
		}
		entries, err := os.ReadDir(path)
		if err != nil {
			return nil, api.Fail("No access to %s", path)
		}
		sort.Slice(entries, func(i, j int) bool { return strings.ToLower(entries[i].Name()) < strings.ToLower(entries[j].Name()) })
		folders := []api.M{}
		for _, entry := range entries {
			name := entry.Name()
			full := filepath.Join(path, name)
			if strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor" || name == "__pycache__" || !isDir(full) {
				continue
			}
			folders = append(folders, api.M{"name": name, "path": full, "project": looksLikeProject(full)})
			if len(folders) == 500 {
				break
			}
		}
		var parent any
		if up := filepath.Dir(path); up != path {
			parent = up
		} else if plat.Windows {
			parent = `\`
		}
		return api.M{"path": path, "parent": parent, "folders": folders}, nil
	})

	api.Route("GET", "/api/project", func(r *api.Request) (any, error) {
		p, err := r.Project()
		if err != nil {
			return nil, err
		}
		if r.Bool("rescan") {
			p.Rescan()
		}
		_, _ = config.Update(func(s *config.Settings) { s.Last = &p.Path })
		return p.Summary(), nil
	})

	api.Route("POST", "/api/open", func(r *api.Request) (any, error) {
		kind, err := r.Need("kind")
		if err != nil {
			return nil, err
		}
		target, err := r.Need("target")
		if err != nil {
			return nil, err
		}
		if kind == "url" {
			if parsed, err := url.Parse(target); err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
				return nil, api.Fail("Only http and https links open from the app.")
			}
			plat.OpenURL(target)
			return api.M{}, nil
		}
		path := absolute(target)
		info, err := os.Stat(path)
		if err != nil {
			return nil, api.Fail("Not found: %s", path)
		}
		folder := path
		if !info.IsDir() {
			folder = filepath.Dir(path)
		}
		var opened bool
		switch kind {
		case "folder":
			opened = plat.OpenFolder(path)
		case "editor":
			opened = plat.OpenEditor(path)
		case "terminal":
			opened = plat.OpenTerminal(folder, nil, "")
		default:
			return nil, api.Fail("Can't open %s.", kind)
		}
		if !opened {
			if kind == "terminal" {
				return nil, api.Fail("No terminal program found.")
			}
			return nil, api.Fail("Could not open %s.", path)
		}
		return api.M{}, nil
	})
}
