// Package presets is settings for known projects, so a project only needs to be picked and nothing set up.
//
// A preset is a JSON file with a "match" rule and the same keys as a project's own `.edt.json`. Presets live in the
// user's config folder (~/.config/ervin-dev-tools/presets, %APPDATA%\ervin-dev-tools\presets on Windows), so a
// team's or a client's settings never have to live in this repo. When a scanned folder matches, the preset is used;
// a `.edt.json` in the folder still wins key by key.
//
// Match rules (all given ones must hold):
//
//	"compose_name": "shop"     a compose file in the folder declares `name: shop`
//	"files": ["a/b.json"]      these paths exist (relative to the folder)
//
// ${FOLDER} is the project folder, ${COMPOSE_DIR} the folder of the matching compose file.
package presets

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ahmedturbe/ervin-dev-tools/internal/compose"
	"github.com/ahmedturbe/ervin-dev-tools/internal/config"
	"github.com/ahmedturbe/ervin-dev-tools/internal/detect"
	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
)

// Dirs are the folders presets are read from.
func Dirs() []string { return []string{filepath.Join(plat.Config, "presets")} }

// All presets, each with its file name under "_preset".
func All() []map[string]any {
	byName := map[string]map[string]any{}
	var order []string
	for _, folder := range Dirs() {
		paths, _ := filepath.Glob(filepath.Join(folder, "*.json"))
		sort.Strings(paths)
		for _, path := range paths {
			data := detect.ReadJSON(path)
			if len(data) == 0 {
				continue
			}
			name := strings.TrimSuffix(filepath.Base(path), ".json")
			data["_preset"] = name
			if _, seen := byName[name]; !seen {
				order = append(order, name)
			}
			byName[name] = data
		}
	}
	found := make([]map[string]any, 0, len(order))
	for _, name := range order {
		found = append(found, byName[name])
	}
	return found
}

