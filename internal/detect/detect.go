// Package detect looks through a project folder and says what is in it: Docker Compose stacks, Node / PHP /
// Python packages and their scripts, Makefiles, git repos, mobile apps (Expo, React Native, Flutter, native Android
// and iOS), databases in .env files and SQLite files. Nothing is run and nothing is written; it only reads files, a
// few levels deep, skipping dependency and build folders, so even a big monorepo is scanned in well under a second.
package detect

import (
	"bytes"
	"encoding/json"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var (
	ComposeNames = []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"}
	Skip         = map[string]bool{}
	lockfiles    = [][2]string{{"bun.lock", "bun"}, {"bun.lockb", "bun"}, {"pnpm-lock.yaml", "pnpm"}, {"yarn.lock", "yarn"}, {"package-lock.json", "npm"}}
	webKinds     = [][2]string{{"next", "Next.js"}, {"nuxt", "Nuxt"}, {"vite", "Vite"}, {"@sveltejs/kit", "SvelteKit"},
		{"@angular/core", "Angular"}, {"@remix-run/react", "Remix"}, {"astro", "Astro"}, {"gatsby", "Gatsby"},
		{"electron", "Electron"}, {"express", "Express"}, {"@nestjs/core", "NestJS"}, {"fastify", "Fastify"},
		{"hono", "Hono"}, {"react-scripts", "Create React App"}, {"vue", "Vue"}, {"react", "React"}, {"svelte", "Svelte"}}
	sqliteNames = []string{".sqlite", ".sqlite3", ".db", ".db3"}
	envNames    = []string{".env", ".env.local", ".env.development", ".env.development.local"}
	DBEngines   = map[string]string{"pgsql": "postgres", "postgres": "postgres", "postgresql": "postgres", "mysql": "mysql",
		"mariadb": "mysql", "sqlite": "sqlite", "sqlite3": "sqlite", "file": "sqlite", "redis": "redis", "rediss": "redis",
		"mongodb": "mongo", "mongodb+srv": "mongo", "sqlsrv": "sqlserver"}
)

func init() {
	for _, name := range strings.Fields(`node_modules vendor dist build out target coverage tmp temp logs storage Pods
		DerivedData __pycache__ venv env site-packages bower_components jspm_packages`) {
		Skip[name] = true
	}
}

type Dir struct {
	Dir string `json:"dir"`
	Rel string `json:"rel"`
}

type Compose struct {
	Dir
	Files []string `json:"files"`
}

type Node struct {
	Dir
	Name        string         `json:"name"`
	Manager     string         `json:"manager"`
	Scripts     map[string]any `json:"scripts"`
	ScriptNames []string       `json:"-"` // the scripts in the file's order (Go maps forget it)
	Kinds       []string       `json:"kinds"`
	Workspaces  bool           `json:"workspaces"`
}

type Composer struct {
	Dir
	Name        string            `json:"name"`
	Scripts     map[string]string `json:"scripts"`
	ScriptNames []string          `json:"-"` // the scripts in the file's order
	Laravel     bool              `json:"laravel"`
}

type Target struct {
	Name   string `json:"name"`
	Help   string `json:"help"`
	Recipe string `json:"recipe"`
}

type Make struct {
	Dir
	File    string   `json:"file"`
	Targets []Target `json:"targets"`
}

type Python struct {
	Dir
	Kind string `json:"kind"`
}

type Mobile struct {
	Dir
	Framework  string  `json:"framework"`
	Name       string  `json:"name"`
	AndroidID  string  `json:"android_id"`
	IOSBundle  string  `json:"ios_bundle"`
	AndroidDir *string `json:"android_dir"`
	IOSDir     *string `json:"ios_dir"`
	MetroPort  int     `json:"metro_port,omitempty"`
}

// DB is a database connection found in a .env file (or a URL).
type DB struct {
	Engine   string `json:"engine"`
	Host     string `json:"host,omitempty"`
	Port     *int   `json:"port,omitempty"`
	User     string `json:"user,omitempty"`
	Password string `json:"password,omitempty"`
	Database string `json:"database,omitempty"`
	Path     string `json:"path,omitempty"`
	From     string `json:"from,omitempty"`
	File     string `json:"file,omitempty"`
	Rel      string `json:"rel,omitempty"`
	Dir      string `json:"dir,omitempty"`
}

type SQLiteFile struct {
	Path string `json:"path"`
	Rel  string `json:"rel"`
	Size int64  `json:"size"`
}

type Facts struct {
	Root      string       `json:"root"`
	Truncated bool         `json:"truncated"`
	Compose   []Compose    `json:"compose"`
	Node      []Node       `json:"node"`
	Composer  []Composer   `json:"composer"`
	Make      []Make       `json:"make"`
	Python    []Python     `json:"python"`
	Git       []Dir        `json:"git"`
	Mobile    []Mobile     `json:"mobile"`
	EnvDBs    []DB         `json:"env_dbs"`
	SQLite    []SQLiteFile `json:"sqlite"`
}

// ReadJSON is a JSON object from a file; empty when it is missing or not an object.
func ReadJSON(path string) map[string]any {
	data, err := os.ReadFile(path)
	found := map[string]any{}
	if err == nil {
		_ = json.Unmarshal(data, &found)
	}
	if found == nil {
		return map[string]any{}
	}
	return found
}

// KeyOrder is the order of the keys of one object at the top of a JSON file; nil when it can't be read.
func KeyOrder(path, name string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil
	}
	var skip json.RawMessage
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil
		}
		if key, _ := token.(string); key != name {
			if decoder.Decode(&skip) != nil {
				return nil
			}
			continue
		}
		if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
			return nil
		}
		keys := []string{}
		for decoder.More() {
			token, err := decoder.Token()
			if err != nil {
				return keys
			}
			key, _ := token.(string)
			keys = append(keys, key)
			if decoder.Decode(&skip) != nil {
				return keys
			}
		}
		return keys
	}
	return nil
}

