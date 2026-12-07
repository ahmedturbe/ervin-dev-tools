// Package dockerctl is Docker for the whole computer (the Docker page): the engine itself, every container, image,
// volume and network. Not only the open project's: this page replaces Docker Desktop.
//
// Everything goes through the engine's own CLI (compose.CLI(): docker, podman or `wsl -e docker`).
//
// Safety: nothing here removes a volume, an image or a network that a container (running or stopped) still uses, a
// running container, or a default network. No command gets -f or -v. The page never receives the values of
// environment variables whose name looks secret.
package dockerctl

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ahmedturbe/ervin-dev-tools/internal/api"
	"github.com/ahmedturbe/ervin-dev-tools/internal/compose"
	"github.com/ahmedturbe/ervin-dev-tools/internal/config"
	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
)

const (
	projectLabel   = "com.docker.compose.project"
	serviceLabel   = "com.docker.compose.service"
	workdirLabel   = "com.docker.compose.project.working_dir"
	anonymousLabel = "com.docker.volume.anonymous"
	otherTitle     = "Other containers"
	// Hidden stands in for a secret value.
	Hidden      = "•••••• (hidden)"
	backupImage = "alpine"
	// Podman can't ask which registry a short name means without a terminal, so it gets the full one.
	backupImagePodman = "docker.io/library/alpine"
)

var (
	// Made by the engine itself; removing them breaks it.
	defaultNetworks = []string{"bridge", "host", "none", "podman", "ingress", "docker_gwbridge"}
	secretWords     = []string{"PASS", "SECRET", "TOKEN", "KEY", "PWD"}
	// Container, volume and network names and IDs; never starting with "-", so a name can't pass as an option.
	namePattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,254}$`)
	imageRef       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:@+-]{0,254}$`)
	imageID        = regexp.MustCompile(`^[0-9a-fA-F]{12,64}$`)
	backupSuffixes = []string{".tar.gz", ".tgz"}
	activeStates   = []string{"running", "restarting", "paused", "removing"}
	colimaDefaults = map[string]int{"cpu": 2, "memory": 4, "disk": 60}
)

// What the package calls; the tests put a fake engine here.
var (
	CLI         = compose.CLI
	runCommand  = plat.Run
	which       = plat.Which
	getEngine   = compose.GetEngine
	installHint = compose.InstallHint
	getuid      = os.Getuid
	getgid      = os.Getgid
)

// Error is what the engine or a safety check refused, in words for the page.
type Error struct{ text string }

func (e *Error) Error() string { return e.text }

func fail(format string, args ...any) error { return &Error{fmt.Sprintf(format, args...)} }

// Cache -----------------------------------------------------------------------------------------------------------

type cacheEntry struct {
	at    time.Time
	value any
}

var (
	cacheLock sync.Mutex
	cache     = map[string]cacheEntry{}
)

func cached[T any](key string, maxAge time.Duration, compute func() T) T {
	cacheLock.Lock()
	hit, ok := cache[key]
	cacheLock.Unlock()
	if ok && time.Since(hit.at) < maxAge {
		return hit.value.(T)
	}
	value := compute()
	cacheLock.Lock()
	cache[key] = cacheEntry{time.Now(), value}
	cacheLock.Unlock()
	return value
}

// Forget drops cached answers (all of them when no key is given), after an action changed something.
func Forget(keys ...string) {
	cacheLock.Lock()
	defer cacheLock.Unlock()
	if len(keys) == 0 {
		clear(cache)
	}
	for _, key := range keys {
		delete(cache, key)
	}
}

// Calling the engine ----------------------------------------------------------------------------------------------

func isPodman() bool {
	argv := CLI()
	return len(argv) > 0 && strings.HasPrefix(strings.ToLower(filepath.Base(argv[0])), "podman")
}

func inWSL() bool {
	argv := CLI()
	return len(argv) > 0 && argv[0] == "wsl"
}

func jsonFormat() []string {
	if isPodman() {
		return []string{"--format", "json"}
	}
	return []string{"--format", "{{json .}}"}
}

// engineArgv is the engine's command with args (a new slice: CLI() is shared).
func engineArgv(args ...string) []string {
	return append(append([]string{}, CLI()...), args...)
}

func run(timeout time.Duration, args ...string) plat.Result {
	return runCommand(timeout, engineArgv(args...)...)
}

func cut(value string, n int) string {
	runes := []rune(value)
	if len(runes) > n {
		return string(runes[:n])
	}
	return value
}

func errorText(result plat.Result, what string) string {
	message := strings.TrimSpace(result.Text())
	if result.Code == 127 {
		return fmt.Sprintf("%s failed: the engine's command could not start (%s).", what, cut(message, 200))
	}
	if message != "" {
		return cut(message, 600)
	}
	return fmt.Sprintf("%s failed (exit code %d).", what, result.Code)
}

func lines(value string) []string {
	found := []string{}
	for _, line := range strings.Split(strings.ReplaceAll(value, "\r\n", "\n"), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			found = append(found, line)
		}
	}
	return found
}

// Rows ------------------------------------------------------------------------------------------------------------

// Container is one container, running or stopped, as the page shows it.
type Container struct {
	ID         string            `json:"id"`
	Short      string            `json:"short"`
	Name       string            `json:"name"`
	Image      string            `json:"image"`
	ImageID    string            `json:"image_id"`
	State      string            `json:"state"`
	Status     string            `json:"status"`
	Health     string            `json:"health"`
	Ports      []Port            `json:"ports"`
	Created    *float64          `json:"created"`
	Networks   []string          `json:"networks"`
	Volumes    []string          `json:"volumes"`
	Project    string            `json:"project"`
	Service    string            `json:"service"`
	ProjectDir string            `json:"project_dir"`
	labels     map[string]string // until MergeDetails turns them into project / service / folder
}

