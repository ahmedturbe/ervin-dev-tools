package routes

import (
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/ahmedturbe/ervin-dev-tools/internal/api"
	"github.com/ahmedturbe/ervin-dev-tools/internal/compose"
)

var webTargets = map[int]bool{80: true, 443: true, 3000: true, 3001: true, 4200: true, 5000: true, 5173: true, 8000: true,
	8025: true, 8080: true, 8888: true, 9000: true, 15672: true}

var databases = map[string]bool{"postgres": true, "mysql": true, "redis": true, "mongo": true, "sqlserver": true}

// Number is a JSON number as an int (0 when it is something else).
func Number(value any) int {
	switch v := value.(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return 0
}

// Names is a JSON list of texts.
func Names(value any) []string {
	list, _ := value.([]any)
	out := []string{}
	for _, item := range list {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func init() {
	api.Route("GET", "/api/overview", func(r *api.Request) (any, error) {
		p, err := r.Project()
		if err != nil {
			return nil, err
		}
		engine := compose.GetEngine(false)
		stacks, links := []api.M{}, []api.M{}
		chosen := Names(p.Section("containers")["services"])
		for _, dir := range p.ComposeDirs() {
			data, configError := compose.Config(dir)
			var services []compose.Service
			for _, s := range compose.Services(data) {
				// A project that names its services (e.g. 7 of 9, without the tools) counts only those.
				if len(s.Profiles) == 0 && (len(chosen) == 0 || slices.Contains(chosen, s.Name)) {
					services = append(services, s)
				}
			}
			var states map[string]compose.State
			if engine.OK {
				states, _ = compose.Ps(dir)
			}
			running, unhealthy := []string{}, []string{}
			for name, s := range states {
				if s.State == "running" && (len(chosen) == 0 || slices.Contains(chosen, name)) {
					running = append(running, name)
				}
				if s.Health == "unhealthy" {
					unhealthy = append(unhealthy, name)
				}
			}
			sort.Strings(running)
			sort.Strings(unhealthy)
			rel, _ := filepath.Rel(p.Path, dir)
			stacks = append(stacks, api.M{"dir": dir, "rel": filepath.ToSlash(rel), "error": configError,
				"total": len(services), "running": running, "unhealthy": unhealthy})
			for _, service := range services {
				if !slices.Contains(running, service.Name) || databases[service.KindName()] {
					continue
				}
				for _, port := range service.Ports {
					target := Number(port.Target)
					if port.Protocol == "tcp" && (webTargets[target] || service.KindName() == "mail") && target != 1025 && target != 6001 {
						links = append(links, api.M{"label": fmt.Sprintf("%s · localhost:%d", service.Name, port.Published),
							"url": fmt.Sprintf("http://localhost:%d", port.Published), "auto": true})
					}
				}
			}
		}
		runningJobs := []api.M{}
		for _, job := range p.Jobs.List() {
			if job.Running && job.URL != nil {
				address := *job.URL
				if i := strings.LastIndex(address, "//"); i >= 0 {
					address = address[i+2:]
				}
				links = append(links, api.M{"label": job.Title + " · " + address, "url": *job.URL, "auto": true})
			}
			if job.Running {
				runningJobs = append(runningJobs, api.M{"key": job.Key, "title": job.Title, "url": job.URL})
			}
		}
		own := []api.M{}
		list, _ := p.Overrides()["links"].([]any)
		for _, item := range list {
			link, _ := item.(map[string]any)
			address, _ := link["url"].(string)
			if address == "" {
				continue
			}
			label, _ := link["label"].(string)
			if label == "" {
				label = address
			}
			own = append(own, api.M{"label": label, "url": address, "auto": false})
		}
		seen, unique := map[string]bool{}, []api.M{}
		for _, link := range append(own, links...) {
			if address := link["url"].(string); !seen[address] {
				seen[address] = true
				unique = append(unique, link)
			}
		}
		return api.M{"stacks": stacks, "links": unique, "engine": engine.Public(), "running_jobs": runningJobs}, nil
	})
}