// inOrder are a map's keys in the given order, then any others sorted.
func inOrder[V any](order []string, items map[string]V) []string {
	names, seen := []string{}, map[string]bool{}
	for _, name := range order {
		if _, ok := items[name]; ok && !seen[name] {
			names, seen[name] = append(names, name), true
		}
	}
	var rest []string
	for name := range items {
		if !seen[name] {
			rest = append(rest, name)
		}
	}
	slices.Sort(rest)
	return append(names, rest...)
}

// ReadText is the start of a text file (400 KB at most), "" when it can't be read.
func ReadText(path string) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	data, _ := io.ReadAll(io.LimitReader(file, 400_000))
	return strings.ToValidUTF8(string(data), "�")
}

var envKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.]*$`)

// ParseEnv reads KEY=value lines of a .env file; quotes, `export` and comments dropped.
func ParseEnv(text string) map[string]string {
	values := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || !strings.Contains(line, "=") {
			continue
		}
		key, value, _ := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if strings.HasPrefix(key, "export ") {
			key = strings.TrimSpace(key[7:])
		}
		value = strings.TrimSpace(value)
		if value != "" && (value[0] == '"' || value[0] == '\'') {
			if end := strings.IndexByte(value[1:], value[0]); end >= 0 {
				value = value[1 : end+1]
			} else {
				value = value[1:]
			}
		} else if i := strings.Index(value, " #"); i >= 0 {
			value = strings.TrimSpace(value[:i])
		}
		if envKey.MatchString(key) {
			values[key] = value
		}
	}
	return values
}

// DBFromURL reads postgres://user:pass@host:5432/db, mysql://…, sqlite:///path, redis://… as a connection.
func DBFromURL(raw string) *DB {
	parts, err := url.Parse(raw)
	if err != nil {
		return nil
	}
	engine := DBEngines[strings.ToLower(strings.SplitN(parts.Scheme, "+", 2)[0])]
	if engine == "" {
		return nil
	}
	if engine == "sqlite" {
		path := parts.Path
		if parts.Opaque != "" {
			path, _ = url.PathUnescape(parts.Opaque)
		} else if parts.Host != "" && parts.Host != "localhost" {
			path = parts.Host + parts.Path
		}
		return &DB{Engine: "sqlite", Path: path}
	}
	db := &DB{Engine: engine, Host: strings.ToLower(parts.Hostname())}
	if db.Host == "" {
		db.Host = "localhost"
	}
	if port, err := strconv.Atoi(parts.Port()); err == nil {
		db.Port = &port
	}
	if parts.User != nil {
		db.User = parts.User.Username()
		db.Password, _ = parts.User.Password()
	}
	path := strings.TrimPrefix(parts.Path, "/")
	if engine == "redis" {
		if path == "" {
			path = "0"
		}
		db.Database = path
	} else {
		db.Database = strings.SplitN(path, "?", 2)[0]
	}
	return db
}

func portOf(value string) *int {
	if port, err := strconv.Atoi(value); err == nil && port >= 0 && value != "" && strings.Trim(value, "0123456789") == "" {
		return &port
	}
	return nil
}

func getOr(values map[string]string, key, fallback string) string {
	if value, ok := values[key]; ok {
		return value
	}
	return fallback
}

// DBsFromEnv finds the database connections in the values of a .env file.
func DBsFromEnv(values map[string]string) []DB {
	found := []DB{}
	for _, key := range []string{"DATABASE_URL", "DB_URL", "POSTGRES_URL", "MYSQL_URL", "MONGODB_URI", "MONGO_URL", "REDIS_URL"} {
		if values[key] != "" {
			if db := DBFromURL(values[key]); db != nil {
				db.From = key
				found = append(found, *db)
			}
		}
	}
	connection := strings.ToLower(values["DB_CONNECTION"])
	if connection != "" && values["DB_URL"] == "" {
		switch engine := DBEngines[connection]; engine {
		case "":
		case "sqlite":
			path := values["DB_DATABASE"]
			if path == "" {
				path = "database/database.sqlite"
			}
			found = append(found, DB{Engine: "sqlite", Path: path, From: "DB_CONNECTION"})
		default:
			found = append(found, DB{Engine: engine, Host: getOr(values, "DB_HOST", "127.0.0.1"), From: "DB_CONNECTION",
				Port: portOf(values["DB_PORT"]), User: values["DB_USERNAME"], Password: values["DB_PASSWORD"], Database: values["DB_DATABASE"]})
		}
	}
	if values["REDIS_HOST"] != "" && values["REDIS_URL"] == "" {
		password := getOr(values, "REDIS_PASSWORD", "null")
		if password == "null" {
			password = ""
		}
		found = append(found, DB{Engine: "redis", Host: values["REDIS_HOST"], From: "REDIS_HOST", Port: portOf(values["REDIS_PORT"]),
			Password: password, Database: getOr(values, "REDIS_DB", "0")})
	}
	return found
}

var targetLine = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9_./-]*)\s*:(.*)$`)

