// Package db is a project's databases, read only: Postgres, MySQL / MariaDB, Redis and SQLite.
//
// Where the databases come from:
//   - Compose services whose image is a database. They are reached with `docker compose exec <service> psql|mysql|
//     redis-cli`, the client inside the database's own container, so nothing has to be installed on the laptop and
//     the password from the Compose file (or its .env) just works.
//   - .env files (Laravel's DB_*, DATABASE_URL, REDIS_HOST…). A connection that points at a Compose service (by its
//     name, or by localhost and a port the service publishes) is the same database and is shown once; any other one
//     is reached directly by the app (Go drivers), so no client has to be installed either.
//   - SQLite files, read by the app itself.
//
// Nothing here ever changes data. Postgres runs every statement in a read-only transaction with a statement
// timeout, MySQL sets its session read only with a time limit, SQLite opens the file read only, Redis accepts only
// reading commands, and the SQL box refuses anything that isn't a reading statement before it is sent. Answers are
// read as they arrive and cut off after a row limit, so a `SELECT *` on a big table can't flood the panel.
package db

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/ahmedturbe/ervin-dev-tools/internal/compose"
	"github.com/ahmedturbe/ervin-dev-tools/internal/detect"
)

const (
	statementTimeout = 15 // seconds
	// RowLimit is how many rows of one answer the SQL box shows.
	RowLimit = 1_000
)

var (
	localHosts   = []string{"localhost", "127.0.0.1", "::1", "0.0.0.0", "host.docker.internal", ""}
	defaultPorts = map[string]int{"postgres": 5432, "mysql": 3306, "redis": 6379}
	engineTitles = map[string]string{"postgres": "PostgreSQL", "mysql": "MySQL", "redis": "Redis", "sqlite": "SQLite",
		"mongo": "MongoDB", "sqlserver": "SQL Server"}
)

// What the package calls; the tests swap these.
var (
	composeConfig = compose.Config
	composePs     = compose.Ps
)

// Error is a message for the page, written for the user.
type Error struct{ text string }

func (e *Error) Error() string { return e.text }

func fail(format string, args ...any) error { return &Error{fmt.Sprintf(format, args...)} }

// Source is one database server or file. Public is what the page gets: never the password.
type Source struct {
	ID, Engine, Via, Label               string
	ComposeDir, ComposeRel, Service      string
	ContainerName, Image                 string
	Ports                                []int // published host ports
	User, Password, Database, Host, Path string
	Port                                 int // 0: the engine's default
	Notes, AlsoDatabases                 []string
	Supported                            bool
	Hint, Variant                        string

	// What a source learns about its container's client, kept across reloads.
	mu          sync.Mutex
	client      string // the name of the mysql client inside the container that worked
	noHex       bool   // the client has no --binary-as-hex
	noRedisJSON bool   // redis-cli older than 7 (no --json)
}

func pyPart(value string, set bool) string {
	if !set {
		return "None"
	}
	return value
}

func newSource(engine, via string, s *Source) *Source {
	s.Engine, s.Via = engine, via
	if s.Variant == "" {
		s.Variant = engine
		if strings.Contains(strings.ToLower(s.Image), "mariadb") {
			s.Variant = "mariadb"
		}
	}
	port := ""
	if s.Port != 0 {
		port = strconv.Itoa(s.Port)
	}
	// The same id as the Python version made, so a page left open keeps its place.
	key := strings.Join([]string{engine, via, pyPart(s.ComposeDir, s.ComposeDir != ""), pyPart(s.Service, s.Service != ""),
		s.Host, pyPart(port, port != ""), s.User, s.Database, pyPart(s.Path, s.Path != "")}, "|")
	sum := sha1.Sum([]byte(key))
	s.ID = hex.EncodeToString(sum[:])[:12]
	if s.Notes == nil {
		s.Notes = []string{}
	}
	s.AlsoDatabases = []string{}
	return s
}

func (s *Source) port() int {
	if s.Port != 0 {
		return s.Port
	}
	return defaultPorts[s.Engine]
}

func title(engine string) string {
	if found, ok := engineTitles[engine]; ok {
		return found
	}
	return engine
}

