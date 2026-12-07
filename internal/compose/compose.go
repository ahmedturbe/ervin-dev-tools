// Package compose is Docker Compose without Docker Desktop: any engine that speaks the Docker CLI works.
//
//   - Linux: Docker Engine (docker-ce) or Podman.
//   - macOS: Colima, OrbStack, Rancher Desktop or Podman (Colima is the free, light one: `brew install colima docker docker-compose`).
//   - Windows: Docker Engine inside WSL 2 (called as `wsl docker …`, no Docker Desktop), Rancher Desktop or Podman.
//
// The app asks `docker compose config` for the resolved stack (with the project's .env), so ports, images and the
// database settings come from the same place Compose itself reads them.
package compose

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
)

var dbImages = []struct {
	kind    string
	needles []string
}{
	{"postgres", []string{"postgres", "postgis", "timescale", "pgvector", "supabase/postgres", "bitnami/postgresql"}},
	{"mysql", []string{"mysql", "mariadb", "percona", "bitnami/mysql", "bitnami/mariadb"}},
	{"redis", []string{"redis", "valkey", "keydb", "dragonfly"}},
	{"mongo", []string{"mongo"}},
	{"sqlserver", []string{"mssql"}},
}

// DBPorts are the usual database ports: not offered as phone tunnels or links.
var DBPorts = map[int]bool{5432: true, 3306: true, 6379: true, 27017: true, 1433: true, 5433: true, 3307: true}

// Engine is the container engine that answers, and how to call it.
type Engine struct {
	Argv        []string `json:"argv"`
	Name        string   `json:"name"`
	OK          bool     `json:"ok"`
	Compose     bool     `json:"compose"`
	ComposeArgv []string `json:"compose_argv"`
	Server      string   `json:"server,omitempty"`
	Detail      string   `json:"detail"`
}

var (
	engineLock  sync.Mutex
	engine      *Engine
	configLock  sync.Mutex
	configCache = map[string]configEntry{}
	statsLock   sync.Mutex
	statsCache  = map[string]statsEntry{}
)

type configEntry struct {
	stamp time.Time
	data  map[string]any
	err   string
}

type statsEntry struct {
	at    time.Time
	found map[string]Stat
}

// GetEngine finds the engine once; refresh looks again (after the user started one).
func GetEngine(refresh bool) Engine {
	engineLock.Lock()
	defer engineLock.Unlock()
	if engine != nil && !refresh {
		return *engine
	}
	type candidate struct {
		argv []string
		name string
	}
	var candidates []candidate
	if plat.Which("docker") != "" {
		candidates = append(candidates, candidate{[]string{"docker"}, "Docker"})
	}
	if plat.Which("podman") != "" {
		candidates = append(candidates, candidate{[]string{"podman"}, "Podman"})
	}
	if plat.Windows && plat.Which("wsl") != "" {
		candidates = append(candidates, candidate{[]string{"wsl", "-e", "docker"}, "Docker in WSL"})
	}
	found := Engine{Detail: "No container engine found. " + InstallHint()}
	for _, c := range candidates {
		version := plat.Run(8*time.Second, append(c.argv, "version", "--format", "{{.Server.Version}}")...)
		server := strings.TrimSpace(version.Out)
		if version.OK() && server != "" {
			composeArgv, composeVersion := FindCompose(c.argv)
			detail := c.name + " " + server
			if composeArgv != nil {
				detail += ", Compose " + composeVersion
			} else {
				detail += ", no Compose: " + ComposeHint()
			}
			found = Engine{Argv: c.argv, Name: c.name, OK: true, Compose: composeArgv != nil, ComposeArgv: composeArgv, Server: server, Detail: detail}
			break
		}
		if found.Argv == nil {
			text := strings.ToLower(version.Text())
			hint := version.Text()
			if len(hint) > 200 {
				hint = hint[:200]
			}
			if strings.Contains(text, "daemon") || strings.Contains(text, "connect") || strings.Contains(text, "socket") {
				hint = "the engine is not running"
			}
			if strings.Contains(text, "permission denied") {
				hint = "permission denied: add yourself to the docker group (sudo usermod -aG docker $USER) and sign in again"
			}
			found = Engine{Argv: c.argv, Name: c.name, Detail: c.name + ": " + hint}
		}
	}
	engine = &found
	return found
}

// Hooks for tests: what FindCompose runs and looks up.
var (
	runCommand = plat.Run
	which      = plat.Which
)