// MakeTargets lists the targets of a Makefile with their `## help` text and the first lines of their recipe;
// pattern rules and .SPECIAL targets skipped.
func MakeTargets(text string) []Target {
	targets := []Target{}
	seen := map[string]bool{}
	var recipes [][]string
	current := -1
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(line, "\t") && current >= 0 {
			if len(recipes[current]) < 12 {
				recipes[current] = append(recipes[current], strings.TrimSpace(line))
			}
			continue
		}
		current = -1
		match := targetLine.FindStringSubmatch(line)
		if match == nil || strings.HasPrefix(match[2], "=") || strings.HasPrefix(match[2], ":") {
			continue
		}
		help, rest := "", match[2]
		if i := strings.IndexByte(rest, '#'); i >= 0 {
			if !strings.HasPrefix(rest[i:], "##") {
				continue // a plain # comment: not a target line the way make help reads them
			}
			help = strings.TrimSpace(rest[i+2:])
		}
		name := match[1]
		if strings.Contains(name, "%") || seen[name] {
			continue
		}
		seen[name] = true
		targets = append(targets, Target{Name: name, Help: help})
		recipes = append(recipes, []string{})
		current = len(targets) - 1
	}
	for i := range targets {
		targets[i].Recipe = strings.Join(recipes[i], "\n")
	}
	return targets
}

