package db

import (
	"errors"
	"strings"
	"sync"

	"github.com/ahmedturbe/ervin-dev-tools/internal/api"
	"github.com/ahmedturbe/ervin-dev-tools/internal/project"
)

// The Database page's routes. A source is named by an opaque id; its address and password stay in the server and
// are found again from the project, so the page never sees a password.

var (
	sourcesLock sync.Mutex
	sources     = map[string]map[string]*Source{}
	order       = map[string][]string{}
)

func projectSources(p *project.Project, fresh bool) ([]*Source, []string) {
	sourcesLock.Lock()
	cached, ok := sources[p.ID]
	ids := order[p.ID]
	sourcesLock.Unlock()
	if ok && !fresh {
		found := []*Source{}
		for _, id := range ids {
			found = append(found, cached[id])
		}
		return found, []string{}
	}
	found, problems := BuildSources(p.Path, p.ComposeDirs(), p.Facts())
	byID := map[string]*Source{}
	ids = []string{}
	sourcesLock.Lock()
	// Keep what a source learned (which client name its container has, --json support) across reloads.
	old := sources[p.ID]
	for _, s := range found {
		if previous, ok := old[s.ID]; ok && s.Via == "compose" {
			previous.mu.Lock()
			s.client, s.noHex, s.noRedisJSON = previous.client, previous.noHex, previous.noRedisJSON
			previous.mu.Unlock()
		}
		byID[s.ID] = s
		ids = append(ids, s.ID)
	}
	sources[p.ID], order[p.ID] = byID, ids
	sourcesLock.Unlock()
	return found, problems
}

func findSource(r *api.Request) (*Source, error) {
	p, err := r.Project()
	if err != nil {
		return nil, err
	}
	id, err := r.Need("source")
	if err != nil {
		return nil, err
	}
	var found *Source
	for _, fresh := range []bool{false, true} {
		list, _ := projectSources(p, fresh)
		for _, s := range list {
			if s.ID == id {
				found = s
			}
		}
		if found != nil {
			break
		}
	}
	if found == nil {
		return nil, api.FailStatus(404, "That database is no longer in this project: reload the list.")
	}
	if !found.Supported {
		return nil, api.Fail("%s", orDefault(found.Hint, "Not supported yet."))
	}
	return found, nil
}

func pageError(err error) error {
	var pageErr *Error
	if errors.As(err, &pageErr) {
		return api.Fail("%s", pageErr.Error())
	}
	return err
}

// source is a route that needs a source; the database defaults to the source's own.
func source(work func(*api.Request, *Source, string) (any, error)) api.Handler {
	return func(r *api.Request) (any, error) {
		s, err := findSource(r)
		if err != nil {
			return nil, err
		}
		found, err := work(r, s, orDefault(r.Str("db"), s.Database))
		if err != nil {
			return nil, pageError(err)
		}
		return found, nil
	}
}

func init() {
	api.Route("GET", "/api/db/sources", func(r *api.Request) (any, error) {
		p, err := r.Project()
		if err != nil {
			return nil, err
		}
		found, problems := projectSources(p, true)
		running := RunningStates(found)
		list := []map[string]any{}
		for _, s := range found {
			list = append(list, s.Public(running[s.ID]))
		}
		return api.M{"sources": list, "errors": problems}, nil
	})

	api.Route("GET", "/api/db/databases", source(func(_ *api.Request, s *Source, _ string) (any, error) {
		return Databases(s)
	}))

	api.Route("GET", "/api/db/tables", source(func(r *api.Request, s *Source, database string) (any, error) {
		return Tables(s, database, r.Str("pattern"))
	}))

	api.Route("GET", "/api/db/structure", source(func(r *api.Request, s *Source, database string) (any, error) {
		table, err := r.Need("table")
		if err != nil {
			return nil, err
		}
		return Structure(s, database, r.Str("schema"), table)
	}))

	api.Route("GET", "/api/db/rows", source(func(r *api.Request, s *Source, database string) (any, error) {
		table, err := r.Need("table")
		if err != nil {
			return nil, err
		}
		descending := false
		switch strings.ToLower(r.Str("desc")) {
		case "1", "true", "yes":
			descending = true
		}
		return Rows(s, database, r.Str("schema"), table, r.Str("where"), r.Str("order"), descending, r.Int("limit", 100), r.Int("offset", 0))
	}))

	api.Route("GET", "/api/db/count", source(func(r *api.Request, s *Source, database string) (any, error) {
		if s.Engine == "redis" {
			return nil, fail("Redis keys have their length under Structure.")
		}
		table, err := r.Need("table")
		if err != nil {
			return nil, err
		}
		n, err := Count(s, database, r.Str("schema"), table, r.Str("where"))
		if err != nil {
			return nil, err
		}
		var count any
		if n != nil {
			count = *n
		}
		return api.M{"count": count}, nil
	}))

	api.Route("POST", "/api/db/query", source(func(r *api.Request, s *Source, database string) (any, error) {
		return Query(s, database, r.Str("sql"))
	}))
}