// FindCompose says how to call Compose: the `compose` plugin of the engine's CLI, or the standalone
// `docker-compose` (v2), which is what Homebrew installs: on Apple silicon the docker CLI doesn't find it as a
// plugin unless the user edits ~/.docker/config.json. Podman: its own `podman compose`, or podman-compose.
func FindCompose(engineArgv []string) ([]string, string) {
	plugin := runCommand(8*time.Second, append(append([]string{}, engineArgv...), "compose", "version", "--short")...)
	if version := strings.TrimSpace(plugin.Out); plugin.OK() && version != "" {
		return append(append([]string{}, engineArgv...), "compose"), version
	}
	var standalone []string
	if engineArgv[0] == "wsl" {
		standalone = append(append([]string{}, engineArgv[:len(engineArgv)-1]...), "docker-compose")
	} else {
		name := "docker-compose"
		if strings.HasSuffix(engineArgv[0], "podman") {
			name = "podman-compose"
		}
		if found := which(name); found != "" {
			standalone = []string{found}
		}
	}
	if standalone != nil {
		result := runCommand(8*time.Second, append(standalone, "version", "--short")...)
		text := strings.TrimPrefix(strings.TrimSpace(result.Out), "v")
		// Compose v1 (the old Python one) has no `ps --format json` or `config --format json`: not used.
		if result.OK() && text != "" && !strings.HasPrefix(text, "1.") {
			return standalone, text
		}
	}
	return nil, ""
}

func ComposeHint() string {
	switch {
	case plat.Mac:
		return "brew install docker-compose (Ervin Dev Tools finds it without any Docker config change)."
	case plat.Windows:
		return "inside WSL: sudo apt install docker-compose-v2."
	}
	return "sudo apt install docker-compose-v2 (or the docker-compose-plugin package from docker.com)."
}

func InstallHint() string {
	switch {
	case plat.Mac:
		return "Free and light: brew install colima docker docker-compose, then colima start (no Docker Desktop needed)."
	case plat.Windows:
		return "Without Docker Desktop: install Docker Engine inside WSL 2 (Ubuntu: sudo apt install docker.io docker-compose-v2), or Rancher Desktop."
	}
	return "Install Docker Engine (sudo apt install docker.io docker-compose-v2, or docker-ce from docker.com) and add yourself to the docker group."
}

// CLI is how to call the engine's own CLI (docker, podman, wsl -e docker).
func CLI() []string {
	if argv := GetEngine(false).Argv; argv != nil {
		return append([]string{}, argv...)
	}
	return []string{"docker"}
}

// Argv is a Compose command line.
func Argv(args ...string) []string {
	base := GetEngine(false).ComposeArgv
	if base == nil {
		base = append(CLI(), "compose")
	}
	return append(append([]string{}, base...), args...)
}

// Run runs a Compose command in a stack's folder.
func Run(dir string, timeout time.Duration, args ...string) plat.Result {
	return plat.Cmd{Argv: Argv(args...), Dir: dir, Timeout: timeout}.Run()
}

// RunInput runs a Compose command with text on its stdin.
func RunInput(dir string, timeout time.Duration, input string, args ...string) plat.Result {
	return plat.Cmd{Argv: Argv(args...), Dir: dir, Timeout: timeout, Input: input, HasIn: true}.Run()
}

func stamp(dir string) time.Time {
	var newest time.Time
	for _, name := range []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml", "docker-compose.override.yml",
		"docker-compose.override.yaml", "compose.override.yml", "compose.override.yaml", ".env"} {
		if info, err := os.Stat(filepath.Join(dir, name)); err == nil && info.ModTime().After(newest) {
			newest = info.ModTime()
		}
	}
	return newest
}

// Config is the resolved Compose file (services of every profile included) and an error text. Cached until a
// compose file or .env changes.
func Config(dir string) (map[string]any, string) {
	now := stamp(dir)
	configLock.Lock()
	cached, ok := configCache[dir]
	configLock.Unlock()
	if ok && cached.stamp.Equal(now) {
		return cached.data, cached.err
	}
	result := Run(dir, 25*time.Second, "--profile", "*", "config", "--format", "json")
	if !result.OK() { // Older Compose has no "*" profile.
		result = Run(dir, 25*time.Second, "config", "--format", "json")
	}
	var data map[string]any
	errText := ""
	if result.OK() {
		if err := json.Unmarshal([]byte(result.Out), &data); err != nil {
			errText = "Compose config is not JSON: " + err.Error()
		}
	} else {
		errText = cut(result.Text(), 600)
		if errText == "" {
			errText = "docker compose config failed"
		}
	}
	configLock.Lock()
	configCache[dir] = configEntry{now, data, errText}
	configLock.Unlock()
	return data, errText
}