// PackageManager is the manager a Node package uses: its packageManager field, else its lockfile (here or in the
// project's root), else npm.
func PackageManager(folder, root string, pkg map[string]any) string {
	return packageManager(folder, root, pkg)
}

func packageManager(folder, root string, pkg map[string]any) string {
	declared := strings.SplitN(str(pkg["packageManager"]), "@", 2)[0]
	switch declared {
	case "bun", "pnpm", "yarn", "npm":
		return declared
	}
	current := folder
	for {
		for _, lock := range lockfiles {
			if exists(filepath.Join(current, lock[0])) {
				return lock[1]
			}
		}
		parent := filepath.Dir(current)
		if strings.EqualFold(current, root) || parent == current {
			return "npm"
		}
		current = parent
	}
}

var (
	gradleID    = regexp.MustCompile(`applicationId\s*=?\s*["']([\w.]+)["']`)
	gradleSpace = regexp.MustCompile(`namespace\s*=?\s*["']([\w.]+)["']`)
	bundleID    = regexp.MustCompile(`PRODUCT_BUNDLE_IDENTIFIER\s*=\s*"?([\w.\-]+)"?;`)
	pubspecName = regexp.MustCompile(`(?m)^name:\s*(\S+)`)
)

// GradleApplicationID is the app id of an Android project.
func GradleApplicationID(androidDir string) string {
	for _, name := range []string{"build.gradle", "build.gradle.kts"} {
		text := ReadText(filepath.Join(androidDir, "app", name))
		if match := gradleID.FindStringSubmatch(text); match != nil {
			return match[1]
		}
		if match := gradleSpace.FindStringSubmatch(text); match != nil {
			return match[1]
		}
	}
	return ""
}

// IOSBundleID is the bundle id of an Xcode project.
func IOSBundleID(iosDir string) string {
	projects, _ := filepath.Glob(filepath.Join(iosDir, "*.xcodeproj", "project.pbxproj"))
	for _, project := range projects {
		if match := bundleID.FindStringSubmatch(ReadText(project)); match != nil && !strings.Contains(match[1], "$(") {
			return match[1]
		}
	}
	return ""
}

func expoConfig(folder string) map[string]any {
	data := ReadJSON(filepath.Join(folder, "app.json"))
	if expo, ok := data["expo"].(map[string]any); ok {
		return expo
	}
	return data
}

// IsSQLite says whether a file starts like an SQLite database.
func IsSQLite(path string) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	head := make([]byte, 16)
	n, _ := io.ReadFull(file, head)
	return n == 16 && bytes.Equal(head, []byte("SQLite format 3\x00"))
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

func isDir(path string) bool { info, err := os.Stat(path); return err == nil && info.IsDir() }

func str(value any) string { s, _ := value.(string); return s }

