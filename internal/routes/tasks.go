package routes

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/ahmedturbe/ervin-dev-tools/internal/api"
	"github.com/ahmedturbe/ervin-dev-tools/internal/config"
	"github.com/ahmedturbe/ervin-dev-tools/internal/jobs"
	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
	"github.com/ahmedturbe/ervin-dev-tools/internal/project"
	"github.com/ahmedturbe/ervin-dev-tools/internal/scripts"
)

// Scripts: package.json scripts (bun, npm, pnpm, yarn), Composer scripts, Makefile targets, Django's runserver and
// the project's own tasks from `.edt.json`, each startable with one click, its output in the log drawer and its
// local address (http://localhost:5173 …) picked from the output for an Open button.
//
// In light mode a script gets a lower priority and, on Linux, a memory cap, so `vite`, `next dev` or a test run on
// a small laptop slows down instead of freezing it.

var longRunning = regexp.MustCompile(`(?i)\b(dev|start|serve|watch|preview|storybook|server|up)\b`)

// risky are words of a script that may change or delete data: such a script asks first, so one click can't reset
// a database.
var risky = regexp.MustCompile(`(?i)down\s+(-\w*v\b|--volumes)|volume\s+(rm|prune)|system\s+prune|migrate:(fresh|reset|refresh|rollback)|db:(wipe|seed)|` +
	`\bseed(er|ers|ing)?\b|demo:refresh|\bmigrate\b|\bimport\b|:import\b|\btruncate\b|\bdrop\b|\brm\s+-\w*[rf]|prisma\s+(migrate\s+reset|db\s+push)|` +
	`\bflush(all|db)?\b|\breset\b|\bwipe\b|\bfresh\b|\bpurge\b|\bdestroy\b|\bclean\b|\bdeploy\b|\bpublish\b|\brelease\b`)

// Risk is the first words that make a script risky, "" when there are none.
func Risk(texts ...string) string {
	for _, text := range texts {
		if match := risky.FindString(text); match != "" {
			return match
		}
	}
	return ""
}

type task struct {
	Name    string
	Command any
	Recipe  string
	Dir     string
}

type taskGroup struct {
	ID, Kind, Dir, Rel, Title, Tool string
	Labels                          []string
	Tasks                           []task
}