// Public is the source for the page.
func (s *Source) Public(running *bool) map[string]any {
	var where any
	switch s.Via {
	case "compose":
		folder := s.ComposeRel
		if folder == "" || folder == "." {
			folder = filepath.Base(s.ComposeDir)
		}
		where = fmt.Sprintf("%s in %s (Docker Compose)", s.Service, folder)
	case "host":
		where = fmt.Sprintf("%s:%d (direct connection)", s.Host, s.port())
	default:
		where = s.Path
	}
	databases := append([]string{}, s.AlsoDatabases...)
	if s.Database != "" {
		databases = []string{s.Database}
		for _, name := range s.AlsoDatabases {
			if name != s.Database {
				databases = append(databases, name)
			}
		}
	}
	var service, composeDir any
	if s.Service != "" {
		service = s.Service
	}
	if s.ComposeDir != "" {
		composeDir = s.ComposeDir
	}
	var state any
	if running != nil {
		state = *running
	}
	return map[string]any{"id": s.ID, "engine": s.Engine, "engine_title": title(s.Engine), "via": s.Via, "label": s.Label,
		"where": where, "user": s.User, "database": s.Database, "databases": databases, "service": service,
		"compose_dir": composeDir, "notes": s.Notes, "supported": s.Supported, "hint": s.Hint, "running": state,
		"variant": s.Variant}
}

func firstOf(environment map[string]string, fallback string, names ...string) string {
	for _, name := range names {
		if value := environment[name]; value != "" {
			return value
		}
	}
	return fallback
}

func commandText(service any) string {
	object, _ := service.(map[string]any)
	switch command := object["command"].(type) {
	case []any:
		parts := make([]string, len(command))
		for i, part := range command {
			parts[i] = fmt.Sprint(part)
		}
		return strings.Join(parts, " ")
	case string:
		return command
	case nil:
		return ""
	default:
		return fmt.Sprint(command)
	}
}

var requirePass = regexp.MustCompile(`--requirepass[ =]("[^"]*"|'[^']*'|\S+)`)

func relative(base, path string) string {
	rel, err := filepath.Rel(base, path)
	if err != nil {
		return path
	}
	return filepath.ToSlash(rel)
}

func composeSources(root string, dirs []string) ([]*Source, []string) {
	sources, errors := []*Source{}, []string{}
	for _, dir := range dirs {
		data, problem := composeConfig(dir)
		rel := relative(root, dir)
		if problem != "" {
			first, _, _ := strings.Cut(problem, "\n")
			errors = append(errors, fmt.Sprintf("%s: %s", filepath.FromSlash(rel), cutRunes(first, 300)))
			continue
		}
		raw, _ := data["services"].(map[string]any)
		for _, service := range compose.Services(data) {
			kind := service.KindName()
			if !slices.Contains([]string{"postgres", "mysql", "redis", "mongo", "sqlserver"}, kind) {
				continue
			}
			env := service.Environment
			ports := []int{}
			for _, port := range service.Ports {
				ports = append(ports, port.Published)
			}
			place := rel
			if rel == "." {
				place = filepath.Base(dir)
			}
			container := ""
			if service.ContainerName != nil {
				container = *service.ContainerName
			}
			common := func() *Source {
				return &Source{ComposeDir: dir, ComposeRel: rel, Service: service.Name, Image: service.Image,
					ContainerName: container, Ports: ports, Label: service.Name + " · " + place}
			}
			switch kind {
			case "postgres":
				s := common()
				s.User = firstOf(env, "postgres", "POSTGRES_USER", "POSTGRESQL_USERNAME")
				s.Password = firstOf(env, "", "POSTGRES_PASSWORD", "POSTGRESQL_PASSWORD")
				s.Database = firstOf(env, s.User, "POSTGRES_DB", "POSTGRESQL_DATABASE")
				s.Supported = true
				sources = append(sources, newSource("postgres", "compose", s))
			case "mysql":
				s := common()
				rootPassword := firstOf(env, "", "MYSQL_ROOT_PASSWORD", "MARIADB_ROOT_PASSWORD")
				emptyRoot := slices.Contains([]string{"1", "yes", "true"},
					strings.ToLower(firstOf(env, "", "MYSQL_ALLOW_EMPTY_PASSWORD", "MARIADB_ALLOW_EMPTY_ROOT_PASSWORD")))
				appUser := firstOf(env, "", "MYSQL_USER", "MARIADB_USER")
				// Root sees every database; the app's own user when root's password isn't known.
				if rootPassword != "" || emptyRoot || appUser == "" {
					s.User, s.Password = "root", rootPassword
				} else {
					s.User, s.Password = appUser, firstOf(env, "", "MYSQL_PASSWORD", "MARIADB_PASSWORD")
				}
				s.Database = firstOf(env, "", "MYSQL_DATABASE", "MARIADB_DATABASE")
				s.Supported = true
				sources = append(sources, newSource("mysql", "compose", s))
			case "redis":
				s := common()
				if match := requirePass.FindStringSubmatch(commandText(raw[service.Name])); match != nil {
					s.Password = strings.Trim(match[1], `"'`)
				} else {
					s.Password = env["REDIS_PASSWORD"]
				}
				s.Database, s.Supported = "0", true
				sources = append(sources, newSource("redis", "compose", s))
			default:
				s := common()
				s.Hint = title(kind) + " is not supported yet: open it with its own tool."
				sources = append(sources, newSource(kind, "compose", s))
			}
		}
	}
	return sources, errors
}