var healthPattern = regexp.MustCompile(`\((healthy|unhealthy|health: starting)\)`)

// ContainerRow reads one line of `ps -a` (Docker or Podman).
func ContainerRow(row map[string]any) Container {
	names := asList(field(row, "Names", "Name"))
	id := normID(field(row, "ID", "Id"))
	name := cut(id, 12)
	if len(names) > 0 {
		name = strings.TrimLeft(names[0], "/")
	}
	state := strings.ToLower(text(field(row, "State")))
	status := text(field(row, "Status"))
	health := strings.ToLower(text(field(row, "HealthStatus", "Health")))
	if health == "" || health == "none" {
		health = ""
		if match := healthPattern.FindStringSubmatch(status); match != nil {
			health = strings.ReplaceAll(match[1], "health: ", "")
		}
	}
	if status == "" {
		status = state
	}
	return Container{ID: id, Short: cut(id, 12), Name: name, Image: text(field(row, "Image")),
		ImageID: normID(field(row, "ImageID")), State: state, Status: status, Health: health,
		Ports: ParsePorts(field(row, "Ports")), Created: firstTime(row, "CreatedAt", "Created"),
		labels: Labels(field(row, "Labels")), Networks: asList(field(row, "Networks")), Volumes: []string{}}
}

type details struct {
	name, imageID, state string
	labels               map[string]string
	volumes, networks    []string
}

// InspectDetails reads `container inspect` (the same shape on Docker and Podman): per container ID, the volumes it
// mounts, its networks, its image ID and labels.
func InspectDetails(items []map[string]any) map[string]details {
	found := map[string]details{}
	for _, item := range items {
		id := normID(field(item, "Id", "ID"))
		if id == "" {
			continue
		}
		configs, _ := item["Config"].(map[string]any)
		volumes := []string{}
		mounts, _ := item["Mounts"].([]any)
		for _, mount := range mounts {
			if m, ok := mount.(map[string]any); ok && strings.ToLower(text(m["Type"])) == "volume" && text(m["Name"]) != "" {
				volumes = append(volumes, pyStr(m["Name"]))
			}
		}
		settings, _ := item["NetworkSettings"].(map[string]any)
		networks := asList(settings["Networks"])
		state := ""
		if object, ok := item["State"].(map[string]any); ok {
			state = text(object["Status"])
		} else {
			state = text(item["State"])
		}
		found[id] = details{name: strings.TrimLeft(text(item["Name"]), "/"), imageID: normID(item["Image"]),
			labels: Labels(configs["Labels"]), volumes: volumes, networks: networks, state: strings.ToLower(state)}
	}
	return found
}

