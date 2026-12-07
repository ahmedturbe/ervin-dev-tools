package dockerctl

import (
	"regexp"
	"strings"

	"github.com/ahmedturbe/ervin-dev-tools/internal/api"
	"github.com/ahmedturbe/ervin-dev-tools/internal/jobs"
	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
	"github.com/ahmedturbe/ervin-dev-tools/internal/project"
)

// The Docker page's routes. The checks that keep data safe are in dockerctl.go; here they become messages for the
// page. Long commands (pulls, logs, backups, starting the engine) run as jobs of the open project, so they show in
// the log drawer.

func pageError(err error) error {
	if err == nil {
		return nil
	}
	return api.Fail("%s", err.Error())
}

func needEngine() error {
	if getEngine(false).OK {
		return nil
	}
	if engine := getEngine(true); !engine.OK {
		return api.Fail("%s", strings.TrimSpace(engine.Detail+" "+installHint()))
	}
	return nil
}

// start runs a long command as a job of the project.
func start(p *project.Project, key string, argv []string, title string, opts jobs.Options) (any, error) {
	if opts.Kind == "" {
		opts.Kind = "docker"
	}
	job, err := p.Jobs.Start(key, argv, title, opts)
	if err != nil {
		return nil, api.Fail("%s", err.Error())
	}
	return job, nil
}

var unsafeSlug = regexp.MustCompile(`[^A-Za-z0-9_.-]+`)

func slug(value string) string {
	found := cut(strings.Trim(unsafeSlug.ReplaceAllString(value, "-"), "-."), 60)
	if found == "" {
		return "x"
	}
	return found
}

// handler is a route that needs the project and, unless it only reads lists, a running engine.
func handler(engine bool, work func(*api.Request, *project.Project) (any, error)) api.Handler {
	return func(r *api.Request) (any, error) {
		p, err := r.Project()
		if err != nil {
			return nil, err
		}
		if engine {
			if err := needEngine(); err != nil {
				return nil, err
			}
		}
		return work(r, p)
	}
}

func message(text string, err error) (any, error) {
	if err != nil {
		return nil, pageError(err)
	}
	return api.M{"message": text}, nil
}