// BuildSources is every database of a project, each once.
func BuildSources(root string, composeDirs []string, facts detect.Facts) ([]*Source, []string) {
	sources, errors := composeSources(root, composeDirs)
	fromCompose := append([]*Source{}, sources...)
	seen := map[string]bool{}
	for _, env := range facts.EnvDBs {
		engine := env.Engine
		if engine == "sqlite" || engine == "" {
			continue
		}
		rel := env.Rel
		if rel == "" {
			rel = ".env"
		}
		note := strings.ReplaceAll(fmt.Sprintf("%s (%s)", rel, env.From), " ()", "")
		host := strings.ToLower(env.Host)
		port := 0
		if env.Port != nil {
			port = *env.Port
		}
		wanted := port
		if wanted == 0 {
			wanted = defaultPorts[engine]
		}
		var target *Source
		for _, source := range fromCompose {
			if source.Engine != engine {
				continue
			}
			if host != "" && (host == strings.ToLower(source.Service) || host == strings.ToLower(source.ContainerName)) {
				target = source
			} else if slices.Contains(localHosts, host) && slices.Contains(source.Ports, wanted) {
				target = source
			}
			if target != nil {
				break
			}
		}
		if target != nil {
			if !slices.Contains(target.Notes, note) {
				target.Notes = append(target.Notes, note)
			}
			if env.Database != "" && env.Database != target.Database && !slices.Contains(target.AlsoDatabases, env.Database) {
				target.AlsoDatabases = append(target.AlsoDatabases, env.Database)
			}
			continue
		}
		key := strings.Join([]string{engine, host, strconv.Itoa(port), env.User, env.Database}, "\x00")
		if seen[key] {
			continue
		}
		seen[key] = true
		label := env.Host + ":"
		if wanted != 0 {
			label += strconv.Itoa(wanted)
		}
		if env.Database != "" && engine != "redis" {
			label += "/" + env.Database
		}
		s := &Source{Host: env.Host, Port: port, User: env.User, Password: env.Password, Database: env.Database,
			Label: label + " · " + rel, Notes: []string{note}}
		if s.Host == "" {
			s.Host = "127.0.0.1"
		}
		if s.Database == "" && engine == "redis" {
			s.Database = "0"
		}
		if slices.Contains([]string{"postgres", "mysql", "redis"}, engine) {
			s.Supported = true
		} else {
			s.Hint = title(engine) + " is not supported yet."
		}
		sources = append(sources, newSource(engine, "host", s))
	}
	for _, item := range facts.SQLite {
		label := item.Rel
		if label == "" {
			label = filepath.Base(item.Path)
		}
		sources = append(sources, newSource("sqlite", "file", &Source{Path: item.Path, Database: "main", Label: label, Supported: true}))
	}
	// SQL databases first (what people open most), Redis after them, what can't be opened last.
	rank := map[string]int{"postgres": 0, "mysql": 1, "sqlite": 2, "redis": 3}
	slices.SortStableFunc(sources, func(a, b *Source) int {
		key := func(s *Source) string {
			r, ok := rank[s.Engine]
			if !ok {
				r = 9
			}
			flags := fmt.Sprintf("%t|%d|%t|", !s.Supported, r, s.Via != "compose")
			return flags
		}
		if c := strings.Compare(key(a), key(b)); c != 0 {
			return c
		}
		return strings.Compare(a.Label, b.Label)
	})
	return sources, errors
}

// RunningStates says for each Compose source whether its container runs (nil: the engine doesn't answer); files and
// hosts are left out.
func RunningStates(sources []*Source) map[string]*bool {
	byDir := map[string]map[string]compose.State{}
	asked := map[string]bool{}
	found := map[string]*bool{}
	for _, source := range sources {
		if source.Via != "compose" {
			continue
		}
		if !asked[source.ComposeDir] {
			byDir[source.ComposeDir], _ = composePs(source.ComposeDir)
			asked[source.ComposeDir] = true
		}
		states := byDir[source.ComposeDir]
		if states == nil {
			found[source.ID] = nil
			continue
		}
		running := states[source.Service].State == "running"
		found[source.ID] = &running
	}
	return found
}
