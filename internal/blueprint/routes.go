package blueprint

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/ahmedturbe/ervin-dev-tools/internal/api"
	"github.com/ahmedturbe/ervin-dev-tools/internal/jobs"
	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
)

// plan checks the form the page sent; a form error is a 400 with its message.
func plan(r *api.Request, root string) (Result, error) {
	if spec := r.Get("spec"); spec == nil || spec == "" {
		return Result{}, api.Fail("Missing spec.")
	}
	result, err := Plan(r.Get("spec"), root)
	var formError *Error
	if errors.As(err, &formError) {
		return Result{}, api.Fail("%s", formError.Message)
	}
	return result, err
}

func init() {
	// Project setup: pick the parts of a project (apps, database, Redis, mail, the phone), see the files and
	// commands, then create.
	api.Route("GET", "/api/wizard", func(r *api.Request) (any, error) {
		p, err := r.Project()
		if err != nil {
			return nil, err
		}
		engine := getEngine(false)
		return api.M{"catalog": Catalog(), "suggestion": Suggest(p.Path),
			"engine": api.M{"ok": engine.OK, "detail": engine.Detail, "compose": engine.Compose},
			"node":   which("npx") != "", "running": p.Jobs.Running("setup"), "has_compose": len(p.Facts().Compose) > 0}, nil
	})
	api.Route("POST", "/api/wizard/preview", func(r *api.Request) (any, error) {
		p, err := r.Project()
		if err != nil {
			return nil, err
		}
		result, err := plan(r, p.Path)
		if err != nil {
			return nil, err
		}
		return Public(result), nil
	})
	api.Route("POST", "/api/wizard/create", func(r *api.Request) (any, error) {
		p, err := r.Project()
		if err != nil {
			return nil, err
		}
		result, err := plan(r, p.Path)
		if err != nil {
			return nil, err
		}
		if i := slices.IndexFunc(result.Warnings, blocking); i >= 0 {
			return nil, api.Fail("%s", result.Warnings[i])
		}
		// The plan goes to the job as a file: exactly what was checked here, run step by step in the log drawer.
		// Readable by this user only: it holds the new passwords until the job has written them to infra/.env.
		data, err := json.Marshal(result)
		if err != nil {
			return nil, err
		}
		path := filepath.Join(p.Jobs.Folder(), fmt.Sprintf("setup-%d.json", time.Now().Unix()))
		if err := os.WriteFile(path, data, 0o600); err != nil {
			return nil, err
		}
		job, err := p.Jobs.Start("setup", []string{plat.Executable(), "blueprint", "run", path},
			"Project setup: "+result.Spec.Name, jobs.Options{Cwd: p.Path, Keep: true, Kind: "setup"})
		if err != nil {
			os.Remove(path)
			return nil, api.Fail("%s", err.Error())
		}
		return api.M{"job": job}, nil
	})

	api.Command("blueprint", func(args []string) int {
		if len(args) != 2 || args[0] != "run" {
			fmt.Fprintln(os.Stderr, "usage: edt blueprint run <plan.json>")
			return 2
		}
		return RunFile(args[1])
	})
}