func object(value any) map[string]any {
	if m, ok := value.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

// Matches gives the variables of a match (FOLDER, COMPOSE_DIR), or nil.
func Matches(preset map[string]any, folder string, facts detect.Facts) map[string]string {
	rule := object(preset["match"])
	if len(rule) == 0 {
		return nil
	}
	variables := map[string]string{"FOLDER": folder}
	if name, _ := rule["compose_name"].(string); name != "" {
		found := false
		for _, c := range facts.Compose {
			if compose.ProjectName(c.Dir.Dir, c.Files) == name {
				variables["COMPOSE_DIR"], found = c.Dir.Dir, true
				break
			}
		}
		if !found {
			return nil
		}
	}
	files, _ := rule["files"].([]any)
	for _, path := range files {
		if p, ok := path.(string); !ok || !plat.Exists(filepath.Join(folder, p)) {
			return nil
		}
	}
	return variables
}

// Merge puts own over base, key by key inside sections, so a project file can change one setting of a preset.
func Merge(base, own map[string]any) map[string]any {
	merged := map[string]any{}
	for key, value := range base {
		merged[key] = value
	}
	for key, value := range own {
		ownSection, a := value.(map[string]any)
		baseSection, b := merged[key].(map[string]any)
		if a && b {
			merged[key] = Merge(baseSection, ownSection)
		} else {
			merged[key] = value
		}
	}
	return merged
}

// Apply gives the project's settings: the first matching preset with the folder's own file over it.
func Apply(folder string, facts detect.Facts, own map[string]any) map[string]any {
	for _, preset := range All() {
		variables := Matches(preset, folder, facts)
		if variables == nil {
			continue
		}
		rest := map[string]any{}
		for key, value := range preset {
			if key != "match" {
				rest[key] = value
			}
		}
		return Merge(config.Expand(rest, variables).(map[string]any), own)
	}
	return own
}

// Finding known projects on a new computer -------------------------------------------------------------------------

var (
	searchFolders = []string{"projects", "Projects", "code", "Code", "dev", "Dev", "src", "workspace", "workspaces", "work",
		"repos", "git", "GitHub", "Developer", "Documents", "Desktop", filepath.Join("source", "repos"), ""}
	skipInHome = map[string]bool{"Library": true, "AppData": true, "Applications": true, "Music": true, "Pictures": true,
		"Videos": true, "Movies": true, "snap": true}
	// macOS asks the user before any app reads these ("… would like to access files in your Documents folder"):
	// a scan on the first start would raise three prompts. They are looked at only when this app lives in one.
	macPrivate = []string{"Desktop", "Documents", "Downloads"}
	toolHome   = filepath.Dir(plat.Executable())
)

func privateOnMac(path string) bool {
	if !plat.Mac {
		return false
	}
	for _, name := range macPrivate {
		private := filepath.Join(plat.Home, name)
		if plat.Inside(path, private) && !plat.Inside(toolHome, private) {
			return true
		}
	}
	return false
}

// workspaceFor is the folder to add for a matching compose folder: its parent when the parent holds the project's
// other repos (an infra repo next to the backend and the app), else the compose folder itself.
func workspaceFor(dir string, roots map[string]bool) string {
	parent := filepath.Dir(dir)
	if roots[plat.FolderKey(parent)] || plat.FolderKey(parent) == plat.FolderKey(plat.Home) {
		return dir
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		return dir
	}
	for _, entry := range entries {
		path := filepath.Join(parent, entry.Name())
		if !entry.IsDir() || path == dir || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		for _, marker := range []string{"package.json", "composer.json", ".git", "pubspec.yaml"} {
			if plat.Exists(filepath.Join(path, marker)) {
				return parent
			}
		}
	}
	return dir
}

// Found is a known project on this computer.
type Found struct {
	Path   string `json:"path"`
	Preset string `json:"preset"`
	Name   string `json:"name"`
}

// Discover looks for known projects (those with a preset) in the usual code folders, a few levels deep: on the
// first start the app opens with them already added. Bounded, so a big home folder costs a second at most.
func Discover(maxDirs int) []Found {
	wanted := map[string]map[string]any{}
	for _, preset := range All() {
		if name, _ := object(preset["match"])["compose_name"].(string); name != "" {
			wanted[name] = preset
		}
	}
	found := []Found{}
	if len(wanted) == 0 {
		return found
	}
	home := filepath.Clean(plat.Home)
	var starts []string
	for _, name := range searchFolders {
		starts = append(starts, filepath.Clean(filepath.Join(home, name)))
	}
	starts = append(starts, filepath.Dir(toolHome), filepath.Dir(filepath.Dir(toolHome)))
	roots := map[string]bool{}
	for _, start := range starts {
		if info, err := os.Stat(start); err == nil && info.IsDir() {
			roots[plat.FolderKey(start)] = true
		}
	}
	visited, seen := map[string]bool{}, map[string]bool{}
	type item struct {
		folder string
		depth  int
	}
	for _, start := range starts {
		if info, err := os.Stat(start); err != nil || !info.IsDir() || privateOnMac(start) {
			continue
		}
		limit := 3
		if start == home {
			limit = 1
		}
		queue := []item{{start, 0}}
		for len(queue) > 0 && len(visited) < maxDirs {
			current := queue[0]
			queue = queue[1:]
			key := plat.FolderKey(current.folder)
			if visited[key] {
				continue
			}
			visited[key] = true
			entries, err := os.ReadDir(current.folder)
			if err != nil {
				continue
			}
			names := map[string]bool{}
			for _, entry := range entries {
				names[entry.Name()] = true
			}
			var files []string
			for _, name := range detect.ComposeNames {
				if names[name] {
					files = append(files, name)
				}
			}
			if files != nil {
				if preset, ok := wanted[compose.ProjectName(current.folder, files)]; ok {
					workspace := workspaceFor(current.folder, roots)
					if key := plat.FolderKey(workspace); !seen[key] {
						seen[key] = true
						name, _ := preset["name"].(string)
						if name == "" {
							name = compose.ProjectName(current.folder, files)
						}
						found = append(found, Found{Path: workspace, Preset: preset["_preset"].(string), Name: name})
					}
				}
			}
			if current.depth >= limit {
				continue
			}
			for _, entry := range entries {
				path := filepath.Join(current.folder, entry.Name())
				if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") && !detect.Skip[entry.Name()] &&
					!skipInHome[entry.Name()] && !privateOnMac(path) {
					queue = append(queue, item{path, current.depth + 1})
				}
			}
		}
	}
	return found
}