func cut(text string, n int) string {
	if len(text) > n {
		return strings.ToValidUTF8(text[:n], "")
	}
	return text
}

// KindOf says what an image is: a database engine, a mail catcher, or "".
func KindOf(image string) string {
	image = strings.ToLower(strings.SplitN(image, "@", 2)[0])
	name := image
	if last := image[strings.LastIndex(image, "/")+1:]; strings.Contains(last, ":") {
		name = image[:strings.LastIndex(image, ":")]
	}
	for _, db := range dbImages {
		for _, needle := range db.needles {
			if strings.Contains(name, needle) {
				return db.kind
			}
		}
	}
	if strings.Contains(name, "mailpit") || strings.Contains(name, "mailhog") || strings.Contains(name, "mailcatcher") {
		return "mail"
	}
	return ""
}

type Port struct {
	HostIP    string `json:"host_ip"`
	Published int    `json:"published"`
	Target    any    `json:"target"`
	Protocol  string `json:"protocol"`
}

type Service struct {
	Name          string            `json:"name"`
	Image         string            `json:"image"`
	Build         bool              `json:"build"`
	Ports         []Port            `json:"ports"`
	Profiles      []string          `json:"profiles"`
	Kind          *string           `json:"kind"`
	Environment   map[string]string `json:"environment,omitempty"`
	ContainerName *string           `json:"container_name"`
}

// KindName is the service's kind, "" when it is none of the known ones.
func (s Service) KindName() string {
	if s.Kind == nil {
		return ""
	}
	return *s.Kind
}

func text(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case nil:
		return ""
	}
	return fmt.Sprint(value)
}

// Services lists every service with its image, published ports, profiles and kind.
func Services(data map[string]any) []Service {
	services, _ := data["services"].(map[string]any)
	names := make([]string, 0, len(services))
	for name := range services {
		names = append(names, name)
	}
	sort.Strings(names)
	found := []Service{}
	for _, name := range names {
		service, _ := services[name].(map[string]any)
		ports := []Port{}
		for _, raw := range asList(service["ports"]) {
			port, ok := raw.(map[string]any)
			if !ok || text(port["published"]) == "" {
				continue
			}
			published, err := strconv.Atoi(strings.SplitN(text(port["published"]), "-", 2)[0])
			if err != nil {
				continue
			}
			protocol := text(port["protocol"])
			if protocol == "" {
				protocol = "tcp"
			}
			ports = append(ports, Port{HostIP: text(port["host_ip"]), Published: published, Target: port["target"], Protocol: protocol})
		}
		environment := map[string]string{}
		switch env := service["environment"].(type) {
		case map[string]any:
			for key, value := range env {
				environment[key] = text(value)
			}
		case []any:
			for _, item := range env {
				key, value, _ := strings.Cut(text(item), "=")
				environment[key] = value
			}
		}
		profiles := []string{}
		for _, profile := range asList(service["profiles"]) {
			profiles = append(profiles, text(profile))
		}
		image := text(service["image"])
		build := service["build"] != nil
		if image == "" && build {
			image = "(built here)"
		}
		s := Service{Name: name, Image: image, Build: build, Ports: ports, Profiles: profiles, Environment: environment}
		if kind := KindOf(text(service["image"])); kind != "" {
			s.Kind = &kind
		}
		if containerName := text(service["container_name"]); containerName != "" {
			s.ContainerName = &containerName
		}
		found = append(found, s)
	}
	return found
}

func asList(value any) []any { list, _ := value.([]any); return list }

// PublicServices drops the environment: passwords stay in the server.
func PublicServices(items []Service) []Service {
	out := make([]Service, len(items))
	for i, item := range items {
		item.Environment = nil
		out[i] = item
	}
	return out
}

type State struct {
	State  string `json:"state"`
	Health string `json:"health"`
	Status string `json:"status"`
	ID     string `json:"id"`
	Name   string `json:"name"`
}