func object(value any) map[string]any {
	if m, ok := value.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

func dirOrNil(path string) *string {
	if isDir(path) {
		return &path
	}
	return nil
}

func firstOf(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// Scan walks a project folder breadth first, maxDepth levels deep, and stops after maxEntries files and folders.
func Scan(root string, maxDepth, maxEntries int) Facts {
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	facts := Facts{Root: root, Compose: []Compose{}, Node: []Node{}, Composer: []Composer{}, Make: []Make{},
		Python: []Python{}, Git: []Dir{}, Mobile: []Mobile{}, EnvDBs: []DB{}, SQLite: []SQLiteFile{}}
	rel := func(path string) string {
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return path
		}
		return filepath.ToSlash(relative)
	}
	type item struct {
		folder string
		depth  int
	}
	queue := []item{{root, 0}}
	seen := 0
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		folder := current.folder
		entries, err := os.ReadDir(folder)
		if err != nil {
			continue
		}
		seen += len(entries)
		if seen > maxEntries {
			facts.Truncated = true
			break
		}
		names := map[string]bool{}
		for _, entry := range entries {
			names[entry.Name()] = true
		}
		here := Dir{Dir: folder, Rel: rel(folder)}
		mobileParent := names["package.json"] || names["pubspec.yaml"]

		if names[".git"] {
			facts.Git = append(facts.Git, here)
		}
		var composeFiles []string
		for _, name := range ComposeNames {
			if names[name] {
				composeFiles = append(composeFiles, name)
			}
		}
		if composeFiles != nil {
			facts.Compose = append(facts.Compose, Compose{here, composeFiles})
		}

		if names["package.json"] {
			pkg := ReadJSON(filepath.Join(folder, "package.json"))
			dependencies := map[string]bool{}
			for _, section := range []string{"dependencies", "devDependencies"} {
				for name := range object(pkg[section]) {
					dependencies[name] = true
				}
			}
			kinds := []string{}
			for _, kind := range webKinds {
				if dependencies[kind[0]] {
					kinds = append(kinds, kind[1])
				}
			}
			scripts := object(pkg["scripts"])
			workspaces := pkg["workspaces"] != nil && pkg["workspaces"] != false
			if list, ok := pkg["workspaces"].([]any); ok && len(list) == 0 {
				workspaces = false
			}
			facts.Node = append(facts.Node, Node{Dir: here, Name: firstOf(str(pkg["name"]), filepath.Base(folder)),
				Manager: packageManager(folder, root, pkg), Scripts: scripts, Kinds: kinds, Workspaces: workspaces,
				ScriptNames: inOrder(KeyOrder(filepath.Join(folder, "package.json"), "scripts"), scripts)})
			if dependencies["expo"] || dependencies["react-native"] {
				expo, framework := map[string]any{}, "react-native"
				if dependencies["expo"] {
					expo, framework = expoConfig(folder), "expo"
				}
				androidDir, iosDir := filepath.Join(folder, "android"), filepath.Join(folder, "ios")
				facts.Mobile = append(facts.Mobile, Mobile{Dir: here, Framework: framework,
					Name:       firstOf(str(expo["name"]), str(pkg["name"]), filepath.Base(folder)),
					AndroidID:  firstOf(str(object(expo["android"])["package"]), GradleApplicationID(androidDir)),
					IOSBundle:  firstOf(str(object(expo["ios"])["bundleIdentifier"]), IOSBundleID(iosDir)),
					AndroidDir: dirOrNil(androidDir), IOSDir: dirOrNil(iosDir), MetroPort: 8081})
			}
		}

		if names["pubspec.yaml"] {
			pubspec := ReadText(filepath.Join(folder, "pubspec.yaml"))
			if strings.Contains(pubspec, "flutter:") {
				androidDir, iosDir := filepath.Join(folder, "android"), filepath.Join(folder, "ios")
				name := filepath.Base(folder)
				if match := pubspecName.FindStringSubmatch(pubspec); match != nil {
					name = match[1]
				}
				facts.Mobile = append(facts.Mobile, Mobile{Dir: here, Framework: "flutter", Name: name,
					AndroidID: GradleApplicationID(androidDir), IOSBundle: IOSBundleID(iosDir),
					AndroidDir: dirOrNil(androidDir), IOSDir: dirOrNil(iosDir)})
			}
		}

		// A native Android project. The android/ folder of a React Native or Flutter app is never walked into.
		if (names["settings.gradle"] || names["settings.gradle.kts"]) && !mobileParent {
			appGradle := ReadText(filepath.Join(folder, "app", "build.gradle")) + ReadText(filepath.Join(folder, "app", "build.gradle.kts"))
			if strings.Contains(appGradle, "com.android.application") || strings.Contains(appGradle, "android {") {
				dir := folder
				facts.Mobile = append(facts.Mobile, Mobile{Dir: here, Framework: "android", Name: filepath.Base(folder),
					AndroidID: GradleApplicationID(folder), AndroidDir: &dir})
			}
		}

		var xcode []string
		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), ".xcodeproj") {
				xcode = append(xcode, entry.Name())
			}
		}
		if xcode != nil && filepath.Base(folder) != "ios" {
			dir := folder
			facts.Mobile = append(facts.Mobile, Mobile{Dir: here, Framework: "ios", Name: strings.TrimSuffix(xcode[0], ".xcodeproj"),
				IOSBundle: IOSBundleID(folder), IOSDir: &dir})
		}

		if names["composer.json"] {
			composer := ReadJSON(filepath.Join(folder, "composer.json"))
			scripts := map[string]string{}
			for key, value := range object(composer["scripts"]) {
				if strings.HasPrefix(key, "pre-") || strings.HasPrefix(key, "post-") {
					continue
				}
				if list, ok := value.([]any); ok {
					parts := make([]string, len(list))
					for i, part := range list {
						parts[i] = toString(part)
					}
					scripts[key] = strings.Join(parts, " && ")
				} else {
					scripts[key] = toString(value)
				}
			}
			facts.Composer = append(facts.Composer, Composer{Dir: here, Name: firstOf(str(composer["name"]), filepath.Base(folder)),
				Scripts: scripts, Laravel: names["artisan"], ScriptNames: inOrder(KeyOrder(filepath.Join(folder, "composer.json"), "scripts"), scripts)})
		}

		for _, makefile := range []string{"Makefile", "makefile", "GNUmakefile"} {
			if names[makefile] {
				facts.Make = append(facts.Make, Make{Dir: here, File: makefile, Targets: MakeTargets(ReadText(filepath.Join(folder, makefile)))})
				break
			}
		}

		if names["manage.py"] && strings.Contains(strings.ToLower(ReadText(filepath.Join(folder, "manage.py"))), "django") {
			facts.Python = append(facts.Python, Python{here, "django"})
		} else if names["pyproject.toml"] {
			facts.Python = append(facts.Python, Python{here, "pyproject"})
		}

		for _, envName := range envNames {
			if !names[envName] {
				continue
			}
			file := filepath.Join(folder, envName)
			for _, db := range DBsFromEnv(ParseEnv(ReadText(file))) {
				if db.Engine == "sqlite" && db.Path != "" && !filepath.IsAbs(db.Path) {
					db.Path = filepath.Clean(filepath.Join(folder, db.Path))
				}
				db.File, db.Rel, db.Dir = file, rel(file), folder
				facts.EnvDBs = append(facts.EnvDBs, db)
			}
		}

		for _, entry := range entries {
			lower := strings.ToLower(entry.Name())
			if !entry.Type().IsRegular() || !slices.ContainsFunc(sqliteNames, func(s string) bool { return strings.HasSuffix(lower, s) }) {
				continue
			}
			path := filepath.Join(folder, entry.Name())
			if IsSQLite(path) {
				if info, err := entry.Info(); err == nil {
					facts.SQLite = append(facts.SQLite, SQLiteFile{Path: path, Rel: rel(path), Size: info.Size()})
				}
			}
		}

		if current.depth >= maxDepth {
			continue
		}
		for _, entry := range entries { // os.ReadDir gives them sorted by name
			name := entry.Name()
			if !entry.IsDir() || strings.HasPrefix(name, ".") || Skip[name] {
				continue
			}
			// The android/ and ios/ folders of a React Native or Flutter app belong to that app (found above).
			if mobileParent && slices.Contains([]string{"android", "ios", "web", "macos", "windows", "linux"}, name) {
				continue
			}
			queue = append(queue, item{filepath.Join(folder, name), current.depth + 1})
		}
	}

	// SQLite files that a .env names but that live deeper or in a skipped folder.
	known := map[string]bool{}
	for _, file := range facts.SQLite {
		known[strings.ToLower(file.Path)] = true
	}
	for _, db := range facts.EnvDBs {
		if db.Engine != "sqlite" || db.Path == "" || known[strings.ToLower(db.Path)] || !IsSQLite(db.Path) {
			continue
		}
		if info, err := os.Stat(db.Path); err == nil {
			facts.SQLite = append(facts.SQLite, SQLiteFile{Path: db.Path, Rel: rel(db.Path), Size: info.Size()})
			known[strings.ToLower(db.Path)] = true
		}
	}
	return facts
}

func toString(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case nil:
		return ""
	}
	data, _ := json.Marshal(value)
	return string(data)
}

// Public is the facts for the page: database passwords stay in the server.
func Public(facts Facts) Facts {
	copied := facts
	copied.EnvDBs = make([]DB, len(facts.EnvDBs))
	for i, db := range facts.EnvDBs {
		if db.Password != "" {
			db.Password = "•••"
		}
		copied.EnvDBs[i] = db
	}
	return copied
}
