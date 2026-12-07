package routes

import (
	"github.com/ahmedturbe/ervin-dev-tools/internal/api"
	"github.com/ahmedturbe/ervin-dev-tools/internal/jobs"
)

// PublicJob is a job for the page.
func PublicJob(job jobs.Job) api.M {
	var ended any
	if job.Ended != 0 {
		ended = job.Ended
	}
	return api.M{"key": job.Key, "title": job.Title, "running": job.Running, "exit": job.Exit, "url": job.URL,
		"started": job.Started, "ended": ended, "kind": job.Kind, "keep": job.Keep, "capped": job.Capped, "cwd": job.Cwd}
}

func init() {
	api.Route("GET", "/api/jobs", func(r *api.Request) (any, error) {
		p, err := r.Project()
		if err != nil {
			return nil, err
		}
		list := []api.M{}
		for _, job := range p.Jobs.List() {
			list = append(list, PublicJob(job))
		}
		return api.M{"jobs": list}, nil
	})

	api.Route("GET", "/api/jobs/log", func(r *api.Request) (any, error) {
		p, err := r.Project()
		if err != nil {
			return nil, err
		}
		key, err := r.Need("key")
		if err != nil {
			return nil, err
		}
		return p.Jobs.ReadLog(key, int64(r.Int("offset", 0))), nil
	})

	api.Route("POST", "/api/jobs/stop", func(r *api.Request) (any, error) {
		p, err := r.Project()
		if err != nil {
			return nil, err
		}
		key, err := r.Need("key")
		if err != nil {
			return nil, err
		}
		if !p.Jobs.Stop(key, false) {
			return nil, api.Fail("That job is not running.")
		}
		return api.M{"message": "Stopping…"}, nil
	})

	api.Route("POST", "/api/jobs/forget", func(r *api.Request) (any, error) {
		p, err := r.Project()
		if err != nil {
			return nil, err
		}
		key, err := r.Need("key")
		if err != nil {
			return nil, err
		}
		p.Jobs.Forget(key)
		return api.M{}, nil
	})
}
