package routes

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/ahmedturbe/ervin-dev-tools/internal/api"
	"github.com/ahmedturbe/ervin-dev-tools/internal/compose"
	"github.com/ahmedturbe/ervin-dev-tools/internal/config"
	"github.com/ahmedturbe/ervin-dev-tools/internal/jobs"
	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
	"github.com/ahmedturbe/ervin-dev-tools/internal/project"
	"github.com/ahmedturbe/ervin-dev-tools/internal/scripts"
)

// Containers: every Docker Compose stack of the project, each service's state, ports, CPU and memory, and
// start / stop / restart / logs / shell per service or for the whole stack.
//
// Nothing here deletes data: "Down" removes the containers but keeps volumes (the databases), and there is no
// button for `down -v` or `volume rm`.

var stackActions = map[string]struct {
	verb string
	args []string
}{
	"up":      {"Starting", []string{"up", "-d", "--wait"}},
	"stop":    {"Stopping", []string{"stop"}},
	"restart": {"Restarting", []string{"restart"}},
	"down":    {"Removing the containers of", []string{"down", "--timeout", "60"}},
	"pull":    {"Pulling images for", []string{"pull"}},
	"build":   {"Building", []string{"build"}},
}

type stack struct{ dir, rel string }

func relative(base, path string) string {
	rel, err := filepath.Rel(base, path)
	if err != nil {
		return path
	}
	return filepath.ToSlash(rel)
}

func findStack(p *project.Project, dir string) (stack, error) {
	if !slices.Contains(p.ComposeDirs(), dir) {
		return stack{}, api.Fail("That compose folder is not part of this project.")
	}
	return stack{dir, relative(p.Path, dir)}, nil
}

// stackKey is one job per stack for its lifecycle (start and stop can't run at once), one per service.
func stackKey(rel, service string) string {
	base := "compose"
	if rel != "." {
		base = "compose-" + strings.Trim(unsafeName.ReplaceAllString(rel, "-"), "-.")
	}
	if service != "" {
		return base + "-" + service
	}
	return base
}

// customScripts are a project's own scripts for the whole stack (start / stop), from .edt.json → containers.
type customScripts struct {
	start, stop                        any
	services                           []string
	stopWarning, startLabel, stopLabel any
}

func projectCustom(p *project.Project) customScripts {
	section := p.Section("containers")
	services := []string{}
	if list, ok := section["services"].([]any); ok {
		for _, item := range list {
			if name, ok := item.(string); ok {
				services = append(services, name)
			}
		}
	}
	return customScripts{start: truthy(section["start"]), stop: truthy(section["stop"]), services: services,
		stopWarning: section["stop_warning"], startLabel: section["start_label"], stopLabel: section["stop_label"]}
}

// truthy is the value, or nil when Python would read it as false ("" , [], {}, 0, false).
func truthy(value any) any {
	switch v := value.(type) {
	case string:
		if v == "" {
			return nil
		}
	case []any:
		if len(v) == 0 {
			return nil
		}
	case map[string]any:
		if len(v) == 0 {
			return nil
		}
	case bool:
		if !v {
			return nil
		}
	case float64:
		if v == 0 {
			return nil
		}
	}
	return value
}

func textOr(value any, fallback string) string {
	if text, ok := value.(string); ok && text != "" {
		return text
	}
	return fallback
}

func serviceRow(service compose.Service, state compose.State, usage map[string]compose.Stat, busy bool) api.M {
	row := api.M{"image": service.Image, "build": service.Build, "ports": service.Ports, "profiles": service.Profiles,
		"kind": service.Kind, "container_name": service.ContainerName, "service": service.Name,
		"state": state.State, "health": state.Health, "status": state.Status, "name": state.Name,
		"cpu": nil, "memory": nil, "busy": busy}
	if row["ports"] == nil {
		row["ports"] = []compose.Port{}
	}
	if row["profiles"] == nil {
		row["profiles"] = []string{}
	}
	if stat, ok := usage[service.Name]; ok {
		row["cpu"], row["memory"] = stat.CPU, stat.Memory
	}
	return row
}

