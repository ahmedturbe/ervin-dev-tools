// Package blueprint is the project setup: from a short form (which apps go in which folder, which database, Redis,
// mail, the phone) to the files a project needs and the standard commands that make it run.
//
// Nothing here invents its own way of doing things. The result is a plain Docker Compose stack in one folder (by
// default infra/) with a Dockerfile per app that needs one, an .env with the passwords, and the project's .edt.json.
// New apps are made by their own official installers (composer create-project laravel/laravel, create-next-app,
// create-expo-app, npm init), run inside the app's container where the app runs in one, so PHP or Node don't have
// to be installed on the computer. The phone side (Metro, tunnels, emulator) is the Phone page's job; the setup
// only writes the settings it needs.
//
//	Plan(spec, root)              what would be written and run (the page shows it before anything happens)
//	edt blueprint run <plan.json> writes the files and runs the steps one by one (as a job, so the log shows it)
//
// Files that already exist are never overwritten, so running the setup again only adds what is missing.
package blueprint

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ahmedturbe/ervin-dev-tools/internal/compose"
	"github.com/ahmedturbe/ervin-dev-tools/internal/detect"
	"github.com/ahmedturbe/ervin-dev-tools/internal/omap"
	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
)

// Hooks for tests: the engine answers and no port is taken, whatever the computer has.
var (
	getEngine = compose.GetEngine
	portInUse = defaultPortInUse
	which     = plat.Which
	getuid    = os.Getuid
	getgid    = os.Getgid
)

// The form -----------------------------------------------------------------------------------------------------------

type appKind struct {
	Title        string   `json:"title"`
	Folder       string   `json:"folder"`
	Port         int      `json:"port"`
	Runs         string   `json:"runs"`
	Versions     []string `json:"versions"`
	VersionLabel string   `json:"version_label"`
	About        string   `json:"about"`
	New          string   `json:"new"`
}

var apps = map[string]appKind{
	"laravel": {"Laravel API", "backend", 8000, "container", []string{"8.4", "8.5", "8.3", "8.2"}, "PHP",
		"PHP with Composer and the usual extensions, served by `php artisan serve`. A queue worker and the " +
			"scheduler can run next to it.", "composer create-project laravel/laravel"},
	"php": {"PHP site", "site", 8080, "container", []string{"8.4", "8.5", "8.3", "8.2"}, "PHP",
		"Apache with PHP, the way XAMPP serves a site: .htaccess works. Plain PHP, WordPress, Symfony and other " +
			"frameworks; MariaDB next to it, as in XAMPP.", "a first index.php"},
	"nextjs": {"Next.js web", "web", 3000, "container", []string{"22", "24", "20"}, "Node", "Next.js dev server in a Node container.",
		"create-next-app"},
	"node": {"Node.js app", "api", 4000, "container", []string{"22", "24", "20"}, "Node",
		"Any Node app (Express, Nest, Fastify…) started with `npm run dev`.", "a small starter server"},
	"expo": {"React Native app (Expo)", "app", 8081, "computer", []string{}, "",
		"Runs on this computer: Metro serves it to an Android phone or emulator, or to the iOS Simulator on a " +
			"Mac. It reaches the API as localhost through the phone's tunnels.", "create-expo-app"},
}

var appOrder = []string{"laravel", "php", "nextjs", "node", "expo"}

type databaseKind struct {
	Title    string   `json:"title"`
	Versions []string `json:"versions"`
	Port     int      `json:"port"`
}

var databases = map[string]databaseKind{
	"postgres": {"PostgreSQL", []string{"17", "18", "16"}, 5432},
	"postgis":  {"PostgreSQL + PostGIS", []string{"17-3.5", "16-3.5"}, 5432},
	"mysql":    {"MySQL", []string{"8.4", "9.4"}, 3306},
	"mariadb":  {"MariaDB", []string{"11.8", "11.4"}, 3306},
}

var databaseOrder = []string{"postgres", "postgis", "mysql", "mariadb"}

type extraKind struct {
	Title string `json:"title"`
	About string `json:"about"`
	Port  int    `json:"port"`
}

var extras = map[string]extraKind{
	"redis":   {"Redis", "cache, queues and sessions", 6379},
	"mailpit": {"Mailpit", "catches every e-mail the apps send, with a web inbox", 8025},
	"minio":   {"MinIO", "S3-compatible file storage", 9000},
}

var extraOrder = []string{"redis", "mailpit", "minio"}

var phones = omap.New("android", "Android phone or emulator", "ios", "iOS Simulator (macOS with Xcode)", "none", "No phone yet")