func init() {
	// Engine

	api.Route("GET", "/api/docker/engine", handler(false, func(r *api.Request, _ *project.Project) (any, error) {
		return EngineStatus(r.Bool("refresh")), nil
	}))

	// Start or stop the engine: Colima and Podman's machine as jobs; Docker Engine on Linux and Docker in WSL in a
	// terminal window, where the user types the sudo password (the panel never runs sudo).
	api.Route("POST", "/api/docker/engine", handler(false, func(r *api.Request, p *project.Project) (any, error) {
		action, err := r.Need("action")
		if err != nil {
			return nil, err
		}
		kind, _ := EngineStatus(true)["control"].(api.M)["kind"].(string)
		plan, err := EnginePlan(action, kind, r.Get("cpu"), r.Get("memory"), r.Get("disk"))
		if err != nil {
			return nil, pageError(err)
		}
		Forget()
		if plan.Terminal {
			if !plat.OpenTerminal(plat.Home, plan.Argv, plan.Title) {
				return nil, api.Fail("No terminal program found. Run this in a terminal: %s", strings.Join(plan.Argv, " "))
			}
			return api.M{"message": "A terminal opened: type your password there. The page sees the engine a few seconds after it starts."}, nil
		}
		job, err := start(p, "engine", plan.Argv, plan.Title, jobs.Options{Keep: true, Kind: "compose"})
		if err != nil {
			return nil, err
		}
		return api.M{"job": job}, nil
	}))

	// Containers

	api.Route("GET", "/api/docker/containers", handler(false, func(r *api.Request, _ *project.Project) (any, error) {
		if !getEngine(false).OK {
			return api.M{"groups": []Group{}, "count": 0, "running": 0, "error": ""}, nil
		}
		rows, listErr := Containers(r.Bool("fresh"))
		running := 0
		for _, row := range rows {
			if row.State == "running" {
				running++
			}
		}
		return api.M{"groups": GroupByProject(rows), "count": len(rows), "running": running, "error": listErr}, nil
	}))

	api.Route("POST", "/api/docker/container", handler(true, func(r *api.Request, _ *project.Project) (any, error) {
		action, err := r.Need("action")
		if err != nil {
			return nil, err
		}
		id, err := r.Need("id")
		if err != nil {
			return nil, err
		}
		if action == "remove" {
			return message(RemoveContainer(id))
		}
		return message(ContainerAction(id, action))
	}))

	api.Route("GET", "/api/docker/container/inspect", handler(true, func(r *api.Request, _ *project.Project) (any, error) {
		id, err := r.Need("id")
		if err != nil {
			return nil, err
		}
		found, err := InspectContainer(id)
		return found, pageError(err)
	}))

	api.Route("POST", "/api/docker/container/logs", handler(true, func(r *api.Request, p *project.Project) (any, error) {
		id, err := r.Need("id")
		if err != nil {
			return nil, err
		}
		row, err := FindContainer(id)
		if err != nil {
			return nil, pageError(err)
		}
		key := "docker-logs-" + slug(row.Name)
		if p.Jobs.Running(key) {
			return api.M{"job": p.Jobs.Get(key)}, nil
		}
		job, err := start(p, key, LogsArgv(row), "Log: "+row.Name, jobs.Options{Kind: "logs"})
		if err != nil {
			return nil, err
		}
		return api.M{"job": job}, nil
	}))

	api.Route("POST", "/api/docker/container/shell", handler(true, func(r *api.Request, _ *project.Project) (any, error) {
		id, err := r.Need("id")
		if err != nil {
			return nil, err
		}
		row, err := FindContainer(id)
		if err != nil {
			return nil, pageError(err)
		}
		if row.State != "running" {
			return nil, api.Fail("%s is not running. Start it first.", row.Name)
		}
		if !plat.OpenTerminal(plat.Home, ShellArgv(row), row.Name+" shell") {
			return nil, api.Fail("No terminal program found on this computer.")
		}
		return api.M{"message": "A terminal with a shell in " + row.Name + " opened."}, nil
	}))

	// Images

	api.Route("GET", "/api/docker/images", handler(false, func(r *api.Request, _ *project.Project) (any, error) {
		if !getEngine(false).OK {
			return api.M{"images": []Image{}, "error": ""}, nil
		}
		rows, listErr := Images(r.Bool("fresh"))
		return api.M{"images": rows, "error": listErr}, nil
	}))

	api.Route("GET", "/api/docker/images/dangling", handler(true, func(r *api.Request, _ *project.Project) (any, error) {
		found, err := Dangling()
		return found, pageError(err)
	}))

	api.Route("POST", "/api/docker/images/prune", handler(true, func(r *api.Request, _ *project.Project) (any, error) {
		return message(PruneDangling())
	}))

	api.Route("POST", "/api/docker/image/pull", handler(true, func(r *api.Request, p *project.Project) (any, error) {
		name, err := r.Need("name")
		if err != nil {
			return nil, err
		}
		name = strings.TrimSpace(name)
		argv, err := PullArgv(name)
		if err != nil {
			return nil, pageError(err)
		}
		Forget("images")
		job, err := start(p, "docker-pull-"+slug(name), argv, "Pull "+name, jobs.Options{Keep: true})
		if err != nil {
			return nil, err
		}
		return api.M{"job": job}, nil
	}))

	api.Route("POST", "/api/docker/image/remove", handler(true, func(r *api.Request, _ *project.Project) (any, error) {
		id, err := r.Need("id")
		if err != nil {
			return nil, err
		}
		return message(RemoveImage(id, r.Str("name")))
	}))

	// Volumes

	api.Route("GET", "/api/docker/volumes", handler(false, func(r *api.Request, _ *project.Project) (any, error) {
		if !getEngine(false).OK {
			return api.M{"volumes": []Volume{}, "error": "", "backup_folder": DefaultBackupFolder()}, nil
		}
		rows, listErr := Volumes(r.Bool("fresh"))
		return api.M{"volumes": rows, "error": listErr, "backup_folder": DefaultBackupFolder()}, nil
	}))

	api.Route("POST", "/api/docker/volume/remove", handler(true, func(r *api.Request, _ *project.Project) (any, error) {
		name, err := r.Need("name")
		if err != nil {
			return nil, err
		}
		return message(RemoveVolume(name, r.Str("confirm")))
	}))

	api.Route("POST", "/api/docker/volume/backup", handler(true, func(r *api.Request, p *project.Project) (any, error) {
		name, err := r.Need("name")
		if err != nil {
			return nil, err
		}
		plan, err := Backup(name, r.Str("folder"))
		if err != nil {
			return nil, pageError(err)
		}
		job, err := start(p, "docker-backup-"+slug(name), plan.Argv, "Back up "+name, jobs.Options{Cwd: plan.Folder, Keep: true})
		if err != nil {
			return nil, err
		}
		return api.M{"job": job, "message": "Backing up " + name + " to " + plan.File, "file": plan.File}, nil
	}))

	api.Route("GET", "/api/docker/backups", handler(false, func(r *api.Request, _ *project.Project) (any, error) {
		return Backups(r.Str("folder")), nil
	}))

	api.Route("POST", "/api/docker/volume/restore", handler(true, func(r *api.Request, p *project.Project) (any, error) {
		file, err := r.Need("file")
		if err != nil {
			return nil, err
		}
		name, err := r.Need("name")
		if err != nil {
			return nil, err
		}
		plan, err := Restore(file, name)
		if err != nil {
			return nil, pageError(err)
		}
		Forget()
		job, err := start(p, "docker-restore-"+slug(plan.Volume), plan.Argv, "Restore into "+plan.Volume,
			jobs.Options{Cwd: plan.Folder, Keep: true})
		if err != nil {
			return nil, err
		}
		return api.M{"job": job, "message": "Restoring into the new volume " + plan.Volume}, nil
	}))

	// Networks

	api.Route("GET", "/api/docker/networks", handler(false, func(r *api.Request, _ *project.Project) (any, error) {
		if !getEngine(false).OK {
			return api.M{"networks": []Network{}, "error": ""}, nil
		}
		rows, listErr := Networks(r.Bool("fresh"))
		return api.M{"networks": rows, "error": listErr}, nil
	}))

	api.Route("POST", "/api/docker/network/remove", handler(true, func(r *api.Request, _ *project.Project) (any, error) {
		name, err := r.Need("name")
		if err != nil {
			return nil, err
		}
		return message(RemoveNetwork(name))
	}))
}