func stackList(p *project.Project, withStats bool) []api.M {
	engine := compose.GetEngine(false)
	custom := projectCustom(p)
	stacks := []api.M{}
	for _, dir := range p.ComposeDirs() {
		info := stack{dir, relative(p.Path, dir)}
		data, configError := compose.Config(dir)
		var states map[string]compose.State
		psError := engine.Detail
		if engine.OK {
			states, psError = compose.Ps(dir)
		}
		name := textOr(data["name"], filepath.Base(dir))
		usage := map[string]compose.Stat{}
		if withStats && slices.ContainsFunc(mapValues(states), func(s compose.State) bool { return s.State == "running" }) {
			usage = compose.Stats(name)
		}
		rows := []api.M{}
		for _, service := range compose.PublicServices(compose.Services(data)) {
			rows = append(rows, serviceRow(service, states[service.Name], usage, p.Jobs.Running(stackKey(info.rel, service.Name))))
		}
		// Services Compose knows only from running containers (removed from the file since) still show.
		orphans := []string{}
		for serviceName := range states {
			if !slices.ContainsFunc(rows, func(row api.M) bool { return row["service"] == serviceName }) {
				orphans = append(orphans, serviceName)
			}
		}
		slices.Sort(orphans)
		for _, serviceName := range orphans {
			state := states[serviceName]
			rows = append(rows, api.M{"service": serviceName, "image": "", "ports": []any{}, "profiles": []any{}, "kind": nil,
				"state": state.State, "health": state.Health, "status": state.Status, "id": state.ID, "name": state.Name, "orphan": true})
		}
		if len(custom.services) > 0 {
			slices.SortStableFunc(rows, func(a, b api.M) int {
				aOwn, bOwn := slices.Contains(custom.services, a["service"].(string)), slices.Contains(custom.services, b["service"].(string))
				if aOwn != bOwn {
					if aOwn {
						return -1
					}
					return 1
				}
				return strings.Compare(a["service"].(string), b["service"].(string))
			})
		}
		if states != nil {
			psError = ""
		}
		stacks = append(stacks, api.M{"dir": info.dir, "rel": info.rel, "name": name, "error": configError, "ps_error": psError,
			"services": rows, "busy": p.Jobs.Running(stackKey(info.rel, "")), "key": stackKey(info.rel, "")})
	}
	return stacks
}

func mapValues[K comparable, V any](items map[K]V) []V {
	values := make([]V, 0, len(items))
	for _, value := range items {
		values = append(values, value)
	}
	return values
}

func startCustom(p *project.Project, start bool, custom customScripts) (any, error) {
	script, label, fallback := custom.stop, custom.stopLabel, "Stopping everything"
	if start {
		script, label, fallback = custom.start, custom.startLabel, "Starting the containers"
	}
	if script == nil {
		return nil, api.Fail("This project has no own script for that (.edt.json → containers).")
	}
	key := "compose"
	if dirs := p.ComposeDirs(); len(dirs) > 0 {
		key = stackKey(relative(p.Path, dirs[0]), "")
	}
	argv, err := scripts.ArgvFor(script, p.Path)
	if err != nil {
		return nil, api.Fail("%s", err.Error())
	}
	job, err := p.Jobs.Start(key, argv, textOr(label, fallback), jobs.Options{Cwd: p.Path, Keep: true, Kind: "compose"})
	if err != nil {
		return nil, api.Fail("%s", err.Error())
	}
	return api.M{"job": job}, nil
}