var (
	slugName  = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,40}$`)
	folderOK  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,60}(/[A-Za-z0-9][A-Za-z0-9._-]{0,60}){0,3}$`)
	npmName   = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
	appIDForm = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]*(\.[a-zA-Z][a-zA-Z0-9_]*)+$`)
	notSlug   = regexp.MustCompile(`[^a-z0-9_-]+`)
)

// Error is a message for the page, written for the user.
type Error struct{ Message string }

func (e *Error) Error() string { return e.Message }

func fail(format string, args ...any) error { return &Error{fmt.Sprintf(format, args...)} }

// Catalog is what the form offers, in the page's order.
func Catalog() *omap.Map {
	ordered := func(order []string, get func(string) any) *omap.Map {
		m := &omap.Map{}
		for _, key := range order {
			m.Set(key, get(key))
		}
		return m
	}
	return omap.New("apps", ordered(appOrder, func(k string) any { return apps[k] }),
		"databases", ordered(databaseOrder, func(k string) any { return databases[k] }),
		"extras", ordered(extraOrder, func(k string) any { return extras[k] }),
		"phones", phones, "mac", plat.Mac)
}

// Slug is a name for containers: lowercase letters, digits, - and _.
func Slug(text string) string {
	value := strings.Trim(notSlug.ReplaceAllString(strings.ToLower(text), "-"), "-_")
	if len(value) > 40 {
		value = value[:40]
	}
	if value == "" {
		return "app"
	}
	return value
}

func hasFiles(folder string) bool {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), ".") {
			return true
		}
	}
	return false
}

func object(value any) map[string]any {
	if found, ok := value.(map[string]any); ok {
		return found
	}
	return map[string]any{}
}

// DetectApp is the kind of app a folder already holds, from its composer.json / package.json.
func DetectApp(folder string) string {
	if _, ok := object(detect.ReadJSON(filepath.Join(folder, "composer.json"))["require"])["laravel/framework"]; ok {
		return "laravel"
	}
	pkg := detect.ReadJSON(filepath.Join(folder, "package.json"))
	deps := map[string]any{}
	for _, key := range []string{"dependencies", "devDependencies"} {
		for name, version := range object(pkg[key]) {
			deps[name] = version
		}
	}
	switch {
	case deps["expo"] != nil || deps["react-native"] != nil:
		return "expo"
	case deps["next"] != nil:
		return "nextjs"
	case isPHPSite(folder):
		return "php"
	case len(pkg) > 0:
		return "node"
	}
	return ""
}

func firstVersion(kind string) string {
	if versions := apps[kind].Versions; len(versions) > 0 {
		return versions[0]
	}
	return ""
}

// Suggest is a first form for the folder: the apps already in its subfolders are found and kept as they are.
func Suggest(root string) *omap.Map {
	found := []*omap.Map{}
	entries, _ := os.ReadDir(root)
	rootKind := DetectApp(root)
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") || detect.Skip[entry.Name()] {
			continue
		}
		// A PHP app's own folders (public/, wp-admin/) have an index.php too: they are part of it, not sites.
		if kind := DetectApp(filepath.Join(root, entry.Name())); kind != "" && !(kind == "php" && (rootKind == "php" || rootKind == "laravel")) {
			found = append(found, omap.New("type", kind, "folder", entry.Name(), "mode", "existing", "version", firstVersion(kind), "port", apps[kind].Port))
		}
	}
	if kind := rootKind; kind != "" {
		found = append(found, omap.New("type", kind, "folder", ".", "mode", "existing", "version", firstVersion(kind), "port", apps[kind].Port))
	}
	portOf := func(app *omap.Map) int { port, _ := app.Get("port"); return port.(int) }
	used := map[int]bool{}
	for _, app := range found {
		used[portOf(app)] = true
	}
	for _, app := range found { // two found apps of one kind get different ports
		same := 0
		for _, other := range found {
			if portOf(other) == portOf(app) {
				same++
			}
		}
		if same > 1 {
			port := portOf(app)
			for used[port] {
				port++
			}
			app.Set("port", port)
			used[port] = true
		}
	}
	kinds := map[string]bool{}
	for _, app := range found {
		kind, _ := app.Get("type")
		kinds[kind.(string)] = true
	}
	database := omap.New("type", "none")
	if kinds["laravel"] || kinds["node"] || len(found) == 0 {
		database = omap.New("type", "postgres", "version", "17")
	}
	target := "none"
	if kinds["expo"] {
		target = "android"
	}
	adopted := adopt(root, found)
	if adopted.database != nil {
		database = adopted.database
	}
	redis, mailpit := kinds["laravel"], kinds["laravel"]
	if adopted.env {
		redis, mailpit = adopted.redis, adopted.mailpit
	}
	list := make([]any, len(found))
	for i, app := range found {
		list[i] = app
	}
	var copyFrom any
	if adopted.source != nil {
		copyFrom = adopted.source.Title()
	}
	return omap.New("name", Slug(filepath.Base(filepath.Clean(root))), "infra", "infra", "apps", list, "database", database,
		"extras", omap.New("redis", redis, "mailpit", mailpit, "minio", false),
		"phone", omap.New("target", target, "app_id", adopted.appID), "queue", adopted.queue, "scheduler", adopted.scheduler,
		"vite", adopted.vite,
		"found", adopted.notes, "copy_from", copyFrom)
}

// Checking the form --------------------------------------------------------------------------------------------------

func inside(root, folder string) (string, error) {
	if folder == "." || folder == "" {
		return filepath.Clean(root), nil
	}
	if !folderOK.MatchString(folder) || slices.Contains(strings.Split(folder, "/"), "..") {
		return "", fail("“%s” is not a folder name this setup can use: letters, digits, - _ . and / only.", folder)
	}
	return filepath.Join(append([]string{root}, strings.Split(folder, "/")...)...), nil
}

// App is one checked app of the form.
type App struct {
	Type    string `json:"type"`
	Folder  string `json:"folder"`
	Path    string `json:"path"`
	Mode    string `json:"mode"`
	Version string `json:"version"`
	Port    int    `json:"port"`
	Service string `json:"service"`
}

type Database struct {
	Type    string `json:"type"`
	Version string `json:"version,omitempty"`
	Port    int    `json:"port,omitempty"`
	Copy    bool   `json:"copy,omitempty"` // the data of the database an existing app uses now is copied in
}

type Phone struct {
	Target string `json:"target"`
	AppID  string `json:"app_id"`
}

// Spec is the form, checked and with defaults filled in.
type Spec struct {
	Name      string          `json:"name"`
	Infra     string          `json:"infra"`
	Apps      []App           `json:"apps"`
	Database  Database        `json:"database"`
	Extras    map[string]bool `json:"extras"`
	Phone     Phone           `json:"phone"`
	Queue     bool            `json:"queue"`
	Vite      bool            `json:"vite"`    // Laravel's Vite dev server in its own container
	Rewrite   bool            `json:"rewrite"` // the stack's files made by an earlier setup are written again
	Scheduler bool            `json:"scheduler"`
}

// pyStr is a form value as Python's str() writes it.
func pyStr(value any) string {
	switch v := value.(type) {
	case nil:
		return "None"
	case string:
		return v
	case bool:
		if v {
			return "True"
		}
		return "False"
	case float64:
		if v == float64(int64(v)) {
			return strconv.FormatInt(int64(v), 10)
		}
		return strconv.FormatFloat(v, 'g', -1, 64)
	}
	return fmt.Sprint(value)
}

func truthy(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return v != ""
	case float64:
		return v != 0
	case []any:
		return len(v) > 0
	case map[string]any:
		return len(v) > 0
	}
	return true
}

// textOr is str(value or fallback).
func textOr(value any, fallback string) string {
	if truthy(value) {
		return pyStr(value)
	}
	return fallback
}

func number(value any, fallback int) (int, bool) {
	if !truthy(value) {
		return fallback, true
	}
	switch v := value.(type) {
	case float64:
		return int(v), true
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(v))
		return n, err == nil
	}
	return 0, false
}

// Validate checks the form and fills in its defaults; an *Error says what to fix.
func Validate(raw any, root string) (Spec, error) {
	form, ok := raw.(map[string]any)
	if !ok {
		return Spec{}, fail("The setup form is empty.")
	}
	spec := Spec{Name: strings.ToLower(strings.TrimSpace(textOr(form["name"], ""))), Extras: map[string]bool{}}
	if !slugName.MatchString(spec.Name) {
		return Spec{}, fail("The project name may have lowercase letters, digits, - and _ (it names the containers).")
	}
	spec.Infra = strings.Trim(strings.TrimSpace(textOr(form["infra"], "infra")), "/")
	if _, err := inside(root, spec.Infra); err != nil {
		return Spec{}, err
	}
	if spec.Infra == "." {
		return Spec{}, fail("Give the infra its own folder (e.g. infra), next to the apps.")
	}

	folders, ports := map[string]bool{}, map[int]string{}
	rawApps, _ := form["apps"].([]any)
	for _, item := range rawApps {
		entry := object(item)
		kind, _ := entry["type"].(string)
		meta, known := apps[kind]
		if !known {
			return Spec{}, fail("Unknown kind of app: %s.", pyStr(entry["type"]))
		}
		folder := strings.Trim(strings.TrimSpace(textOr(entry["folder"], meta.Folder)), "/")
		path, err := inside(root, folder)
		if err != nil {
			return Spec{}, err
		}
		if folder == spec.Infra {
			return Spec{}, fail("%s and the infra can't share the folder %s.", meta.Title, folder)
		}
		if folders[folder] {
			return Spec{}, fail("Two apps in one folder: %s.", folder)
		}
		folders[folder] = true
		mode, _ := entry["mode"].(string)
		if mode != "new" && mode != "existing" {
			mode = "new"
			if hasFiles(path) {
				mode = "existing"
			}
		}
		if mode == "new" && hasFiles(path) {
			what := ""
			if found := DetectApp(path); found != "" {
				what = fmt.Sprintf(" (a %s)", apps[found].Title)
			}
			return Spec{}, fail("%s already has files%s: choose “Use the code in the folder”, or another folder for a new app.", folder, what)
		}
		if mode == "existing" && !hasFiles(path) {
			return Spec{}, fail("%s is empty: choose “New” to make a new %s there.", folder, meta.Title)
		}
		if (kind == "nextjs" || kind == "node" || kind == "expo") && mode == "new" && !npmName.MatchString(filepath.Base(path)) {
			return Spec{}, fail("For a new %s the folder name must be lowercase, without spaces (%s).", meta.Title, folder)
		}
		version := textOr(entry["version"], firstVersion(kind))
		if len(meta.Versions) > 0 && !slices.Contains(meta.Versions, version) {
			return Spec{}, fail("%s %s is not offered for %s.", meta.VersionLabel, version, meta.Title)
		}
		// Metro always gets 8081: the Phone page starts it there and makes the phone's tunnel to it.
		port := 8081
		if kind != "expo" {
			var ok bool
			if port, ok = number(entry["port"], meta.Port); !ok {
				return Spec{}, fail("Port %s for %s: use 1024–65535.", pyStr(entry["port"]), folder)
			}
		}
		if port < 1024 || port > 65535 {
			return Spec{}, fail("Port %d for %s: use 1024–65535.", port, folder)
		}
		if other, taken := ports[port]; taken {
			return Spec{}, fail("Port %d is used twice (%s and %s).", port, other, folder)
		}
		ports[port] = folder
		service := Slug(kind)
		if folder != "." {
			service = Slug(filepath.Base(path))
		}
		spec.Apps = append(spec.Apps, App{kind, folder, path, mode, version, port, service})
	}
	rawDatabase := object(form["database"])
	databaseType, hasType := rawDatabase["type"]
	if len(spec.Apps) == 0 && (!hasType || databaseType == nil || databaseType == "none") {
		return Spec{}, fail("Add at least one app or a database.")
	}
	expos, services := 0, []string{}
	for _, app := range spec.Apps {
		if app.Type == "expo" {
			expos++
		}
		if apps[app.Type].Runs == "container" {
			if slices.Contains(services, app.Service) {
				return Spec{}, fail("Two apps would get the same container name: give their folders different names.")
			}
			services = append(services, app.Service)
		}
	}
	if expos > 1 {
		return Spec{}, fail("One React Native app per setup, please.")
	}

	spec.Database = Database{Type: "none"}
	if hasType && databaseType != "none" {
		kind, _ := databaseType.(string)
		meta, known := databases[kind]
		if !known {
			return Spec{}, fail("Unknown database %s.", pyStr(databaseType))
		}
		version := textOr(rawDatabase["version"], meta.Versions[0])
		if !slices.Contains(meta.Versions, version) {
			return Spec{}, fail("%s %s is not offered.", meta.Title, version)
		}
		port, ok := number(rawDatabase["port"], meta.Port)
		if !ok {
			return Spec{}, fail("Port %s for the database: use 1024–65535.", pyStr(rawDatabase["port"]))
		}
		spec.Database = Database{kind, version, port, truthy(rawDatabase["copy"])}
	}
	for _, key := range extraOrder {
		spec.Extras[key] = truthy(object(form["extras"])[key])
	}

	rawPhone := object(form["phone"])
	target, _ := rawPhone["target"].(string)
	if _, ok := phones.Get(target); !ok {
		target = "none"
	}
	spec.Phone = Phone{target, strings.TrimSpace(textOr(rawPhone["app_id"], ""))}
	if spec.Phone.AppID != "" && !appIDForm.MatchString(spec.Phone.AppID) {
		return Spec{}, fail("The app id looks like com.example.shop (letters, digits and _, parts joined by dots).")
	}
	if target == "ios" && !plat.Mac {
		return Spec{}, fail("The iOS Simulator runs only on a Mac with Xcode. Choose Android, or set this up on a Mac.")
	}
	if target != "none" && expos == 0 {
		spec.Phone.Target = "none"
	}
	if spec.Database.Port != 0 {
		if other, taken := ports[spec.Database.Port]; taken {
			return Spec{}, fail("Port %d is used by %s and the database.", spec.Database.Port, other)
		}
	}
	laravel := slices.ContainsFunc(spec.Apps, func(a App) bool { return a.Type == "laravel" })
	spec.Queue = truthy(form["queue"]) && laravel
	spec.Vite = truthy(form["vite"]) && laravel
	spec.Rewrite = truthy(form["rewrite"])
	spec.Scheduler = truthy(form["scheduler"]) && laravel
	return spec, nil
}

// YAML (Compose files) without a YAML library ------------------------------------------------------------------------

var (
	plainScalar = regexp.MustCompile(`^[A-Za-z_./-][A-Za-z0-9_./-]*$`)
	special     = map[string]bool{"true": true, "false": true, "yes": true, "no": true, "on": true, "off": true, "null": true, "y": true, "n": true, "~": true}
)

func scalar(value any) string {
	switch v := value.(type) {
	case bool:
		if v {
			return "true"
		}
		return "false"
	case int:
		return strconv.Itoa(v)
	}
	text := fmt.Sprint(value)
	if plainScalar.MatchString(text) && !special[strings.ToLower(text)] {
		return text
	}
	quoted, _ := omap.Indent(text) // a JSON string is a valid double-quoted YAML string
	return quoted
}

// ToYAML writes block-style YAML for ordered maps, lists and scalars: the subset a Compose file needs. Strings
// that could be read as something else (ports like 80:80, ${VARIABLES}, yes/no) are quoted.
func ToYAML(value any, indent int) string {
	pad := strings.Repeat("  ", indent)
	lines := []string{}
	switch v := value.(type) {
	case *omap.Map:
		for _, key := range v.Keys() {
			item, _ := v.Get(key)
			switch inner := item.(type) {
			case *omap.Map:
				if inner.Len() > 0 {
					lines = append(lines, pad+scalar(key)+":", ToYAML(inner, indent+1))
				} else {
					lines = append(lines, pad+scalar(key)+": {}")
				}
			case []any:
				if len(inner) > 0 {
					lines = append(lines, pad+scalar(key)+":", ToYAML(inner, indent+1))
				} else {
					lines = append(lines, pad+scalar(key)+": []")
				}
			case string:
				if strings.Contains(inner, "\n") {
					lines = append(lines, pad+scalar(key)+": |")
					for _, line := range strings.Split(strings.TrimRight(inner, "\n"), "\n") {
						lines = append(lines, pad+"  "+line)
					}
				} else {
					lines = append(lines, pad+scalar(key)+": "+scalar(inner))
				}
			default:
				lines = append(lines, pad+scalar(key)+": "+scalar(inner))
			}
		}
	case []any:
		for _, item := range v {
			if inner, ok := item.(*omap.Map); ok && inner.Len() > 0 {
				parts := strings.Split(ToYAML(inner, indent+1), "\n")
				lines = append(lines, pad+"- "+strings.TrimSpace(parts[0]))
				lines = append(lines, parts[1:]...)
			} else {
				lines = append(lines, pad+"- "+scalar(item))
			}
		}
	default:
		lines = append(lines, pad+scalar(value))
	}
	kept := []string{}
	for _, line := range lines {
		if line != "" {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n")
}

func list(items ...any) []any { return items }

// From the form to files and steps -----------------------------------------------------------------------------------

func defaultPortInUse(port int) bool {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 300*time.Millisecond)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

func password() string {
	data := make([]byte, 18)
	_, _ = rand.Read(data)
	return strings.NewReplacer("-", "x", "_", "y").Replace(base64.RawURLEncoding.EncodeToString(data))
}

func rel(path, start string) string {
	found, err := filepath.Rel(start, path)
	if err != nil {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(found)
}

const nodeStarter = `// A starting point: replace it with Express, Fastify, Nest… ` + "`npm run dev`" + ` restarts it on every change.
// PORT, HOST and the DATABASE_URL / REDIS_URL of the stack come from infra/compose.yaml.
const http = require('node:http');