// MergeDetails completes ps rows with what only inspect knows; the labels become project / service / folder.
func MergeDetails(rows []Container, found map[string]details) []Container {
	merged := make([]Container, 0, len(rows))
	for _, row := range rows {
		if extra, ok := found[row.ID]; ok {
			row.Volumes = extra.volumes
			if len(extra.networks) > 0 {
				row.Networks = extra.networks
			}
			if extra.imageID != "" {
				row.ImageID = extra.imageID
			}
			if len(extra.labels) > 0 {
				row.labels = extra.labels
			}
		}
		row.Project, row.Service, row.ProjectDir = row.labels[projectLabel], row.labels[serviceLabel], row.labels[workdirLabel]
		row.labels = nil
		merged = append(merged, row)
	}
	slices.SortStableFunc(merged, func(a, b Container) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return merged
}

// Group is the containers of one Compose project.
type Group struct {
	Project    string      `json:"project"`
	Title      string      `json:"title"`
	Compose    bool        `json:"compose"`
	Dir        string      `json:"dir"`
	Running    int         `json:"running"`
	Containers []Container `json:"containers"`
}

// GroupByProject puts containers per Compose project (by its label), in name order; the rest last, under "Other
// containers".
func GroupByProject(rows []Container) []Group {
	groups := map[string][]Container{}
	names := []string{}
	for _, row := range rows {
		if _, ok := groups[row.Project]; !ok && row.Project != "" {
			names = append(names, row.Project)
		}
		groups[row.Project] = append(groups[row.Project], row)
	}
	slices.SortStableFunc(names, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
	if _, ok := groups[""]; ok {
		names = append(names, "")
	}
	found := []Group{}
	for _, name := range names {
		group := Group{Project: name, Title: name, Compose: name != "", Containers: groups[name]}
		if name == "" {
			group.Title = otherTitle
		}
		for _, row := range groups[name] {
			if group.Dir == "" {
				group.Dir = row.ProjectDir
			}
			if row.State == "running" {
				group.Running++
			}
		}
		found = append(found, group)
	}
	return found
}

// SplitRef splits "docker.io/library/alpine:3.20" into ("docker.io/library/alpine", "3.20"); a registry port is
// not a tag.
func SplitRef(ref string) (string, string) {
	ref, _, _ = strings.Cut(ref, "@")
	last := ref[strings.LastIndex(ref, "/")+1:]
	if strings.Contains(last, ":") {
		cut := strings.LastIndex(ref, ":")
		return ref[:cut], ref[cut+1:]
	}
	if ref != "" && ref != "<none>" {
		return ref, "latest"
	}
	return ref, "<none>"
}

// Image is one name of an image (an image with two tags is two rows).
type Image struct {
	Key        string   `json:"key"`
	ID         string   `json:"id"`
	Short      string   `json:"short"`
	Repository string   `json:"repository"`
	Tag        string   `json:"tag"`
	Name       string   `json:"name"`
	Size       *int64   `json:"size"`
	SizeText   string   `json:"size_text"`
	Created    *float64 `json:"created"`
	Dangling   bool     `json:"dangling"`
	UsedBy     []string `json:"used_by"`
	Containers int      `json:"containers"`
}

// ImageRows reads Docker's row per repository:tag and Podman's row per image with its RepoTags: one row per name.
func ImageRows(items []map[string]any) []Image {
	rows := []Image{}
	for _, item := range items {
		id := normID(field(item, "ID", "Id"))
		rawSize := field(item, "Size")
		created := firstTime(item, "CreatedAt", "Created")
		var names [][2]string
		if repository := field(item, "Repository"); repository != nil {
			tag := text(field(item, "Tag"))
			if tag == "" {
				tag = "<none>"
			}
			names = [][2]string{{pyStr(repository), tag}}
		} else {
			for _, tag := range asList(field(item, "RepoTags")) {
				if tag != "<none>:<none>" {
					repository, version := SplitRef(tag)
					names = append(names, [2]string{repository, version})
				}
			}
			if len(names) == 0 {
				names = [][2]string{{"<none>", "<none>"}}
			}
		}
		for _, pair := range names {
			repository, tag := pair[0], pair[1]
			dangling := repository == "<none>"
			name := repository + ":" + tag
			if dangling {
				name = ""
			} else if tag == "<none>" {
				name = repository
			}
			rows = append(rows, Image{Key: id + "|" + name, ID: id, Short: cut(id, 12), Repository: repository, Tag: tag,
				Name: name, Size: ParseSize(rawSize), SizeText: SizeText(rawSize), Created: created, Dangling: dangling,
				UsedBy: []string{}})
		}
	}
	return rows
}

func usesImage(container Container, image Image) bool {
	if container.ImageID != "" && image.ID != "" {
		return container.ImageID == image.ID
	}
	return container.Image != "" && (container.Image == image.Name || container.Image == image.Short || container.Image == image.ID)
}

// Volume is one volume.
type Volume struct {
	Name      string   `json:"name"`
	Driver    string   `json:"driver"`
	Project   string   `json:"project"`
	Anonymous bool     `json:"anonymous"`
	Created   *float64 `json:"created"`
	Size      *int64   `json:"size"`
	SizeText  string   `json:"size_text"`
	UsedBy    []string `json:"used_by"`
}

// VolumeRows reads `volume ls`.
func VolumeRows(items []map[string]any) []Volume {
	rows := []Volume{}
	for _, item := range items {
		name := text(field(item, "Name"))
		if name == "" {
			continue
		}
		tags := Labels(field(item, "Labels"))
		_, anonymous := tags[anonymousLabel]
		rows = append(rows, Volume{Name: name, Driver: text(field(item, "Driver")), Project: tags[projectLabel],
			Anonymous: anonymous, Created: firstTime(item, "CreatedAt"), UsedBy: []string{}})
	}
	slices.SortStableFunc(rows, func(a, b Volume) int {
		if a.Anonymous != b.Anonymous {
			if a.Anonymous {
				return 1
			}
			return -1
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return rows
}

type sized struct {
	size *int64
	text string
}

// VolumeSizes reads per volume name its size from `system df -v` (Docker: one object with a Volumes list).
func VolumeSizes(blocks []map[string]any) map[string]sized {
	sizes := map[string]sized{}
	for _, block := range blocks {
		list, _ := field(block, "Volumes").([]any)
		for _, item := range list {
			if volume, ok := item.(map[string]any); ok {
				if name := text(field(volume, "Name", "VolumeName")); name != "" {
					raw := field(volume, "Size")
					sizes[name] = sized{ParseSize(raw), SizeText(raw)}
				}
			}
		}
	}
	return sizes
}

// Network is one network.
type Network struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Driver     string   `json:"driver"`
	Scope      string   `json:"scope"`
	Internal   bool     `json:"internal"`
	Project    string   `json:"project"`
	Default    bool     `json:"default"`
	Created    *float64 `json:"created"`
	Containers []string `json:"containers"`
}

// NetworkRows reads `network ls`.
func NetworkRows(items []map[string]any) []Network {
	rows := []Network{}
	for _, item := range items {
		name := text(field(item, "Name"))
		if name == "" {
			continue
		}
		scope := text(field(item, "Scope"))
		if scope == "" {
			scope = "local"
		}
		internal := field(item, "Internal")
		if internal == nil {
			internal = "false"
		}
		rows = append(rows, Network{ID: normID(field(item, "ID", "Id")), Name: name, Driver: text(field(item, "Driver")),
			Scope: scope, Internal: strings.ToLower(pyStr(internal)) == "true", Project: Labels(field(item, "Labels"))[projectLabel],
			Default: slices.Contains(defaultNetworks, name), Created: firstTime(item, "CreatedAt", "Created"), Containers: []string{}})
	}
	slices.SortStableFunc(rows, func(a, b Network) int {
		if a.Default != b.Default {
			if a.Default {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return rows
}

// Disk is one line of `system df`: Images / Containers / Local Volumes / Build Cache.
type Disk struct {
	Type        string `json:"type"`
	Total       string `json:"total"`
	Active      string `json:"active"`
	Size        string `json:"size"`
	Reclaimable string `json:"reclaimable"`
}

// DiskRows reads `system df`.
func DiskRows(items []map[string]any) []Disk {
	rows := []Disk{}
	or := func(value any) string {
		if value == nil {
			return ""
		}
		return pyStr(value)
	}
	for _, item := range items {
		kind := text(field(item, "Type"))
		if kind == "" {
			continue
		}
		reclaimable := ""
		switch value := field(item, "Reclaimable").(type) {
		case nil:
		case string:
			reclaimable = value
		default:
			reclaimable = HumanSize(ParseSize(value))
		}
		rows = append(rows, Disk{Type: kind, Total: or(field(item, "TotalCount", "Total")), Active: or(field(item, "Active")),
			Size: SizeText(field(item, "Size")), Reclaimable: reclaimable})
	}
	return rows
}

// Engine ----------------------------------------------------------------------------------------------------------

// DefaultBackupFolder is where volume backups go unless the user picks another folder.
func DefaultBackupFolder() string { return filepath.Join(plat.Home, "ervin-dev-tools-backups") }

func absolute(folder string) string {
	path := config.ExpandUser(strings.TrimSpace(folder))
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

// backupFolder is the folder for backups as an absolute path. On macOS the engine runs in a VM (Colima, Podman)
// that sees only the home folder: a backup written elsewhere would land inside the VM and never reach this computer.
func backupFolder(folder string) (string, error) {
	if strings.TrimSpace(folder) == "" {
		folder = DefaultBackupFolder()
	}
	path := absolute(folder)
	if plat.Mac && !plat.Inside(path, plat.Home) {
		return "", fail("On macOS the container engine only sees your home folder. Pick a folder inside it.")
	}
	return path, nil
}

// enginePath is a folder of this computer as the engine must be told it in a bind mount.
func enginePath(path string) string {
	if inWSL() {
		return WSLPath(path)
	}
	return path
}

func backupImageName() string {
	if isPodman() {
		return backupImagePodman
	}
	return backupImage
}

var colimaLine = regexp.MustCompile(`^(cpu|memory|disk):\s*(\d+)\s*$`)

// colimaSettings are Colima's last CPU / memory (GB) / disk (GB) from its config, else the light defaults.
func colimaSettings() map[string]int {
	found := map[string]int{}
	for key, value := range colimaDefaults {
		found[key] = value
	}
	home := os.Getenv("COLIMA_HOME")
	if home == "" {
		home = filepath.Join(plat.Home, ".colima")
	}
	data, err := os.ReadFile(filepath.Join(home, "default", "colima.yaml"))
	if err != nil {
		return found
	}
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		if match := colimaLine.FindStringSubmatch(line); match != nil {
			found[match[1]], _ = whole(match[2])
		}
	}
	return found
}

func podmanMachines() []api.M {
	result := runCommand(15*time.Second, "podman", "machine", "list", "--format", "json")
	machines := []api.M{}
	if !result.OK() {
		return machines
	}
	for _, row := range JSONRows(result.Out) {
		running, _ := field(row, "Running").(bool)
		machines = append(machines, api.M{"name": strings.TrimRight(text(field(row, "Name")), "*"),
			"running": running || strings.ToLower(text(field(row, "LastUp"))) == "currently running"})
	}
	return machines
}

// Control says how the engine starts and stops on this computer: kind is colima, podman-machine, systemd (a
// terminal with sudo), systemd-user (rootless Docker, no password), wsl (a terminal) or "" (nothing the panel can
// do).
func Control(engine compose.Engine) api.M {
	if plat.Mac && which("colima") != "" {
		status := runCommand(15*time.Second, "colima", "status")
		return api.M{"kind": "colima", "running": status.OK(), "settings": colimaSettings(), "cpus": plat.CPUCount()}
	}
	if !plat.Linux && which("podman") != "" && (engine.Name == "Podman" || !engine.OK) {
		machines := podmanMachines()
		running := slices.ContainsFunc(machines, func(m api.M) bool { return m["running"] == true })
		return api.M{"kind": "podman-machine", "running": running, "machines": machines}
	}
	if engine.OK {
		return api.M{"kind": "", "running": true}
	}
	if plat.Linux && engine.Name == "Docker" {
		if plat.Exists(filepath.Join(plat.Home, ".config", "systemd", "user", "docker.service")) {
			return api.M{"kind": "systemd-user", "running": false, "command": "systemctl --user start docker"}
		}
		return api.M{"kind": "systemd", "running": false, "command": "sudo systemctl start docker"}
	}
	if plat.Windows && len(engine.Argv) > 0 && engine.Argv[0] == "wsl" {
		return api.M{"kind": "wsl", "running": false, "command": "wsl -e sudo service docker start"}
	}
	return api.M{"kind": "", "running": false}
}

// Plan is a command that starts or stops the engine. Terminal: it asks for a password, so it runs in a terminal
// window where the user types it; the panel never runs sudo itself.
type Plan struct {
	Argv     []string
	Title    string
	Terminal bool
}

// EnginePlan is the command for an engine action.
func EnginePlan(action, kind string, cpu, memory, disk any) (Plan, error) {
	number := func(value any, fallback int, name string, low, high int) (int, error) {
		if value == nil || value == "" {
			value = float64(fallback)
		}
		n, ok := whole(value)
		if !ok {
			return 0, fail("%s must be a whole number.", name)
		}
		if n < low || n > high {
			return 0, fail("%s must be between %d and %d.", name, low, high)
		}
		return n, nil
	}
	if action != "start" && action != "stop" {
		return Plan{}, fail("Unknown engine action %s.", action)
	}
	switch {
	case kind == "colima" && action == "stop":
		return Plan{[]string{"colima", "stop"}, "Stopping Colima", false}, nil
	case kind == "colima":
		settings := colimaSettings()
		cpus, err := number(cpu, settings["cpu"], "CPUs", 1, max(1, plat.CPUCount()))
		if err != nil {
			return Plan{}, err
		}
		gigabytes, err := number(memory, settings["memory"], "Memory (GB)", 1, 512)
		if err != nil {
			return Plan{}, err
		}
		space, err := number(disk, settings["disk"], "Disk (GB)", 10, 4000)
		if err != nil {
			return Plan{}, err
		}
		return Plan{[]string{"colima", "start", "--cpu", fmt.Sprint(cpus), "--memory", fmt.Sprint(gigabytes), "--disk", fmt.Sprint(space)},
			"Starting Colima", false}, nil
	case kind == "podman-machine":
		verb := "Stopping"
		if action == "start" {
			verb = "Starting"
		}
		return Plan{[]string{"podman", "machine", action}, verb + " the Podman machine", false}, nil
	case action == "start" && kind == "systemd-user":
		return Plan{[]string{"systemctl", "--user", "start", "docker"}, "Starting Docker", false}, nil
	case action == "start" && kind == "systemd":
		return Plan{[]string{"sudo", "systemctl", "start", "docker"}, "Start Docker", true}, nil
	case action == "start" && kind == "wsl":
		return Plan{[]string{"wsl", "-e", "sudo", "service", "docker", "start"}, "Start Docker in WSL", true}, nil
	}
	return Plan{}, fail("The panel can't do that with this engine. %s", installHint())
}

func diskSummary() []Disk {
	result := run(30*time.Second, append([]string{"system", "df"}, jsonFormat()...)...)
	if !result.OK() {
		return []Disk{}
	}
	return DiskRows(JSONRows(result.Out))
}

// EngineStatus is the engine card: which engine, versions, context, disk use and how to start or stop it. Kept for
// 10 s.
func EngineStatus(refresh bool) api.M {
	if refresh {
		Forget("engine")
	}
	return cached("engine", 10*time.Second, func() api.M {
		engine := getEngine(true)
		status := api.M{"name": engine.Name, "ok": engine.OK, "server": engine.Server, "detail": engine.Detail,
			"compose": "", "context": "", "disk": []Disk{}, "hint": "", "control": Control(engine),
			"backup_folder": DefaultBackupFolder()}
		if !engine.OK {
			status["hint"] = installHint()
			return status
		}
		if len(engine.ComposeArgv) > 0 {
			version := runCommand(10*time.Second, append(append([]string{}, engine.ComposeArgv...), "version", "--short")...)
			if version.OK() {
				status["compose"] = strings.TrimLeft(strings.TrimSpace(version.Out), "v")
			}
		}
		if !isPodman() {
			if context := run(8*time.Second, "context", "show"); context.OK() {
				status["context"] = strings.TrimSpace(context.Out)
			}
		}
		status["disk"] = diskSummary()
		return status
	})
}

// rootless Docker: root in a container is the user on the computer, so files it writes are the user's already.
func rootless() bool {
	return cached("rootless", 300*time.Second, func() bool {
		result := run(15*time.Second, "info", "--format", "{{json .SecurityOptions}}")
		return result.OK() && strings.Contains(result.Out, "rootless")
	})
}

// Containers ------------------------------------------------------------------------------------------------------

type containerList struct {
	rows []Container
	err  string
}

// Containers is every container, running or stopped, with its volumes and networks, and an error text.
func Containers(fresh bool) ([]Container, string) {
	if fresh {
		Forget("containers")
	}
	found := cached("containers", 2*time.Second, func() containerList {
		result := run(20*time.Second, append([]string{"ps", "-a", "--no-trunc"}, jsonFormat()...)...)
		if !result.OK() {
			return containerList{[]Container{}, errorText(result, "Listing the containers")}
		}
		rows := []Container{}
		for _, item := range JSONRows(result.Out) {
			if row := ContainerRow(item); row.ID != "" {
				rows = append(rows, row)
			}
		}
		extra := map[string]details{}
		if len(rows) > 0 {
			// A container removed between the two calls makes inspect exit 1; the others are still printed.
			args := []string{"container", "inspect"}
			for _, row := range rows {
				args = append(args, row.ID)
			}
			extra = InspectDetails(JSONRows(run(30*time.Second, args...).Out))
		}
		return containerList{MergeDetails(rows, extra), ""}
	})
	return found.rows, found.err
}

// users is every container for a safety check: an error means nothing can be removed now.
func users() ([]Container, error) {
	rows, err := Containers(true)
	if err != "" {
		return nil, fail("Could not check which containers use it, so nothing was removed. %s", err)
	}
	return rows, nil
}

// FindContainer is the container with that name or ID.
func FindContainer(ident string) (Container, error) {
	ident = strings.TrimSpace(ident)
	if !namePattern.MatchString(ident) {
		return Container{}, fail("That is not a container name or ID.")
	}
	rows, err := users()
	if err != nil {
		return Container{}, err
	}
	for _, row := range rows {
		if ident == row.ID || ident == row.Name || (len(ident) >= 12 && strings.HasPrefix(row.ID, ident)) {
			return row, nil
		}
	}
	return Container{}, fail("That container is not there any more (removed meanwhile?).")
}

var containerActions = map[string]struct {
	verb    string
	timeout time.Duration
}{"start": {"Started", 60 * time.Second}, "stop": {"Stopped", 120 * time.Second}, "restart": {"Restarted", 150 * time.Second}}

// ContainerAction starts, stops or restarts a container.
func ContainerAction(ident, action string) (string, error) {
	plan, ok := containerActions[action]
	if !ok {
		return "", fail("Unknown action %s.", action)
	}
	row, err := FindContainer(ident)
	if err != nil {
		return "", err
	}
	result := run(plan.timeout, action, row.ID)
	Forget()
	if !result.OK() {
		return "", fail("%s", errorText(result, strings.ToUpper(action[:1])+action[1:]+" "+row.Name))
	}
	return plan.verb + " " + row.Name + ".", nil
}

// RemoveContainer removes a stopped container, without -v: its volumes stay.
func RemoveContainer(ident string) (string, error) {
	row, err := FindContainer(ident)
	if err != nil {
		return "", err
	}
	if slices.Contains(activeStates, row.State) {
		return "", fail("%s is %s. Stop it first: only stopped containers are removed here.", row.Name, row.State)
	}
	result := run(60*time.Second, "rm", row.ID)
	Forget()
	if !result.OK() {
		return "", fail("%s", errorText(result, "Removing "+row.Name))
	}
	return "Removed " + row.Name + ". Its volumes are kept.", nil
}

// InspectContainer is `container inspect` without secret values.
func InspectContainer(ident string) (api.M, error) {
	row, err := FindContainer(ident)
	if err != nil {
		return nil, err
	}
	result := run(15*time.Second, "container", "inspect", row.ID)
	items := JSONRows(result.Out)
	if len(items) == 0 {
		return nil, fail("%s", errorText(result, "Inspecting "+row.Name))
	}
	return api.M{"name": row.Name, "data": Mask(map[string]any(items[0]))}, nil
}

// LogsArgv follows a container's log.
func LogsArgv(row Container) []string {
	return engineArgv("logs", "--follow", "--tail", "300", "--timestamps", row.ID)
}

// ShellArgv opens bash (else sh) in a container.
func ShellArgv(row Container) []string {
	inner := "if command -v bash >/dev/null 2>&1; then exec bash; else exec sh; fi"
	return engineArgv("exec", "-it", row.ID, "sh", "-c", inner)
}

// Images ----------------------------------------------------------------------------------------------------------

type imageList struct {
	rows []Image
	err  string
}

// Images is every image (one row per name) with the containers that use it, and an error text.
func Images(fresh bool) ([]Image, string) {
	if fresh {
		Forget("images")
	}
	listed := cached("images", 2*time.Second, func() imageList {
		result := run(30*time.Second, append([]string{"images", "--no-trunc"}, jsonFormat()...)...)
		if !result.OK() {
			return imageList{[]Image{}, errorText(result, "Listing the images")}
		}
		return imageList{ImageRows(JSONRows(result.Out)), ""}
	})
	containers, _ := Containers(fresh)
	found := make([]Image, 0, len(listed.rows))
	for _, row := range listed.rows {
		row.UsedBy = []string{}
		for _, container := range containers {
			if usesImage(container, row) {
				row.UsedBy = append(row.UsedBy, container.Name)
			}
		}
		row.Containers = len(row.UsedBy)
		found = append(found, row)
	}
	slices.SortStableFunc(found, func(a, b Image) int {
		if a.Dangling != b.Dangling {
			if a.Dangling {
				return 1
			}
			return -1
		}
		if c := strings.Compare(strings.ToLower(a.Repository), strings.ToLower(b.Repository)); c != 0 {
			return c
		}
		return strings.Compare(a.Tag, b.Tag)
	})
	return found, listed.err
}

// Dangling is what `image prune` (dangling only) would remove: images without a name that no container uses.
func Dangling() (api.M, error) {
	rows, err := Images(true)
	if err != "" {
		return nil, fail("%s", err)
	}
	unused := map[string]Image{}
	for _, row := range rows {
		if row.Dangling && len(row.UsedBy) == 0 {
			unused[row.ID] = row
		}
	}
	var total int64
	for _, row := range unused {
		if row.Size != nil {
			total += *row.Size
		}
	}
	return api.M{"count": len(unused), "size": total, "size_text": HumanSize(&total)}, nil
}

var pruned = regexp.MustCompile(`^[0-9a-f]{12,64}$`)

// PruneDangling runs `image prune -f`: dangling images only (never -a), the ones no container uses.
func PruneDangling() (string, error) {
	result := run(600*time.Second, "image", "prune", "-f")
	Forget()
	if !result.OK() {
		return "", fail("%s", errorText(result, "Removing dangling images"))
	}
	output := lines(result.Out)
	// Docker: "deleted: sha256:…" lines and "Total reclaimed space: 1.2GB"; Podman: the removed IDs.
	removed := slices.ContainsFunc(output, func(line string) bool {
		return strings.HasPrefix(strings.ToLower(line), "deleted:") || pruned.MatchString(line)
	})
	if !removed {
		return "There were no unused dangling images.", nil
	}
	for i := len(output) - 1; i >= 0; i-- {
		if strings.Contains(strings.ToLower(output[i]), "reclaimed") {
			return "Removed the unused dangling images. " + strings.TrimRight(output[i], ".") + ".", nil
		}
	}
	return "Removed the unused dangling images.", nil
}

// RemoveImage is refused while any container, running or stopped, uses the image. Never -f.
func RemoveImage(id, name string) (string, error) {
	id = normID(id)
	if !imageID.MatchString(id) {
		return "", fail("That is not an image ID.")
	}
	rows, listErr := Images(true)
	if listErr != "" {
		return "", fail("%s", listErr)
	}
	index := slices.IndexFunc(rows, func(r Image) bool { return r.ID == id && (name == "" || r.Name == name) })
	if index < 0 {
		return "", fail("That image is not there any more.")
	}
	row := rows[index]
	label := row.Name
	if label == "" {
		label = row.Short
	}
	containers, err := users()
	if err != nil {
		return "", err
	}
	used := []string{}
	for _, container := range containers {
		if usesImage(container, row) {
			used = append(used, container.Name)
		}
	}
	if len(used) > 0 {
		return "", fail("%s is used by %s. Remove those containers first (stopped ones count too).", label, strings.Join(used, ", "))
	}
	target := row.ID
	if row.Name != "" && row.Tag != "<none>" {
		target = row.Name
	}
	result := run(120*time.Second, "rmi", target)
	Forget()
	if !result.OK() {
		return "", fail("%s", errorText(result, "Removing "+label))
	}
	return "Removed " + label + ".", nil
}

// PullArgv pulls an image.
func PullArgv(name string) ([]string, error) {
	name = strings.TrimSpace(name)
	if !imageRef.MatchString(name) {
		return nil, fail("Write an image name such as alpine, postgres:17 or ghcr.io/owner/image:tag.")
	}
	return engineArgv("pull", name), nil
}

// Volumes ---------------------------------------------------------------------------------------------------------

func volumeNames() (map[string]bool, error) {
	result := run(20*time.Second, append([]string{"volume", "ls"}, jsonFormat()...)...)
	if !result.OK() {
		return nil, fail("%s", errorText(result, "Listing the volumes"))
	}
	names := map[string]bool{}
	for _, row := range VolumeRows(JSONRows(result.Out)) {
		names[row.Name] = true
	}
	return names, nil
}

// diskVerbose is volume sizes from `system df -v`, which takes a while on a busy engine: kept for 10 s.
func diskVerbose() map[string]sized {
	return cached("df-v", 10*time.Second, func() map[string]sized {
		result := run(90*time.Second, append([]string{"system", "df", "-v"}, jsonFormat()...)...)
		if !result.OK() {
			return map[string]sized{}
		}
		return VolumeSizes(JSONRows(result.Out))
	})
}

// Volumes is every volume with its size, Compose project and the containers that use it, and an error text.
func Volumes(fresh bool) ([]Volume, string) {
	result := run(20*time.Second, append([]string{"volume", "ls"}, jsonFormat()...)...)
	if !result.OK() {
		return []Volume{}, errorText(result, "Listing the volumes")
	}
	rows := VolumeRows(JSONRows(result.Out))
	sizes := diskVerbose()
	containers, _ := Containers(fresh)
	for i := range rows {
		size := sizes[rows[i].Name]
		rows[i].Size, rows[i].SizeText = size.size, size.text
		for _, container := range containers {
			if slices.Contains(container.Volumes, rows[i].Name) {
				rows[i].UsedBy = append(rows[i].UsedBy, container.Name)
			}
		}
	}
	return rows, ""
}

// RemoveVolume removes a volume only with its name typed by the user, only when no container (running or stopped)
// uses it. Never -f.
func RemoveVolume(name, typed string) (string, error) {
	if !namePattern.MatchString(name) {
		return "", fail("That is not a volume name.")
	}
	if typed != name {
		return "", fail("Type the volume's name exactly to remove it.")
	}
	names, err := volumeNames()
	if err != nil {
		return "", err
	}
	if !names[name] {
		return "", fail("There is no volume %s any more.", name)
	}
	containers, err := users()
	if err != nil {
		return "", err
	}
	used := []string{}
	for _, container := range containers {
		if slices.Contains(container.Volumes, name) {
			used = append(used, container.Name)
		}
	}
	if len(used) > 0 {
		return "", fail("%s is used by %s. Remove those containers first (stopped ones count too).", name, strings.Join(used, ", "))
	}
	result := run(60*time.Second, "volume", "rm", name)
	Forget()
	if !result.OK() {
		return "", fail("%s", errorText(result, "Removing "+name))
	}
	return "Removed volume " + name + ".", nil
}

// BackupPlan packs a volume into a .tar.gz in a folder, with a throwaway alpine container that mounts it read-only.
type BackupPlan struct {
	Argv   []string
	Folder string
	File   string
}

// Backup is the plan for backing up a volume.
func Backup(volume, folder string) (BackupPlan, error) {
	if !namePattern.MatchString(volume) {
		return BackupPlan{}, fail("That is not a volume name.")
	}
	names, err := volumeNames()
	if err != nil {
		return BackupPlan{}, err
	}
	if !names[volume] {
		return BackupPlan{}, fail("There is no volume %s.", volume)
	}
	folder, err = backupFolder(folder)
	if err != nil {
		return BackupPlan{}, err
	}
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return BackupPlan{}, fail("Could not make the folder %s: %s", folder, reason(err))
	}
	filename := volume + "-" + time.Now().Format("20060102-150405") + ".tar.gz"
	argv := engineArgv("run", "--rm", "-v", volume+":/from:ro", "-v", enginePath(folder)+":/to", backupImageName())
	if owner := backupOwner(); owner != "" {
		// Docker Engine on Linux runs the container as root: the file is handed to the user, who can then delete it.
		// Where the folder doesn't allow it (a share, Docker Desktop's VM) the backup still counts.
		argv = append(argv, "sh", "-c", `tar czf "/to/$1" -C /from . && { chown "$2" "/to/$1" 2>/dev/null || true; }`, "sh", filename, owner)
	} else {
		argv = append(argv, "tar", "czf", "/to/"+filename, "-C", "/from", ".")
	}
	return BackupPlan{argv, folder, filepath.Join(folder, filename)}, nil
}

func reason(err error) string {
	if pathErr, ok := err.(*os.PathError); ok {
		return pathErr.Err.Error()
	}
	return err.Error()
}

func backupOwner() string {
	if !plat.Linux || isPodman() || inWSL() || rootless() {
		return ""
	}
	return fmt.Sprintf("%d:%d", getuid(), getgid())
}

// RestorePlan unpacks a backup into a NEW volume.
type RestorePlan struct {
	Argv   []string
	Folder string
	Volume string
}

// Restore is the plan for unpacking a backup into a new volume: an existing name is refused, so nothing is ever
// overwritten.
func Restore(path, newName string) (RestorePlan, error) {
	newName = strings.TrimSpace(newName)
	if !namePattern.MatchString(newName) {
		return RestorePlan{}, fail("Give the new volume a name: letters, digits, _ . - (not starting with them).")
	}
	path = absolute(path)
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return RestorePlan{}, fail("There is no backup file at %s.", path)
	}
	if !hasBackupSuffix(path) {
		return RestorePlan{}, fail("A backup is a .tar.gz file.")
	}
	names, err := volumeNames()
	if err != nil {
		return RestorePlan{}, err
	}
	if names[newName] {
		return RestorePlan{}, fail("A volume named %s exists already. Restore into a new name: nothing is overwritten.", newName)
	}
	folder, err := backupFolder(filepath.Dir(path))
	if err != nil {
		return RestorePlan{}, err
	}
	argv := engineArgv("run", "--rm", "-v", newName+":/to", "-v", enginePath(folder)+":/from:ro", backupImageName(),
		"tar", "xzf", "/from/"+filepath.Base(path), "-C", "/to")
	return RestorePlan{argv, folder, newName}, nil
}

func hasBackupSuffix(name string) bool {
	lower := strings.ToLower(name)
	return slices.ContainsFunc(backupSuffixes, func(suffix string) bool { return strings.HasSuffix(lower, suffix) })
}

// Backups are the .tar.gz files in the backup folder, newest first.
func Backups(folder string) api.M {
	if strings.TrimSpace(folder) == "" {
		folder = DefaultBackupFolder()
	}
	folder = absolute(folder)
	files := []api.M{}
	entries, _ := os.ReadDir(folder)
	for _, entry := range entries {
		path := filepath.Join(folder, entry.Name())
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || !hasBackupSuffix(entry.Name()) {
			continue
		}
		size := info.Size()
		files = append(files, api.M{"name": entry.Name(), "path": path, "size": size, "size_text": HumanSize(&size),
			"modified": float64(info.ModTime().UnixNano()) / 1e9})
	}
	slices.SortStableFunc(files, func(a, b api.M) int {
		x, y := a["modified"].(float64), b["modified"].(float64)
		switch {
		case x > y:
			return -1
		case x < y:
			return 1
		}
		return 0
	})
	info, err := os.Stat(folder)
	return api.M{"folder": folder, "exists": err == nil && info.IsDir(), "files": files}
}

// Networks --------------------------------------------------------------------------------------------------------

// Networks is every network with the containers on it, and an error text.
func Networks(fresh bool) ([]Network, string) {
	result := run(20*time.Second, append([]string{"network", "ls", "--no-trunc"}, jsonFormat()...)...)
	if !result.OK() {
		return []Network{}, errorText(result, "Listing the networks")
	}
	rows := NetworkRows(JSONRows(result.Out))
	containers, _ := Containers(fresh)
	for i := range rows {
		for _, container := range containers {
			if slices.Contains(container.Networks, rows[i].Name) {
				rows[i].Containers = append(rows[i].Containers, container.Name)
			}
		}
	}
	return rows, ""
}

// RemoveNetwork removes only a network someone made (never bridge, host, none…) that no container, running or
// stopped, is on.
func RemoveNetwork(name string) (string, error) {
	if !namePattern.MatchString(name) {
		return "", fail("That is not a network name.")
	}
	if slices.Contains(defaultNetworks, name) {
		return "", fail("%s is one of the engine's own networks; it stays.", name)
	}
	rows, listErr := Networks(true)
	if listErr != "" {
		return "", fail("%s", listErr)
	}
	if !slices.ContainsFunc(rows, func(r Network) bool { return r.Name == name }) {
		return "", fail("There is no network %s any more.", name)
	}
	containers, err := users()
	if err != nil {
		return "", err
	}
	used := []string{}
	for _, container := range containers {
		if slices.Contains(container.Networks, name) {
			used = append(used, container.Name)
		}
	}
	if len(used) > 0 {
		return "", fail("%s has containers on it: %s. Remove those containers first (stopped ones count too).", name, strings.Join(used, ", "))
	}
	result := run(60*time.Second, "network", "rm", name)
	Forget()
	if !result.OK() {
		return "", fail("%s", errorText(result, "Removing "+name))
	}
	return "Removed network " + name + ".", nil
}