func init() {
	api.Route("GET", "/api/containers", func(r *api.Request) (any, error) {
		p, err := r.Project()
		if err != nil {
			return nil, err
		}
		custom := projectCustom(p)
		return api.M{"engine": compose.GetEngine(false).Public(), "stacks": stackList(p, r.Bool("stats")),
			"custom": api.M{"services": custom.services, "stop_warning": custom.stopWarning, "start_label": custom.startLabel,
				"stop_label": custom.stopLabel, "has_start": custom.start != nil, "has_stop": custom.stop != nil},
			"light_mode": config.Load().LightMode}, nil
	})

	api.Route("POST", "/api/containers/action", func(r *api.Request) (any, error) {
		p, err := r.Project()
		if err != nil {
			return nil, err
		}
		name, err := r.Need("action")
		if err != nil {
			return nil, err
		}
		action, known := stackActions[name]
		if !known && name != "custom_start" && name != "custom_stop" {
			return nil, api.Fail("Unknown action %s.", name)
		}
		service := r.Str("service")
		custom := projectCustom(p)
		if !known {
			return startCustom(p, name == "custom_start", custom)
		}
		dir, err := r.Need("dir")
		if err != nil {
			return nil, err
		}
		info, err := findStack(p, dir)
		if err != nil {
			return nil, err
		}
		if !compose.GetEngine(false).OK {
			return nil, api.Fail("%s", compose.GetEngine(true).Detail)
		}
		targets := []string{}
		if service != "" {
			targets = []string{service}
		}
		if name == "up" && service == "" && len(custom.services) > 0 && len(p.ComposeDirs()) == 1 {
			targets = custom.services
		}
		if name == "down" && service != "" {
			return nil, api.Fail("Down is for the whole stack; stop a single service instead.")
		}
		what := service
		if what == "" {
			what = info.rel
			if what == "." {
				what = "the stack"
			}
		}
		argv := compose.Argv(append(append([]string{}, action.args...), targets...)...)
		job, err := p.Jobs.Start(stackKey(info.rel, service), argv, action.verb+" "+what,
			jobs.Options{Cwd: info.dir, Keep: true, Kind: "compose"})
		if err != nil {
			return nil, api.Fail("%s", err.Error())
		}
		return api.M{"job": job}, nil
	})

	api.Route("POST", "/api/containers/logs", func(r *api.Request) (any, error) {
		p, err := r.Project()
		if err != nil {
			return nil, err
		}
		dir, err := r.Need("dir")
		if err != nil {
			return nil, err
		}
		info, err := findStack(p, dir)
		if err != nil {
			return nil, err
		}
		service, err := r.Need("service")
		if err != nil {
			return nil, err
		}
		key := "logs-" + stackKey(info.rel, service)
		if p.Jobs.Running(key) {
			return api.M{"job": p.Jobs.Get(key)}, nil
		}
		job, err := p.Jobs.Start(key, compose.Argv("logs", "--follow", "--tail", "300", "--timestamps", service),
			"Log: "+service, jobs.Options{Cwd: info.dir, Kind: "logs"})
		if err != nil {
			return nil, api.Fail("%s", err.Error())
		}
		return api.M{"job": job}, nil
	})

	api.Route("POST", "/api/containers/shell", func(r *api.Request) (any, error) {
		p, err := r.Project()
		if err != nil {
			return nil, err
		}
		dir, err := r.Need("dir")
		if err != nil {
			return nil, err
		}
		info, err := findStack(p, dir)
		if err != nil {
			return nil, err
		}
		service, err := r.Need("service")
		if err != nil {
			return nil, err
		}
		inner := "if command -v bash >/dev/null 2>&1; then exec bash; else exec sh; fi"
		if !plat.OpenTerminal(info.dir, compose.Argv("exec", service, "sh", "-c", inner), service+" shell") {
			return nil, api.Fail("No terminal program found on this computer.")
		}
		return api.M{"message": "A terminal with a shell in " + service + " opened."}, nil
	})

	// Starting the engine where the panel can do it without a password: Colima (macOS) and Podman's machine.
	api.Route("POST", "/api/containers/engine", func(r *api.Request) (any, error) {
		p, err := r.Project()
		if err != nil {
			return nil, err
		}
		var argv []string
		var title string
		switch {
		case plat.Mac && plat.Which("colima") != "":
			argv, title = []string{"colima", "start"}, "Starting Colima"
		case plat.Which("podman") != "" && !plat.Linux:
			argv, title = []string{"podman", "machine", "start"}, "Starting the Podman machine"
		case plat.Linux:
			return nil, api.Fail("Docker Engine starts with the computer (sudo systemctl enable --now docker).")
		case plat.Windows:
			return nil, api.Fail("Start Docker inside WSL (wsl -e sudo service docker start), or start Rancher Desktop.")
		default:
			return nil, api.Fail("%s", compose.InstallHint())
		}
		job, err := p.Jobs.Start("engine", argv, title, jobs.Options{Keep: true, Kind: "compose"})
		if err != nil {
			return nil, api.Fail("%s", err.Error())
		}
		compose.GetEngine(true)
		return api.M{"job": job}, nil
	})
}