const port = Number(process.env.PORT) || 4000;
const host = process.env.HOST || '0.0.0.0';

http.createServer((request, response) => {
  response.writeHead(200, { 'Content-Type': 'application/json' });
  response.end(JSON.stringify({ ok: true, path: request.url, database: Boolean(process.env.DATABASE_URL) }));
}).listen(port, host, () => console.log(` + "`Listening on http://localhost:${port}`" + `));
`

func dockerfileLaravel(php string, extra []string) string {
	extensions, why := strings.Join(append(slices.Clone(baseExtensions), extra...), " "), ""
	if len(extra) > 0 {
		why = "\n# The app's packages also ask for: " + strings.Join(extra, ", ") + " (composer.json / composer.lock)."
	}
	return fmt.Sprintf(`# PHP %s for Laravel: Composer and the extensions Laravel's usual packages need.%s
# install-php-extensions is the standard installer used by the official PHP images' docs.
FROM php:%s-cli
COPY --from=mlocati/php-extension-installer /usr/bin/install-php-extensions /usr/local/bin/
RUN install-php-extensions %s \
 && apt-get update && apt-get install -y --no-install-recommends git unzip \
 && rm -rf /var/lib/apt/lists/*
COPY --from=composer:2 /usr/bin/composer /usr/local/bin/composer
ENV COMPOSER_HOME=/tmp/composer
WORKDIR /app
`, php, why, php, extensions)
}

// File is one file of the plan.
type File struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Secret  bool   `json:"secret,omitempty"`
	Exists  bool   `json:"exists"`
	Replace bool   `json:"replace,omitempty"` // written again; the old one is kept next to it as .bak
	Rel     string `json:"rel"`
}

type EnvKey struct {
	Path  string `json:"path"`
	Key   string `json:"key"`
	Value string `json:"value"`
}

type AppIDStep struct {
	Path  string `json:"path"`
	Value string `json:"value"`
}

// Step is one step of the plan: a Compose command in the infra folder, a command elsewhere, a key added to an .env
// or the app id set in app.json.
type Step struct {
	Title   string     `json:"title"`
	IfEmpty string     `json:"if_empty,omitempty"`
	Compose []string   `json:"compose,omitempty"`
	Argv    []string   `json:"argv,omitempty"`
	Cwd     string     `json:"cwd,omitempty"`
	EnvKey  *EnvKey    `json:"env_key,omitempty"`
	AppID   *AppIDStep `json:"app_id,omitempty"`
	Copy    *CopyStep  `json:"copy,omitempty"`
	// keys set in an app's .env
	EnvValues *EnvValues `json:"env_values,omitempty"`
	WPConfig  string     `json:"wp_config,omitempty"` // a wp-config.php that is to read the container's settings
}

// Result is a plan: what the page previews and the job runs.
type Result struct {
	Spec     Spec     `json:"spec"`
	Root     string   `json:"root"`
	InfraDir string   `json:"infra_dir"`
	Files    []File   `json:"files"`
	Steps    []Step   `json:"steps"`
	Warnings []string `json:"warnings"`
	Phone    Phone    `json:"phone"`
	Source   *Source  `json:"source,omitempty"` // a database an existing app uses now, when its data is not copied
	Tables   []string `json:"tables,omitempty"` // docker compose …: prints how many tables the stack's database has
}

func healthCheck(test []any) *omap.Map {
	return omap.New("test", test, "interval", "5s", "timeout", "5s", "retries", 20)
}

// Build is the files and steps for a checked form. existingEnv is the infra/.env already on disk: its passwords are
// kept, so running the setup again never changes them.
func Build(spec Spec, root string, existingEnv map[string]string) Result {
	old := func(key string, make func() string) string {
		if value := existingEnv[key]; value != "" {
			return value
		}
		return make()
	}
	infraDir, _ := inside(root, spec.Infra)
	name := spec.Name
	files, steps, warnings := []File{}, []Step{}, []string{}
	env, services, volumes := &omap.Map{}, &omap.Map{}, &omap.Map{}
	posix := !plat.Windows
	user := &omap.Map{}
	if posix {
		env.Set("UID", old("UID", func() string { return strconv.Itoa(getuid()) }))
		env.Set("GID", old("GID", func() string { return strconv.Itoa(getgid()) }))
		user.Set("user", "${UID:-1000}:${GID:-1000}")
	}
	underscored := strings.ReplaceAll(name, "-", "_")
	fixed := func(value string) func() string { return func() string { return value } }
	// An existing Laravel app keeps its own .env: the stack's database gets the name it asks for.
	dbName := underscored
	for _, app := range spec.Apps {
		if app.Mode != "existing" {
			continue
		}
		wanted, kind := "", ""
		switch app.Type {
		case "laravel":
			own, _ := readAppEnv(app.Path)
			wanted, kind = own["DB_DATABASE"], connectionKind(own["DB_CONNECTION"])
		case "node", "nextjs":
			own, _ := ReadNodeEnv(app.Path)
			found, _ := parseDatabaseURL(own["DATABASE_URL"])
			wanted, kind = found.Database, found.Kind
		case "php":
			if isWordPress(app.Path) {
				wanted, kind = wpSettings(wpConfigPath(app.Path))["DB_DATABASE"], "mysql"
			} else {
				own, _ := readEnvFiles(app.Path, symfonyEnvFiles)
				found, _ := parseDatabaseURL(own["DATABASE_URL"])
				wanted, kind = found.Database, found.Kind
			}
		default:
			continue
		}
		if wanted != "" && sameFamily(kind, spec.Database.Type) && !strings.ContainsAny(wanted, "`'\"\\$/ ") {
			dbName = wanted
			break
		}
	}

	// The database
	testSteps := []Step{}           // the tests' own databases, made once the stack runs
	afterCopy := []Step{}           // what the copied data needs (WordPress's new address)
	viteApps := 0                   // Laravel apps with Vite so far: each gets its own port from 5173
	var copyFrom, notCopied *Source // the database an existing app uses now; the same when its data is not copied
	db := spec.Database
	dbService, dbEnv, dbURL := "", &omap.Map{}, ""
	switch db.Type {
	case "postgres", "postgis":
		dbService = "postgres"
		env.Set("POSTGRES_DB", old("POSTGRES_DB", fixed(dbName)))
		env.Set("POSTGRES_USER", old("POSTGRES_USER", fixed(underscored)))
		env.Set("POSTGRES_PASSWORD", old("POSTGRES_PASSWORD", password))
		image := "postgres:" + db.Version
		if db.Type == "postgis" {
			image = "postgis/postgis:" + db.Version
		}
		// Postgres 18 keeps its data one level up (/var/lib/postgresql/18/docker) and wants that folder mounted.
		dataDir := "/var/lib/postgresql/data"
		if major, _ := strconv.Atoi(strings.Split(db.Version, "-")[0]); major >= 18 {
			dataDir = "/var/lib/postgresql"
		}
		services.Set("postgres", omap.New("image", image, "restart", "unless-stopped",
			"environment", omap.New("POSTGRES_DB", "${POSTGRES_DB}", "POSTGRES_USER", "${POSTGRES_USER}", "POSTGRES_PASSWORD", "${POSTGRES_PASSWORD}"),
			"ports", list(fmt.Sprintf("127.0.0.1:%d:5432", db.Port)), "volumes", list("postgres_data:"+dataDir),
			"healthcheck", healthCheck(list("CMD-SHELL", "pg_isready -U $${POSTGRES_USER} -d $${POSTGRES_DB}"))))
		volumes.Set("postgres_data", &omap.Map{})
		dbEnv = omap.New("DB_CONNECTION", "pgsql", "DB_HOST", "postgres", "DB_PORT", "5432", "DB_DATABASE", "${POSTGRES_DB}",
			"DB_USERNAME", "${POSTGRES_USER}", "DB_PASSWORD", "${POSTGRES_PASSWORD}")
		dbURL = "postgres://${POSTGRES_USER}:${POSTGRES_PASSWORD}@postgres:5432/${POSTGRES_DB}"
		if db.Type == "postgis" && plat.Mac && runtime.GOARCH == "arm64" {
			warnings = append(warnings, "The PostGIS images are built for Intel only: on this Mac they run emulated, which works but is slower.")
		}
	case "mysql", "mariadb":
		dbService = db.Type
		env.Set("DB_NAME", old("DB_NAME", fixed(dbName)))
		env.Set("DB_USER", old("DB_USER", fixed(underscored)))
		env.Set("DB_PASSWORD", old("DB_PASSWORD", password))
		env.Set("DB_ROOT_PASSWORD", old("DB_ROOT_PASSWORD", password))
		health := list("CMD-SHELL", "mysqladmin ping -h 127.0.0.1 -p$${MYSQL_ROOT_PASSWORD} --silent")
		connection := "mysql"
		if db.Type == "mariadb" {
			health, connection = list("CMD", "healthcheck.sh", "--connect", "--innodb_initialized"), "mariadb"
		}
		services.Set(dbService, omap.New("image", db.Type+":"+db.Version, "restart", "unless-stopped",
			"environment", omap.New("MYSQL_DATABASE", "${DB_NAME}", "MYSQL_USER", "${DB_USER}", "MYSQL_PASSWORD", "${DB_PASSWORD}",
				"MYSQL_ROOT_PASSWORD", "${DB_ROOT_PASSWORD}"),
			"ports", list(fmt.Sprintf("127.0.0.1:%d:3306", db.Port)), "volumes", list(dbService+"_data:/var/lib/mysql"),
			"healthcheck", healthCheck(health)))
		volumes.Set(dbService+"_data", &omap.Map{})
		dbEnv = omap.New("DB_CONNECTION", connection, "DB_HOST", dbService, "DB_PORT", "3306", "DB_DATABASE", "${DB_NAME}",
			"DB_USERNAME", "${DB_USER}", "DB_PASSWORD", "${DB_PASSWORD}")
		dbURL = "mysql://${DB_USER}:${DB_PASSWORD}@" + dbService + ":3306/${DB_NAME}"
	}

	if spec.Extras["redis"] {
		services.Set("redis", omap.New("image", "redis:8-alpine", "restart", "unless-stopped", "ports", list(fmt.Sprintf("127.0.0.1:%d:6379", extras["redis"].Port)),
			"volumes", list("redis_data:/data"), "healthcheck", healthCheck(list("CMD", "redis-cli", "ping"))))
		volumes.Set("redis_data", &omap.Map{})
	}
	if spec.Extras["mailpit"] {
		services.Set("mailpit", omap.New("image", "axllent/mailpit:latest", "restart", "unless-stopped",
			"ports", list("127.0.0.1:8025:8025", "127.0.0.1:1025:1025")))
	}
	if spec.Extras["minio"] {
		env.Set("MINIO_ROOT_USER", old("MINIO_ROOT_USER", fixed("minio")))
		env.Set("MINIO_ROOT_PASSWORD", old("MINIO_ROOT_PASSWORD", password))
		services.Set("minio", omap.New("image", "minio/minio:latest", "restart", "unless-stopped", "command", "server /data --console-address :9001",
			"environment", omap.New("MINIO_ROOT_USER", "${MINIO_ROOT_USER}", "MINIO_ROOT_PASSWORD", "${MINIO_ROOT_PASSWORD}"),
			"ports", list("127.0.0.1:9000:9000", "127.0.0.1:9001:9001"), "volumes", list("minio_data:/data")))
		volumes.Set("minio_data", &omap.Map{})
	}
	healthy := &omap.Map{}
	for _, service := range []string{dbService, map[bool]string{true: "redis"}[spec.Extras["redis"]]} {
		if service != "" {
			healthy.Set(service, omap.New("condition", "service_healthy"))
		}
	}

	// The apps
	apiPort, apiService := 0, ""
	for _, app := range spec.Apps {
		if app.Type == "laravel" || app.Type == "node" || app.Type == "php" {
			apiPort, apiService = app.Port, app.Service
			break
		}
	}
	hasExpo := slices.ContainsFunc(spec.Apps, func(a App) bool { return a.Type == "expo" })
	explained := map[int]bool{} // busy ports with a warning of their own
	for _, app := range spec.Apps {
		fromInfra := rel(app.Path, infraDir)
		service := app.Service
		switch app.Type {
		case "laravel":
			extra := []string{}
			if app.Mode == "existing" {
				extra = PHPExtensions(app.Path)
			}
			files = append(files, File{Path: filepath.Join(infraDir, "docker", service, "Dockerfile"), Content: dockerfileLaravel(app.Version, extra)})
			// What the app needs to use the stack. A new app gets it all in its own .env (see settings.go); the
			// container's environment has only what an existing app's .env can't know: the hosts, ports and the
			// stack's user.
			wanted := omap.New("APP_URL", fmt.Sprintf("http://localhost:%d", app.Port)).Update(dbEnv)
			if spec.Extras["redis"] {
				wanted.Update(omap.New("REDIS_HOST", "redis", "REDIS_PORT", "6379", "CACHE_STORE", "redis", "QUEUE_CONNECTION", "redis"))
			}
			if spec.Extras["mailpit"] {
				wanted.Update(omap.New("MAIL_MAILER", "smtp", "MAIL_HOST", "mailpit", "MAIL_PORT", "1025"))
			}
			if spec.Extras["minio"] {
				wanted.Update(omap.New("AWS_ENDPOINT", "http://minio:9000", "AWS_USE_PATH_STYLE_ENDPOINT", "true",
					"AWS_ACCESS_KEY_ID", "${MINIO_ROOT_USER}", "AWS_SECRET_ACCESS_KEY", "${MINIO_ROOT_PASSWORD}"))
			}
			appEnv := omap.New("HOME", "/tmp", "PHP_CLI_SERVER_WORKERS", "4")
			mounts := list(fromInfra + ":/app")
			var own map[string]string
			if app.Mode == "existing" {
				var ownFile string
				own, ownFile = readAppEnv(app.Path)
				for _, key := range wanted.Keys() {
					value, _ := wanted.Get(key)
					switch {
					case key == "APP_URL", key == "CACHE_STORE", key == "QUEUE_CONNECTION":
						// the app's own choice stays: Redis is only offered when .env uses it
					case key == "DB_CONNECTION" && sameFamily(connectionKind(own["DB_CONNECTION"]), db.Type):
					case key == "DB_DATABASE" && own["DB_DATABASE"] == resolved(fmt.Sprint(value), env):
					default:
						appEnv.Set(key, value)
					}
				}
				more, extra := ownSettings(app, own, spec, dbService, fromInfra)
				warnings = append(warnings, more...)
				mounts = append(mounts, extra...)
				if dbService != "" && own["DB_DATABASE"] != "" && sameFamily(connectionKind(own["DB_CONNECTION"]), db.Type) {
					if stackName := resolved(map[bool]string{true: "${POSTGRES_DB}", false: "${DB_NAME}"}[dbService == "postgres"], env); stackName != own["DB_DATABASE"] {
						warnings = append(warnings, fmt.Sprintf("infra/.env names the stack's database %s, but the app's .env asks for %s: "+
							"the app won't find its tables. Set the same name in both before the stack is made.", stackName, own["DB_DATABASE"]))
					}
				}
				warnings = append(warnings, collisions(app, appEnv)...)
				if source := sourceOf(own, filepath.Join(app.Path, ownFile)); copyFrom == nil && source != nil && ownFile == ".env" {
					withContainer(source)
					copyFrom = source
				}
			}
			if dbService != "" {
				if name := testDatabase(app.Path, own, db.Type, resolved(map[bool]string{true: "${POSTGRES_DB}", false: "${DB_NAME}"}[dbService == "postgres"], env)); name != "" {
					testSteps = append(testSteps, testDatabaseStep(dbService, db.Type, name))
				}
			}
			base := omap.New("build", omap.New("context", "./docker/"+service), "image", fmt.Sprintf("%s-%s:dev", name, service)).Update(user).
				Update(omap.New("working_dir", "/app", "volumes", mounts, "environment", appEnv))
			// PHP's own server with Laravel's router, which is what `artisan serve` runs; called directly because
			// `artisan serve` hides the settings above from it and the app would read only backend/.env.
			main := base.Clone().Update(omap.New("restart", "unless-stopped",
				"command", list("sh", "-c", fmt.Sprintf("cd public && exec php -S 0.0.0.0:%d "+
					"../vendor/laravel/framework/src/Illuminate/Foundation/resources/server.php", app.Port)),
				"ports", list(fmt.Sprintf("127.0.0.1:%d:%d", app.Port, app.Port))))
			if healthy.Len() > 0 {
				main.Set("depends_on", healthy)
			}
			services.Set(service, main)
			started := omap.New(service, omap.New("condition", "service_started"))
			if spec.Queue {
				services.Set(service+"-queue", base.Clone().Update(omap.New("restart", "unless-stopped", "command", "php artisan queue:work --tries=3", "depends_on", started)))
			}
			if spec.Scheduler {
				services.Set(service+"-scheduler", base.Clone().Update(omap.New("restart", "unless-stopped", "command", "php artisan schedule:work", "depends_on", started)))
			}
			viteService, viteInstall := "", false
			if spec.Vite && (app.Mode == "new" || usesVite(app.Path)) {
				viteService = service + "-vite"
				vitePort := 5173 + viteApps
				viteApps++
				viteVolumes := list(fromInfra + ":/app")
				// node_modules from this computer has Linux builds of esbuild and the rest only on Linux: elsewhere the
				// container keeps its own in a volume.
				viteInstall = app.Mode == "new" || !isDir(filepath.Join(app.Path, "node_modules")) || !plat.Linux
				if !plat.Linux {
					viteVolumes = append(viteVolumes, viteService+"_node_modules:/app/node_modules")
					volumes.Set(viteService+"_node_modules", &omap.Map{})
				}
				// LARAVEL_SAIL: laravel-vite-plugin then listens on 0.0.0.0 and writes http://localhost:PORT to
				// public/hot, which the browser on this computer reaches. init: the plugin removes public/hot on exit.
				services.Set(viteService, omap.New("image", "node:"+nodeVersion(app.Path), "restart", "unless-stopped", "init", true).Update(user).
					Update(omap.New("working_dir", "/app", "command", "npm run dev", "volumes", viteVolumes,
						"environment", omap.New("HOME", "/tmp", "LARAVEL_SAIL", "1", "VITE_PORT", strconv.Itoa(vitePort)),
						"ports", list(fmt.Sprintf("127.0.0.1:%d:%d", vitePort, vitePort)))))
				if portInUse(vitePort) && !plat.Exists(filepath.Join(infraDir, "compose.yaml")) {
					explained[vitePort] = true
					warnings = append(warnings, fmt.Sprintf("Port %d is in use: if it is this project's own `npm run dev`, stop it first (Scripts page); "+
						"from now on the %s container runs Vite.", vitePort, viteService))
				}
			} else if app.Mode == "existing" {
				warnings = append(warnings, staleHot(app)...)
			}
			install := Step{Title: "npm install in " + app.Folder + " (for Vite, in its container)",
				Compose: []string{"run", "--rm", "--no-deps", viteService, "npm", "install"}}
			build := Step{Title: fmt.Sprintf("Build the PHP %s image for %s", app.Version, app.Folder), Compose: []string{"build", service}}
			if app.Mode == "new" {
				pairs := [][2]string{}
				for _, key := range wanted.Keys() {
					value, _ := wanted.Get(key)
					pairs = append(pairs, [2]string{key, resolved(fmt.Sprint(value), env)})
				}
				steps = append(steps, build, Step{Title: fmt.Sprintf("New Laravel app in %s (composer create-project)", app.Folder), IfEmpty: app.Path,
					Compose: []string{"run", "--rm", "--no-deps", service, "composer", "create-project", "--prefer-dist", "laravel/laravel", "."}},
					Step{Title: fmt.Sprintf("The stack's settings in %s/.env (the tests keep phpunit.xml's own)", app.Folder),
						EnvValues: &EnvValues{filepath.Join(app.Path, ".env"), pairs}})
			} else if !isDir(filepath.Join(app.Path, "vendor")) {
				steps = append(steps, build, Step{Title: "composer install in " + app.Folder, Compose: []string{"run", "--rm", "--no-deps", service, "composer", "install"}})
			}
			if viteInstall {
				steps = append(steps, install)
			}
		case "php":
			extra, dir, wordpress, own, path := []string{}, "", false, map[string]string{}, ""
			if app.Mode == "existing" {
				extra, dir, wordpress, path = PHPExtensions(app.Path), docRoot(app.Path), isWordPress(app.Path), sitePath(app.Path)
				own, _ = readEnvFiles(app.Path, symfonyEnvFiles)
			}
			files = append(files, File{Path: filepath.Join(infraDir, "docker", service, "Dockerfile"),
				Content: dockerfilePHPSite(app.Version, extra, dir, dir != "", wordpress, path)})
			appEnv := omap.New("HOME", "/tmp", "PORT", strconv.Itoa(app.Port))
			mysqlFamily := dbService == "mysql" || dbService == "mariadb"
			switch {
			case wordpress && mysqlFamily:
				appEnv.Update(omap.New("WORDPRESS_DB_HOST", dbService, "WORDPRESS_DB_NAME", "${DB_NAME}", "WORDPRESS_DB_USER", "${DB_USER}",
					"WORDPRESS_DB_PASSWORD", "${DB_PASSWORD}", "WP_HOME", fmt.Sprintf("http://localhost:%d%s", app.Port, path)))
				if config := wpConfigPath(app.Path); config != "" {
					steps = append(steps, Step{Title: fmt.Sprintf("wp-config.php in %s reads the database and the address from the container", app.Folder),
						WPConfig: config})
					if source := sourceOf(wpSettings(config), config); copyFrom == nil && source != nil {
						withContainer(source)
						copyFrom = source
					}
				}
				afterCopy = append(afterCopy, Step{Title: fmt.Sprintf("The copied WordPress gets its address http://localhost:%d%s (WP-CLI)", app.Port, path),
					Compose: []string{"exec", "-T", service, "sh", "-c", wpAddress}})
			case own["DATABASE_URL"] != "" && dbURL != "":
				_, from := readEnvFiles(app.Path, symfonyEnvFiles)
				appEnv.Set("DATABASE_URL", doctrineURL(dbURL, own["DATABASE_URL"], db))
				if source := sourceFromURL(own["DATABASE_URL"], from["DATABASE_URL"]); copyFrom == nil && source != nil {
					withContainer(source)
					copyFrom = source
				}
				stackName := resolved(map[bool]string{true: "${POSTGRES_DB}", false: "${DB_NAME}"}[dbService == "postgres"], env)
				if strings.Contains(detect.ReadText(filepath.Join(app.Path, "config", "packages", "doctrine.yaml")), "dbname_suffix") {
					// Doctrine's test settings add _test to the name: the tests get a database of their own.
					testSteps = append(testSteps, testDatabaseStep(dbService, db.Type, stackName+"_test"))
				} else if file := testEnvWith(app.Path, "DATABASE_URL"); file != "" {
					warnings = append(warnings, fmt.Sprintf("%s/%s sets DATABASE_URL for the tests, but in the container the stack's wins: "+
						"tests run there would use the development database.", app.Folder, file))
				}
			case dbService != "":
				for _, key := range dbEnv.Keys() {
					if value, _ := dbEnv.Get(key); key != "DB_CONNECTION" {
						appEnv.Set(key, value)
					}
				}
			}
			entry := omap.New("build", omap.New("context", "./docker/"+service), "image", fmt.Sprintf("%s-%s:dev", name, service)).Update(user).
				Update(omap.New("restart", "unless-stopped", "working_dir", "/app", "volumes", list(fromInfra+":/app"), "environment", appEnv,
					"ports", list(fmt.Sprintf("127.0.0.1:%d:%d", app.Port, app.Port))))
			if healthy.Len() > 0 {
				entry.Set("depends_on", healthy)
			}
			services.Set(service, entry)
			build := Step{Title: fmt.Sprintf("Build the PHP %s image for %s", app.Version, app.Folder), Compose: []string{"build", service}}
			switch {
			case app.Mode == "new":
				files = append(files, File{Path: filepath.Join(app.Path, "index.php"), Content: phpStarter})
			case plat.Exists(filepath.Join(app.Path, "composer.json")) && !isDir(filepath.Join(app.Path, "vendor")):
				steps = append(steps, build, Step{Title: "composer install in " + app.Folder, Compose: []string{"run", "--rm", "--no-deps", service, "composer", "install"}})
			}
		case "nextjs", "node":
			appEnv := omap.New("HOME", "/tmp", "PORT", strconv.Itoa(app.Port))
			command := "npm run dev"
			var own map[string]string
			if app.Mode == "existing" {
				var from map[string]string
				own, from = ReadNodeEnv(app.Path)
				if source := sourceFromURL(own["DATABASE_URL"], from["DATABASE_URL"]); copyFrom == nil && source != nil {
					withContainer(source)
					copyFrom = source
				}
				if file := testEnvWith(app.Path, "DATABASE_URL"); file != "" && dbURL != "" {
					warnings = append(warnings, fmt.Sprintf("%s/%s sets DATABASE_URL for the tests, but in the container the stack's wins: "+
						"tests run there would use the development database.", app.Folder, file))
				}
			}
			if app.Type == "nextjs" {
				appEnv.Set("WATCHPACK_POLLING", "true")
				if apiPort != 0 {
					appEnv.Update(omap.New("NEXT_PUBLIC_API_URL", fmt.Sprintf("http://localhost:%d", apiPort), "API_INTERNAL_URL", fmt.Sprintf("http://%s:%d", apiService, apiPort)))
				}
				command = fmt.Sprintf("npm run dev -- --hostname 0.0.0.0 --port %d", app.Port)
				if own["DATABASE_URL"] != "" && dbURL != "" { // an existing Next.js app with its own database (Prisma, say)
					appEnv.Set("DATABASE_URL", dbURL)
				}
				if _, ok := parseRedisURL(own["REDIS_URL"]); ok && spec.Extras["redis"] {
					appEnv.Set("REDIS_URL", "redis://redis:6379")
				}
			} else {
				appEnv.Set("HOST", "0.0.0.0")
				// An existing app gets only what its own env files name: a front end without a database gets none.
				if dbURL != "" && (app.Mode == "new" || own["DATABASE_URL"] != "") {
					appEnv.Set("DATABASE_URL", dbURL)
				}
				if spec.Extras["redis"] && (app.Mode == "new" || own["REDIS_URL"] != "") {
					appEnv.Set("REDIS_URL", "redis://redis:6379")
				}
			}
			nodeMounts := list(fromInfra + ":/app")
			if app.Mode == "existing" {
				command = nodeCommand(app.Type, app.Path, app.Port)
				if !plat.Linux { // the computer's node_modules has no Linux builds of esbuild, sharp and the rest
					nodeMounts = append(nodeMounts, service+"_node_modules:/app/node_modules")
					volumes.Set(service+"_node_modules", &omap.Map{})
				}
			}
			entry := omap.New("image", "node:"+app.Version, "restart", "unless-stopped").Update(user).Update(omap.New("working_dir", "/app",
				"command", command, "volumes", nodeMounts, "environment", appEnv, "ports", list(fmt.Sprintf("127.0.0.1:%d:%d", app.Port, app.Port))))
			if healthy.Len() > 0 && (app.Type == "node" && app.Mode == "new" || hasKey(appEnv, "DATABASE_URL") || hasKey(appEnv, "REDIS_URL")) {
				entry.Set("depends_on", healthy)
			}
			services.Set(service, entry)
			switch {
			case app.Mode == "new" && app.Type == "nextjs":
				// create-next-app also wants to write next to the app's folder, which in the container is / (root
				// only): it works in /tmp/app, the same folder mounted a second time.
				steps = append(steps, Step{Title: fmt.Sprintf("New Next.js app in %s (create-next-app)", app.Folder), IfEmpty: app.Path,
					Compose: []string{"run", "--rm", "--no-deps", "-v", app.Path + ":/tmp/app", "-w", "/tmp/app", service, "npx", "--yes", "create-next-app@latest", ".", "--yes"}})
			case app.Mode == "new":
				// `npm init` alone leaves nothing to run: a small server answers, to be replaced by the real app.
				pkg, _ := omap.Indent(omap.New("name", filepath.Base(app.Path), "version", "0.1.0", "private", true,
					"scripts", omap.New("dev", "node --watch index.js", "start", "node index.js")))
				files = append(files, File{Path: filepath.Join(app.Path, "package.json"), Content: pkg + "\n"},
					File{Path: filepath.Join(app.Path, "index.js"), Content: nodeStarter})
			case !isDir(filepath.Join(app.Path, "node_modules")) || !plat.Linux:
				steps = append(steps, Step{Title: "npm install in " + app.Folder, Compose: []string{"run", "--rm", "--no-deps", service, "npm", "install"}})
			}
		case "expo":
			npx := which("npx")
			if npx == "" {
				warnings = append(warnings, "Node.js is needed on this computer for the React Native app (Metro runs here and serves "+
					"the phone): install it, then press Preview again.")
			}
			if app.Mode == "new" {
				steps = append(steps, Step{Title: fmt.Sprintf("New React Native app in %s (create-expo-app)", app.Folder), IfEmpty: app.Path,
					Argv: []string{orText(npx, "npx"), "--yes", "create-expo-app@latest", app.Folder, "--yes"}, Cwd: root})
			} else if !isDir(filepath.Join(app.Path, "node_modules")) {
				manager := detect.PackageManager(app.Path, root, detect.ReadJSON(filepath.Join(app.Path, "package.json")))
				steps = append(steps, Step{Title: fmt.Sprintf("%s install in %s", manager, app.Folder), Argv: []string{orText(which(manager), manager), "install"}, Cwd: app.Path})
			}
			bare := app.Mode == "existing" && !isExpo(app.Path) // its settings and app id live in android/ and ios/
			if apiPort != 0 && !bare {
				steps = append(steps, Step{Title: fmt.Sprintf("API address for the app (%s/.env)", app.Folder),
					EnvKey: &EnvKey{filepath.Join(app.Path, ".env"), "EXPO_PUBLIC_API_URL", fmt.Sprintf("http://localhost:%d", apiPort)}})
			}
			if spec.Phone.AppID != "" && !bare {
				steps = append(steps, Step{Title: fmt.Sprintf("App id %s in %s/app.json", spec.Phone.AppID, app.Folder),
					AppID: &AppIDStep{filepath.Join(app.Path, "app.json"), spec.Phone.AppID}})
			}
		}
	}

	// The stack's own files
	if services.Len() > 0 {
		stack := omap.New("name", name, "services", services)
		if volumes.Len() > 0 {
			stack.Set("volumes", volumes)
		}
		header := fmt.Sprintf("# %s: the local stack, made by Ervin Dev Tools' project setup. It is a plain Docker Compose file:\n"+
			"#   docker compose up -d      start (from this folder)\n"+
			"#   docker compose stop       stop; the data in the volumes is kept\n"+
			"# The settings under environment: win over the apps' own .env files.\n"+
			"# Passwords are in .env next to this file (not committed: see .gitignore).\n", name)
		files = append(files, File{Path: filepath.Join(infraDir, "compose.yaml"), Content: header + ToYAML(stack, 0) + "\n"})
		var envText, example strings.Builder
		envText.WriteString("# Local passwords and settings for compose.yaml. Keep this file out of git.\n")
		example.WriteString("# Copy to .env and fill in the passwords.\n")
		for _, key := range env.Keys() {
			value, _ := env.Get(key)
			envText.WriteString(fmt.Sprintf("%s=%s\n", key, value))
			if strings.Contains(key, "PASSWORD") {
				example.WriteString(key + "=\n")
			} else {
				example.WriteString(fmt.Sprintf("%s=%s\n", key, value))
			}
		}
		files = append(files, File{Path: filepath.Join(infraDir, ".env"), Content: envText.String(), Secret: true},
			File{Path: filepath.Join(infraDir, ".env.example"), Content: example.String()},
			File{Path: filepath.Join(infraDir, ".gitignore"), Content: ".env\n*.bak\n"})
		steps = append(steps, Step{Title: "Start the stack (docker compose up)", Compose: []string{"up", "-d", "--build", "--wait", "--remove-orphans"}})
		switch {
		case dbService == "":
		case !db.Copy:
			if copyFrom != nil && sameFamily(copyFrom.Kind, db.Type) && (copyFrom.Container != "" || portInUse(copyFrom.Port)) {
				notCopied = copyFrom
			}
		case copyFrom == nil:
			warnings = append(warnings, "Nothing to copy the data from: no existing app's .env names a database on this computer. "+
				"The database in the container starts empty.")
		case !sameFamily(copyFrom.Kind, db.Type):
			warnings = append(warnings, fmt.Sprintf("The data can't be copied from %s into %s: choose %s here to copy it, "+
				"or leave the copy out.", copyFrom.Title(), databases[db.Type].Title, map[string]string{"mysql": "MySQL", "mariadb": "MariaDB", "postgres": "PostgreSQL"}[copyFrom.Kind]))
		default:
			if copyFrom.Kind != db.Type && copyFrom.Kind != "postgres" {
				warnings = append(warnings, fmt.Sprintf("The data comes from %s into %s: most dumps load, but if this one fails, "+
					"choose the same kind of database here.", copyFrom.Title(), databases[db.Type].Title))
			}
			if copyFrom.Container == "" && !portInUse(copyFrom.Port) {
				warnings = append(warnings, fmt.Sprintf("Nothing answers on port %d now: start %s before Create, or leave the copy out.",
					copyFrom.Port, copyFrom.Title()))
			}
			copy := copyStep(*copyFrom, db, dbService)
			title := fmt.Sprintf("Copy the data from %s (only while the %s database has no tables)", copyFrom.Title(), dbService)
			if copyFrom.Container != "" {
				title = fmt.Sprintf("Copy the data from %s: started for the copy, then stopped again (only while the %s database has no tables)",
					copyFrom.Title(), dbService)
			}
			steps = append(steps, Step{Title: title, Copy: &copy})
		}
		steps = append(steps, testSteps...)
		steps = append(steps, afterCopy...)
		for _, app := range spec.Apps {
			if app.Type == "laravel" && app.Mode == "new" && dbService != "" {
				steps = append(steps, Step{Title: fmt.Sprintf("Laravel's tables in the %s database (artisan migrate)", databases[db.Type].Title),
					Compose: []string{"exec", "-T", app.Service, "php", "artisan", "migrate", "--force"}})
			}
		}
	}

	// The project's own settings for this tool
	tunnelSet := map[int]bool{}
	for _, app := range spec.Apps {
		if app.Type == "laravel" || app.Type == "php" || app.Type == "node" || app.Type == "nextjs" {
			tunnelSet[app.Port] = true
		}
	}
	if hasExpo {
		tunnelSet[8081] = true
	}
	if spec.Extras["mailpit"] {
		tunnelSet[8025] = true
	}
	tunnels := []int{}
	for port := range tunnelSet {
		tunnels = append(tunnels, port)
	}
	slices.Sort(tunnels)
	edt := omap.New("name", name, "containers", omap.New("compose_dirs", list(spec.Infra)))
	if hasExpo {
		mobile := omap.New("tunnels", tunnels)
		if spec.Phone.AppID != "" {
			mobile.Set("app_id", spec.Phone.AppID)
		}
		if apiService != "" {
			mobile.Set("needs_service", apiService)
		}
		edt.Set("mobile", mobile)
	}
	links := []any{}
	for _, app := range spec.Apps {
		if app.Type == "laravel" || app.Type == "php" || app.Type == "node" || app.Type == "nextjs" {
			label := fmt.Sprintf("%s (%s)", apps[app.Type].Title, app.Folder)
			if app.Folder == "." {
				label = apps[app.Type].Title
			}
			url := fmt.Sprintf("http://localhost:%d", app.Port)
			if app.Type == "php" && app.Mode == "existing" && isWordPress(app.Path) {
				url += sitePath(app.Path) // WordPress sends the others there
			}
			links = append(links, omap.New("label", label, "url", url))
		}
	}
	if spec.Extras["mailpit"] {
		links = append(links, omap.New("label", "Mailpit: every e-mail the apps send", "url", "http://localhost:8025"))
	}
	if spec.Extras["minio"] {
		links = append(links, omap.New("label", "MinIO console", "url", "http://localhost:9001"))
	}
	if len(links) > 0 {
		edt.Set("links", links)
	}
	settings, _ := omap.Indent(edt)
	files = append(files, File{Path: filepath.Join(root, ".edt.json"), Content: settings + "\n"})

	// What is already there
	composeFile := filepath.Join(infraDir, "compose.yaml")
	for i := range files {
		files[i].Exists = plat.Exists(files[i].Path)
		files[i].Rel = rel(files[i].Path, root)
		// The stack's own files (compose.yaml, the Dockerfiles), when this setup made them: .env keeps the
		// passwords and .edt.json may have the user's own changes, so those stay.
		files[i].Replace = spec.Rewrite && files[i].Exists && strings.HasPrefix(files[i].Path, infraDir+string(filepath.Separator)) &&
			madeHere(files[i].Path)
	}
	for _, file := range files {
		if file.Exists && !file.Replace && file.Rel == rel(composeFile, root) {
			warnings = append(warnings, file.Rel+" already exists and is kept as it is: the stack in it is used, not the one above.")
		}
	}
	for _, other := range detect.ComposeNames {
		if path := filepath.Join(infraDir, other); other != "compose.yaml" && plat.Exists(path) {
			warnings = append(warnings, rel(path, root)+" is already there; Compose would read it instead of compose.yaml. Rename or merge one of them.")
		}
	}
	engine := getEngine(false)
	ownRunning := map[int]bool{}
	if plat.Exists(composeFile) && engine.OK {
		if states, _ := compose.Ps(infraDir); slices.ContainsFunc(stateList(states), func(s compose.State) bool { return s.State == "running" }) {
			data, _ := compose.Config(infraDir)
			for _, service := range compose.Services(data) {
				for _, port := range service.Ports {
					ownRunning[port.Published] = true
				}
			}
		}
	}
	taken := []int{}
	keptStack := plat.Exists(composeFile) && !spec.Rewrite // its own ports run, not the ones above
	for _, key := range services.Keys() {
		if keptStack {
			break
		}
		service, _ := services.Get(key)
		ports, _ := service.(*omap.Map).Get("ports")
		portList, _ := ports.([]any)
		for _, port := range portList {
			parts := strings.Split(fmt.Sprint(port), ":")
			number, _ := strconv.Atoi(parts[len(parts)-2])
			if !ownRunning[number] && portInUse(number) && !slices.Contains(taken, number) && !explained[number] {
				taken = append(taken, number)
			}
		}
	}
	if len(taken) > 0 {
		slices.Sort(taken)
		words := []string{}
		for _, port := range taken {
			words = append(words, strconv.Itoa(port))
		}
		warnings = append(warnings, "Already in use on this computer: port "+strings.Join(words, ", ")+
			". If it is another project's container, stop that one first; or change the port here.")
	}
	if len(steps) > 0 && !engine.OK && slices.ContainsFunc(steps, func(s Step) bool { return s.Compose != nil }) {
		warnings = append(warnings, "No container engine answers: "+engine.Detail)
	}
	var tables []string // how the run asks whether the stack's database has tables
	if dbService != "" {
		tables = copyStep(Source{Kind: map[bool]string{true: "postgres", false: "mysql"}[dbService == "postgres"]}, db, dbService).Tables
	}
	return Result{Spec: spec, Root: root, InfraDir: infraDir, Files: files, Steps: steps, Warnings: warnings, Phone: spec.Phone,
		Source: notCopied, Tables: tables}
}

func stateList(states map[string]compose.State) []compose.State {
	found := []compose.State{}
	for _, state := range states {
		found = append(found, state)
	}
	return found
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func orText(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func hasKey(m *omap.Map, key string) bool { _, ok := m.Get(key); return ok }

// madeHere: a file this setup wrote (its first line says so), so writing it again loses nothing of the user's.
func madeHere(path string) bool {
	first, _, _ := strings.Cut(detect.ReadText(path), "\n")
	return strings.Contains(first, "made by Ervin Dev Tools") || strings.HasPrefix(first, "# PHP ") && strings.Contains(first, "for Laravel")
}

// Plan checks a form and makes its files and steps.
func Plan(raw any, root string) (Result, error) {
	spec, err := Validate(raw, root)
	if err != nil {
		return Result{}, err
	}
	infraDir, _ := inside(root, spec.Infra)
	return Build(spec, root, detect.ParseEnv(detect.ReadText(filepath.Join(infraDir, ".env")))), nil
}

var passwordLine = regexp.MustCompile(`(?m)^([A-Z_]*PASSWORD[A-Z_]*)=.*$`)

// Public is what the page sees: the files with their text (but never the .env with the passwords) and the steps.
func Public(result Result) map[string]any {
	files := []map[string]any{}
	for _, file := range result.Files {
		content := file.Content
		if file.Secret {
			content = passwordLine.ReplaceAllString(content, "${1}=••••••••")
		}
		files = append(files, map[string]any{"path": file.Rel, "content": content, "exists": file.Exists, "replace": file.Replace})
	}
	steps := []map[string]any{}
	for _, step := range result.Steps {
		var command, where string
		switch {
		case step.Compose != nil:
			command, where = "docker compose "+strings.Join(step.Compose, " "), rel(result.InfraDir, result.Root)
		case step.Argv != nil:
			command = strings.Join(append([]string{filepath.Base(step.Argv[0])}, step.Argv[1:]...), " ")
			where = rel(step.Cwd, result.Root)
		case step.EnvValues != nil:
			shown := []string{}
			for _, pair := range step.EnvValues.Values {
				value := pair[1]
				if strings.Contains(pair[0], "PASSWORD") || strings.Contains(pair[0], "SECRET") {
					value = "••••••••"
				}
				shown = append(shown, pair[0]+"="+value)
			}
			command = strings.Join(shown, " ")
			where = rel(filepath.Dir(step.EnvValues.Path), result.Root)
		case step.WPConfig != "":
			command = "DB_NAME, DB_USER, DB_PASSWORD, DB_HOST: getenv('WORDPRESS_…') ?: the old value; WP_HOME and WP_SITEURL from getenv('WP_HOME')"
			where = rel(filepath.Dir(step.WPConfig), result.Root)
		case step.Copy != nil:
			command = fmt.Sprintf("docker %s | docker compose %s", strings.Join(step.Copy.Dump, " "), strings.Join(step.Copy.Load, " "))
			where = rel(result.InfraDir, result.Root)
		case step.EnvKey != nil:
			command = fmt.Sprintf("%s=%s (added only when the key is missing)", step.EnvKey.Key, step.EnvKey.Value)
			where = rel(filepath.Dir(step.EnvKey.Path), result.Root)
		default:
			command = fmt.Sprintf("expo.android.package and expo.ios.bundleIdentifier = %s (only when not set)", step.AppID.Value)
			where = rel(filepath.Dir(step.AppID.Path), result.Root)
		}
		steps = append(steps, map[string]any{"title": step.Title, "command": command, "where": where})
	}
	return map[string]any{"files": files, "steps": steps, "warnings": result.Warnings, "phone": result.Phone,
		"can_create": !slices.ContainsFunc(result.Warnings, blocking)}
}

// blocking is a warning that stops Create.
func blocking(warning string) bool {
	return strings.HasPrefix(warning, "No container engine") || strings.HasPrefix(warning, "Node.js is needed")
}

// Running a plan (as a job) ------------------------------------------------------------------------------------------

// out is where a run reports its steps: the job's log.
var out io.Writer = os.Stdout

func say(text string) { fmt.Fprintln(out, text) }

func writeFiles(result Result) error {
	for _, file := range result.Files {
		if file.Replace {
			if err := os.Rename(file.Path, file.Path+".bak"); err != nil {
				return err
			}
		} else if plat.Exists(file.Path) {
			say("  = " + file.Rel + " (already there, kept)")
			continue
		}
		if err := os.MkdirAll(filepath.Dir(file.Path), 0o755); err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if file.Secret {
			mode = 0o600 // the passwords: this user only
		}
		handle, err := os.OpenFile(file.Path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if err != nil {
			return err
		}
		_, err = handle.WriteString(file.Content)
		if closeErr := handle.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return err
		}
		if file.Replace {
			say("  ~ " + file.Rel + " (written again; the old one is " + file.Rel + ".bak)")
		} else {
			say("  + " + file.Rel)
		}
	}
	for _, app := range result.Spec.Apps {
		if apps[app.Type].Runs == "container" {
			_ = os.MkdirAll(app.Path, 0o755) // the container mounts it; the installer fills it
		}
	}
	return nil
}

// SetEnvKey adds key=value to an .env file unless the key is there.
func SetEnvKey(path, key, value string) (bool, error) {
	text := ""
	if plat.Exists(path) {
		text = detect.ReadText(path)
	}
	if regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(key) + `\s*=`).MatchString(text) {
		return false, nil
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return false, err
	}
	defer file.Close()
	if text != "" && !strings.HasSuffix(text, "\n") {
		text = "\n"
	} else {
		text = ""
	}
	_, err = file.WriteString(text + key + "=" + value + "\n")
	return err == nil, err
}

// SetAppID sets expo.android.package and expo.ios.bundleIdentifier in app.json where they are missing; the rest
// of the file keeps its order.
func SetAppID(path, appID string) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return false, nil
	}
	parsed, err := omap.Parse(data)
	if err != nil {
		return false, nil
	}
	top, ok := parsed.(*omap.Map)
	if !ok {
		return false, nil
	}
	found, _ := top.Get("expo")
	expo, ok := found.(*omap.Map)
	if !ok {
		return false, nil
	}
	changed := false
	for _, part := range [][2]string{{"android", "package"}, {"ios", "bundleIdentifier"}} {
		section, _ := expo.Get(part[0])
		inner, ok := section.(*omap.Map)
		if !ok {
			inner = &omap.Map{}
		}
		if value, _ := inner.Get(part[1]); value == nil || value == "" {
			inner.Set(part[1], appID)
			expo.Set(part[0], inner)
			changed = true
		}
	}
	if !changed {
		return false, nil
	}
	text, err := omap.Indent(top)
	if err != nil {
		return false, err
	}
	return true, os.WriteFile(path, []byte(text+"\n"), 0o644)
}

// Run writes the files and runs the steps, printing each for the log.
func Run(result Result) int {
	total := len(result.Steps) + 1
	say(fmt.Sprintf("── 1/%d Files", total))
	if err := writeFiles(result); err != nil {
		say("✗ " + err.Error())
		return 1
	}
	for i, step := range result.Steps {
		say(fmt.Sprintf("\n── %d/%d %s", i+2, total, step.Title))
		if step.IfEmpty != "" && hasFiles(step.IfEmpty) {
			say("  skipped: the folder already has files (made by an earlier run?)")
			continue
		}
		if step.EnvValues != nil {
			changed, err := SetEnvValues(step.EnvValues.Path, step.EnvValues.Values)
			if err != nil {
				say("✗ " + err.Error())
				return 1
			}
			say(fmt.Sprintf("  %d line(s) set", changed))
			continue
		}
		if step.WPConfig != "" {
			changed, err := patchWPConfig(step.WPConfig)
			if err != nil {
				say("✗ " + err.Error())
				return 1
			}
			if changed == 0 {
				say("  it reads them already")
			} else {
				say(fmt.Sprintf("  %d setting(s) changed; the old file is wp-config.php.bak", changed))
			}
			continue
		}
		if step.Copy != nil {
			if code := runCopy(*step.Copy, result.InfraDir); code != 0 {
				return code
			}
			continue
		}
		if step.EnvKey != nil {
			done, err := SetEnvKey(step.EnvKey.Path, step.EnvKey.Key, step.EnvKey.Value)
			switch {
			case err != nil:
				say("✗ " + err.Error())
				return 1
			case done:
				say("  added")
			default:
				say("  already set, kept")
			}
			continue
		}
		if step.AppID != nil {
			done, err := SetAppID(step.AppID.Path, step.AppID.Value)
			switch {
			case err != nil:
				say("✗ " + err.Error())
				return 1
			case done:
				say("  set")
			default:
				say("  already set (or no app.json), kept")
			}
			continue
		}
		argv, cwd := step.Argv, step.Cwd
		if step.Compose != nil {
			argv, cwd = compose.Argv(step.Compose...), result.InfraDir
		}
		say("$ " + strings.Join(argv, " "))
		code, err := call(argv, cwd)
		if err != nil {
			say(fmt.Sprintf("✗ could not start %s: %s", argv[0], err))
			return 1
		}
		if code != 0 {
			say(fmt.Sprintf("\n✗ This step failed (exit code %d). The files written so far are kept: fix what the lines above "+
				"say, then press Create again; finished steps are skipped or harmless to repeat.", code))
			return code
		}
	}
	say("\n✓ Done.")
	if hint := emptyDatabaseHint(result); hint != "" {
		say(hint)
	}
	switch result.Phone.Target {
	case "android":
		say("Next: Phone & emulator → Connect phone (or start an emulator there). The app reaches the API as localhost.")
	case "ios":
		say("Next: Phone & emulator → boot a Simulator, then run the app there.")
	}
	return 0
}

// RunFile runs a plan written by the page, then deletes it: it holds the new passwords, which are in infra/.env now.
func RunFile(path string) int {
	defer os.Remove(path)
	data, err := os.ReadFile(path)
	if err != nil {
		say("✗ " + err.Error())
		return 1
	}
	var result Result
	if err := json.Unmarshal(data, &result); err != nil {
		say("✗ " + err.Error())
		return 1
	}
	return Run(result)
}

// call runs one step with the job's output; the error is for a command that could not start.
func call(argv []string, dir string) (int, error) {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = out, out
	plat.HideWindow(cmd)
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return max(1, exit.ExitCode()), nil
	}
	if err != nil {
		return 0, err
	}
	return 0, nil
}
