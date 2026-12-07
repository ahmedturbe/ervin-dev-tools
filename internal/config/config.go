// Package config is the user's settings (the folder list, light mode, the port) and a project folder's own
// `.edt.json`.
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
)

const ProjectFile = ".edt.json"

var (
	UserFile = filepath.Join(plat.Config, "workspaces.json")
	lock     sync.Mutex
)

type Workspace struct {
	Path string `json:"path"`
	Name string `json:"name"`
}

// Settings of the user. Light mode: dev servers, Metro, Gradle and the emulator get a memory cap and a lower
// priority, so a laptop with little memory slows down instead of freezing.
type Settings struct {
	Workspaces []Workspace `json:"workspaces"`
	Last       *string     `json:"last"`
	LightMode  bool        `json:"light_mode"`
	Port       int         `json:"port"`
	Discovered bool        `json:"discovered,omitempty"`
	Window     string      `json:"window,omitempty"`
}

func defaults() Settings { return Settings{Workspaces: []Workspace{}, LightMode: true, Port: 47900} }

// Load reads the settings; a missing or broken file gives the defaults.
func Load() Settings {
	settings := defaults()
	if data, err := os.ReadFile(UserFile); err == nil {
		_ = json.Unmarshal(data, &settings)
	}
	if settings.Workspaces == nil {
		settings.Workspaces = []Workspace{}
	}
	if settings.Port == 0 {
		settings.Port = 47900
	}
	return settings
}

// Save writes the settings, keeping keys this version doesn't know (a newer version may have written them).
func Save(settings Settings) error {
	lock.Lock()
	defer lock.Unlock()
	merged := map[string]json.RawMessage{}
	if data, err := os.ReadFile(UserFile); err == nil {
		_ = json.Unmarshal(data, &merged)
	}
	own, _ := json.Marshal(settings)
	fields := map[string]json.RawMessage{}
	_ = json.Unmarshal(own, &fields)
	for key, value := range fields {
		merged[key] = value
	}
	return WriteJSON(UserFile, merged, 0o644)
}

// WriteJSON writes a file all at once: a crash never leaves half a file.
func WriteJSON(path string, value any, mode os.FileMode) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, data, mode); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}

// Update changes settings with fn and saves them.
func Update(fn func(*Settings)) (Settings, error) {
	settings := Load()
	fn(&settings)
	return settings, Save(settings)
}

// ExpandUser turns a leading ~ into the home folder.
func ExpandUser(path string) string {
	if path == "~" {
		return plat.Home
	}
	if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		return filepath.Join(plat.Home, path[2:])
	}
	return path
}

func baseName(path string) string {
	name := filepath.Base(strings.TrimRight(path, `\/`))
	if name == "." || name == string(filepath.Separator) || name == "" {
		return path
	}
	return name
}

// AddWorkspace adds a folder (once, however it is spelled or reached) and makes it the last one opened.
func AddWorkspace(path, name string) (Settings, error) {
	path, err := filepath.Abs(ExpandUser(path))
	if err != nil {
		return Settings{}, err
	}
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		return Settings{}, fmt.Errorf("Not a folder: %s", path)
	}
	return Update(func(s *Settings) {
		known := false
		for _, w := range s.Workspaces {
			if plat.SameFolder(w.Path, path) {
				path, known = w.Path, true
				break
			}
		}
		if !known {
			if name == "" {
				name = baseName(path)
			}
			s.Workspaces = append(s.Workspaces, Workspace{Path: path, Name: name})
		}
		s.Last = &path
	})
}

// RemoveWorkspace drops a folder from the list; nothing on disk changes.
func RemoveWorkspace(path string) (Settings, error) {
	return Update(func(s *Settings) {
		kept := []Workspace{}
		for _, w := range s.Workspaces {
			if !strings.EqualFold(filepath.Clean(w.Path), filepath.Clean(path)) && !plat.SameFolder(w.Path, path) {
				kept = append(kept, w)
			}
		}
		s.Workspaces = kept
		if s.Last != nil && *s.Last == path {
			s.Last = nil
			if len(kept) > 0 {
				s.Last = &kept[0].Path
			}
		}
	})
}

var variable = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// Expand fills ${NAME} from the variables or the environment, and ~ for home, in every string of a JSON value.
func Expand(value any, variables map[string]string) any {
	switch v := value.(type) {
	case string:
		filled := variable.ReplaceAllStringFunc(v, func(match string) string {
			name := match[2 : len(match)-1]
			if found, ok := variables[name]; ok {
				return found
			}
			return os.Getenv(name)
		})
		return ExpandUser(filled)
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = Expand(item, variables)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[key] = Expand(item, variables)
		}
		return out
	}
	return value
}

// ProjectOverrides is the folder's `.edt.json` with ${FOLDER} and the environment filled in; empty when there is
// none. A broken file is reported under "_error" instead of stopping the app.
func ProjectOverrides(folder string) map[string]any {
	path := filepath.Join(folder, ProjectFile)
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return map[string]any{}
	}
	parsed := map[string]any{}
	if err == nil {
		err = json.Unmarshal(data, &parsed)
	}
	if err != nil {
		return map[string]any{"_error": ProjectFile + ": " + err.Error()}
	}
	variables := map[string]string{"FOLDER": folder, "HOME": plat.Home, "ANDROID_HOME": plat.AndroidHome()}
	if own, ok := parsed["variables"].(map[string]any); ok {
		for key, value := range own {
			variables[key] = fmt.Sprint(value)
		}
	}
	return Expand(parsed, variables).(map[string]any)
}

// Resolve is a path from `.edt.json`: relative ones are relative to the project folder.
func Resolve(folder, path string) string {
	if path == "" {
		return ""
	}
	path = ExpandUser(path)
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Clean(filepath.Join(folder, path))
}