func venvPython(folder string) string {
	for _, candidate := range []string{".venv", "venv", "env"} {
		path := filepath.Join(folder, candidate, "bin", "python")
		if plat.Windows {
			path = filepath.Join(folder, candidate, "Scripts", "python.exe")
		}
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	return ""
}

func taskGroups(p *project.Project) []taskGroup {
	facts := p.Facts()
	groups := []taskGroup{}
	for _, pkg := range facts.Node {
		if len(pkg.Scripts) == 0 {
			continue
		}
		tasks := []task{}
		for _, name := range pkg.ScriptNames {
			tasks = append(tasks, task{Name: name, Command: pkg.Scripts[name]})
		}
		groups = append(groups, taskGroup{"node:" + pkg.Rel, "node", pkg.Dir.Dir, pkg.Rel, pkg.Name, pkg.Manager, pkg.Kinds, tasks})
	}
	for _, pkg := range facts.Composer {
		if len(pkg.Scripts) == 0 {
			continue
		}
		labels := []string{}
		if pkg.Laravel {
			labels = []string{"Laravel"}
		}
		tasks := []task{}
		for _, name := range pkg.ScriptNames {
			tasks = append(tasks, task{Name: name, Command: pkg.Scripts[name]})
		}
		groups = append(groups, taskGroup{"composer:" + pkg.Rel, "composer", pkg.Dir.Dir, pkg.Rel, pkg.Name, "composer", labels, tasks})
	}
	for _, makefile := range facts.Make {
		if len(makefile.Targets) == 0 {
			continue
		}
		tasks := []task{}
		for _, target := range makefile.Targets {
			command := target.Help
			if command == "" {
				command = "make " + target.Name
			}
			tasks = append(tasks, task{Name: target.Name, Command: command, Recipe: target.Recipe})
		}
		groups = append(groups, taskGroup{"make:" + makefile.Rel, "make", makefile.Dir.Dir, makefile.Rel,
			fmt.Sprintf("%s (%s)", makefile.File, makefile.Rel), "make", []string{}, tasks})
	}
	for _, python := range facts.Python {
		if python.Kind != "django" {
			continue
		}
		groups = append(groups, taskGroup{"django:" + python.Rel, "django", python.Dir.Dir, python.Rel,
			fmt.Sprintf("Django (%s)", python.Rel), "python", []string{"Django"}, []task{
				{Name: "runserver", Command: "manage.py runserver"}, {Name: "migrate", Command: "manage.py migrate"},
				{Name: "test", Command: "manage.py test"}}})
	}
	if own, _ := p.Overrides()["tasks"].([]any); len(own) > 0 {
		tasks := []task{}
		for _, item := range own {
			entry, _ := item.(map[string]any)
			name, ok := entry["name"].(string)
			if !ok {
				name = "task"
			}
			command := entry["command"]
			if command == nil {
				command = ""
			}
			dir, _ := entry["dir"].(string)
			folder := p.Resolve(dir)
			if dir == "" || folder == "" {
				folder = p.Path
			}
			tasks = append(tasks, task{Name: name, Command: command, Dir: folder})
		}
		groups = append([]taskGroup{{"own:.", "own", p.Path, ".", p.Name() + " (.edt.json)", "", []string{}, tasks}}, groups...)
	}
	return groups
}

var unsafeKey = regexp.MustCompile(`[^A-Za-z0-9_.:-]+`)

func taskKey(groupID, name string) string {
	return "task-" + unsafeKey.ReplaceAllString(groupID+":"+name, "-")
}

func commandText(command any) string {
	if text, ok := command.(string); ok {
		return text
	}
	return pyRepr(command)
}

// pyRepr writes a list from .edt.json the way Python's str() does, so the risk check reads the same text.
func pyRepr(value any) string {
	switch v := value.(type) {
	case []any:
		out := "["
		for i, item := range v {
			if i > 0 {
				out += ", "
			}
			out += pyRepr(item)
		}
		return out + "]"
	case string:
		return "'" + v + "'"
	default:
		return fmt.Sprint(v)
	}
}

func taskRisk(t task) string { return Risk(t.Name, commandText(t.Command), t.Recipe) }

func taskArgv(group taskGroup, t task, p *project.Project) ([]string, string, error) {
	switch group.Kind {
	case "node":
		tool := plat.Which(group.Tool)
		if tool == "" && group.Tool != "npm" {
			tool = plat.Which("npm")
		}
		if tool == "" {
			return nil, "", api.Fail("%s is not installed (Setup page shows how to get it).", group.Tool)
		}
		return []string{tool, "run", t.Name}, group.Dir, nil
	case "composer":
		tool := plat.Which("composer")
		if tool == "" {
			return nil, "", api.Fail("Composer is not installed on this computer. If PHP runs in a container, use its shell on the Containers page.")
		}
		return []string{tool, "run-script", t.Name}, group.Dir, nil
	case "make":
		tool := plat.Which("make")
		if tool == "" {
			return nil, "", api.Fail("make is not installed.")
		}
		return []string{tool, t.Name}, group.Dir, nil
	case "django":
		python := venvPython(group.Dir)
		if python == "" {
			python = plat.Which("python3")
		}
		if python == "" {
			python = plat.Which("python")
		}
		return []string{python, "manage.py", t.Name}, group.Dir, nil
	case "own":
		argv, err := scripts.ArgvFor(t.Command, p.Path)
		if err != nil {
			return nil, "", api.Fail("%s", err.Error())
		}
		cwd := t.Dir
		if cwd == "" {
			cwd = p.Path
		}
		return argv, cwd, nil
	}
	return nil, "", api.Fail("Unknown kind of script.")
}

func findTask(p *project.Project, groupID, name string) (taskGroup, task, error) {
	for _, group := range taskGroups(p) {
		if group.ID != groupID {
			continue
		}
		for _, t := range group.Tasks {
			if t.Name == name {
				return group, t, nil
			}
		}
	}
	return taskGroup{}, task{}, api.Fail("That script is not in the project any more; scan the folder again.")
}

func init() {
	api.Route("GET", "/api/tasks", func(r *api.Request) (any, error) {
		p, err := r.Project()
		if err != nil {
			return nil, err
		}
		groups := []api.M{}
		for _, group := range taskGroups(p) {
			found := true
			if group.Tool != "" && group.Tool != "python" {
				found = plat.Which(group.Tool) != ""
			}
			tasks := []api.M{}
			for _, t := range group.Tasks {
				key := taskKey(group.ID, t.Name)
				job := p.Jobs.Get(key)
				running := job != nil && job.Running
				var url, exit any
				if running {
					url = job.URL
				} else if job != nil {
					exit = job.Exit
				}
				item := api.M{"name": t.Name, "command": t.Command, "key": key, "running": running, "url": url, "exit": exit,
					"long": longRunning.MatchString(t.Name), "risk": nil}
				if danger := taskRisk(t); danger != "" {
					item["risk"] = danger
				}
				if group.Kind == "make" {
					item["recipe"] = t.Recipe
				}
				if group.Kind == "own" {
					item["dir"] = t.Dir
				}
				tasks = append(tasks, item)
			}
			groups = append(groups, api.M{"id": group.ID, "kind": group.Kind, "dir": group.Dir, "rel": group.Rel,
				"title": group.Title, "tool": group.Tool, "labels": group.Labels, "tasks": tasks, "tool_found": found})
		}
		return api.M{"groups": groups, "light_mode": config.Load().LightMode}, nil
	})

	api.Route("POST", "/api/tasks/run", func(r *api.Request) (any, error) {
		p, err := r.Project()
		if err != nil {
			return nil, err
		}
		groupID, err := r.Need("group")
		if err != nil {
			return nil, err
		}
		name, err := r.Need("name")
		if err != nil {
			return nil, err
		}
		group, t, err := findTask(p, groupID, name)
		if err != nil {
			return nil, err
		}
		if danger := taskRisk(t); danger != "" && !r.Bool("confirmed") {
			return nil, api.FailStatus(409, "“%s” may change or delete data (%s); confirm it on the page first.", t.Name, danger)
		}
		argv, cwd, err := taskArgv(group, t, p)
		if err != nil {
			return nil, err
		}
		light := config.Load().LightMode
		total := int64(16000)
		if memory := plat.Memory(); memory != nil {
			total = memory.Total
		}
		// The cap leaves room for the rest of the desktop: at most a third of the memory, 3-6 GB.
		limit := max(3, min(6, total/3072))
		opts := jobs.Options{Cwd: cwd, Env: map[string]string{"FORCE_COLOR": "0", "NO_COLOR": "1", "BROWSER": "none"},
			Keep: true, LowerPriority: light, Kind: "task"}
		if light {
			opts.MemoryCap = &[2]string{fmt.Sprintf("%dG", limit), fmt.Sprintf("%dG", limit+1)}
		}
		job, err := p.Jobs.Start(taskKey(group.ID, t.Name), argv, t.Name+" · "+group.Title, opts)
		if err != nil {
			return nil, api.Fail("%s", err.Error())
		}
		return api.M{"job": job}, nil
	})

	api.Route("POST", "/api/tasks/stop", func(r *api.Request) (any, error) {
		p, err := r.Project()
		if err != nil {
			return nil, err
		}
		groupID, err := r.Need("group")
		if err != nil {
			return nil, err
		}
		name, err := r.Need("name")
		if err != nil {
			return nil, err
		}
		if !p.Jobs.Stop(taskKey(groupID, name), false) {
			return nil, api.Fail("It is not running.")
		}
		return api.M{"message": "Stopping…"}, nil
	})
}