// Ps is the state of each service; nil and an error text when the engine doesn't answer.
func Ps(dir string) (map[string]State, string) {
	result := Run(dir, 15*time.Second, "ps", "--all", "--format", "json")
	if !result.OK() {
		return nil, cut(result.Text(), 400)
	}
	out := strings.TrimSpace(result.Out)
	var rows []map[string]any
	if strings.HasPrefix(out, "[") {
		_ = json.Unmarshal([]byte(out), &rows)
	} else {
		for _, line := range strings.Split(out, "\n") {
			var row map[string]any
			if strings.TrimSpace(line) != "" && json.Unmarshal([]byte(line), &row) == nil {
				rows = append(rows, row)
			}
		}
	}
	states := map[string]State{}
	for _, row := range rows {
		service := text(row["Service"])
		if service == "" {
			service = text(row["Name"])
		}
		states[service] = State{State: strings.ToLower(text(row["State"])), Health: strings.ToLower(text(row["Health"])),
			Status: text(row["Status"]), ID: text(row["ID"]), Name: text(row["Name"])}
	}
	return states, ""
}

type Stat struct {
	CPU    string `json:"cpu"`
	Memory string `json:"memory"`
}

// Stats is CPU and memory per service of a running Compose project. `docker stats` takes about two seconds, so
// the answer is kept for a few seconds.
func Stats(project string) map[string]Stat {
	statsLock.Lock()
	cached, ok := statsCache[project]
	statsLock.Unlock()
	if ok && time.Since(cached.at) < 8*time.Second {
		return cached.found
	}
	listing := plat.Run(8*time.Second, append(CLI(), "ps", "--filter", "label=com.docker.compose.project="+project,
		"--format", `{{.ID}} {{.Label "com.docker.compose.service"}}`)...)
	ids := map[string]string{}
	var idList []string
	for _, line := range strings.Split(listing.Out, "\n") {
		if id, service, ok := strings.Cut(strings.TrimSpace(line), " "); ok {
			ids[id] = service
			idList = append(idList, id)
		}
	}
	found := map[string]Stat{}
	if len(ids) > 0 {
		result := plat.Run(15*time.Second, append(append(CLI(), "stats", "--no-stream", "--format", "{{.ID}}\t{{.CPUPerc}}\t{{.MemUsage}}"), idList...)...)
		for _, line := range strings.Split(result.Out, "\n") {
			parts := strings.Split(strings.TrimSpace(line), "\t")
			if len(parts) != 3 {
				continue
			}
			for id, service := range ids {
				if strings.HasPrefix(id, prefix(parts[0])) || strings.HasPrefix(parts[0], prefix(id)) {
					found[service] = Stat{CPU: parts[1], Memory: strings.TrimSpace(strings.SplitN(parts[2], "/", 2)[0])}
					break
				}
			}
		}
	}
	statsLock.Lock()
	statsCache[project] = statsEntry{time.Now(), found}
	statsLock.Unlock()
	return found
}

func prefix(id string) string { return id[:min(12, len(id))] }

type Published struct {
	Port    int     `json:"port"`
	Service string  `json:"service"`
	Kind    *string `json:"kind"`
	Dir     string  `json:"dir"`
}

var databaseKinds = map[string]bool{"postgres": true, "mysql": true, "redis": true, "mongo": true, "sqlserver": true}

// PublishedPorts are the ports the stacks publish on the laptop, for the phone's tunnels and the links.
func PublishedPorts(dirs []string, includeDatabases bool) []Published {
	ports := []Published{}
	for _, dir := range dirs {
		data, _ := Config(dir)
		for _, service := range Services(data) {
			if len(service.Profiles) > 0 {
				continue
			}
			for _, port := range service.Ports {
				if port.Protocol != "tcp" || (!includeDatabases && (databaseKinds[service.KindName()] || DBPorts[port.Published])) {
					continue
				}
				ports = append(ports, Published{Port: port.Published, Service: service.Name, Kind: service.Kind, Dir: dir})
			}
		}
	}
	return ports
}

var nameLine = regexp.MustCompile(`(?m)^name:\s*["']?([A-Za-z0-9_.-]+)["']?\s*$`)

// ProjectName is the top-level `name:` of a compose folder's files, read as text (no Docker needed).
func ProjectName(dir string, files []string) string {
	for _, name := range files {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		if len(data) > 20_000 {
			data = data[:20_000]
		}
		if match := nameLine.FindSubmatch(data); match != nil {
			return string(match[1])
		}
	}
	return ""
}

// Public is the engine for the page, without the command line.
func (e Engine) Public() map[string]any {
	found := map[string]any{"name": e.Name, "ok": e.OK, "compose": e.Compose, "compose_argv": e.ComposeArgv, "detail": e.Detail}
	if e.Name == "" {
		found["name"] = nil
	}
	if e.Server != "" {
		found["server"] = e.Server
	}
	return found
}
