package blueprint

// A project that already exists: what its own files say it needs. An existing Laravel app's composer.json gives the
// PHP version and the extensions, its .env the database, Redis, mail and the queue; a database it uses on this
// computer can be copied into the stack's own (mysqldump or pg_dump from the database's official image, loaded with
// the client in the stack's container). A bare React Native app keeps its app id in android/.

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ahmedturbe/ervin-dev-tools/internal/compose"
	"github.com/ahmedturbe/ervin-dev-tools/internal/detect"
	"github.com/ahmedturbe/ervin-dev-tools/internal/omap"
	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
)

// serverVersion is the version a MySQL or MariaDB server on this computer gives in its greeting ("" when none
// answers). A hook for tests.
var serverVersion = mysqlGreeting

// mysqlGreeting reads the first packet a MySQL server sends to every client, before any login: after the packet
// header and the protocol number comes the server's version, ended by a zero byte.
func mysqlGreeting(port int) string {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 500*time.Millisecond)
	if err != nil {
		return ""
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	data := make([]byte, 128)
	n, _ := io.ReadAtLeast(conn, data, 6)
	if n < 6 || data[4] != 10 {
		return ""
	}
	end := slices.Index(data[5:n], 0)
	if end < 0 {
		return ""
	}
	return string(data[5 : 5+end])
}

// Composer's version constraints ------------------------------------------------------------------------------------

var versionPart = regexp.MustCompile(`^v?(\d+)(?:\.(\d+|\*))?(?:\.(\d+|\*))?`)

// parseVersion is a version's numbers; a missing or * part is -1.
func parseVersion(text string) ([3]int, int, bool) {
	match := versionPart.FindStringSubmatch(strings.TrimSpace(text))
	if match == nil {
		return [3]int{}, 0, false
	}
	parts, given := [3]int{-1, -1, -1}, 0
	for i := 0; i < 3; i++ {
		if n, err := strconv.Atoi(match[i+1]); err == nil {
			parts[i] = n
			given = i + 1
		}
	}
	return parts, given, true
}

func compareVersions(a, b [3]int) int {
	for i := 0; i < 3; i++ {
		x, y := max(a[i], 0), max(b[i], 0)
		if x != y {
			return x - y
		}
	}
	return 0
}

// fits says whether a version is allowed by one constraint term (^8.3, ~8.4.28, >=8.2, 8.4.*, 8.3…). A term it
// can't read allows everything: the choice is then the default one.
func fits(term string, version [3]int) bool {
	term = strings.TrimSpace(strings.Split(term, "@")[0])
	op := ""
	for _, candidate := range []string{">=", "<=", "!=", "==", ">", "<", "=", "^", "~"} {
		if strings.HasPrefix(term, candidate) {
			op, term = candidate, strings.TrimSpace(term[len(candidate):])
			break
		}
	}
	if term == "*" || term == "" {
		return true
	}
	bound, given, ok := parseVersion(term)
	if !ok {
		return true
	}
	low := [3]int{max(bound[0], 0), max(bound[1], 0), max(bound[2], 0)}
	cmp := compareVersions(version, low)
	switch op {
	case ">=":
		return cmp >= 0
	case ">":
		return cmp > 0
	case "<":
		return cmp < 0
	case "<=":
		return cmp <= 0
	case "!=":
		return cmp != 0
	case "^":
		upper := [3]int{low[0] + 1, 0, 0}
		if low[0] == 0 {
			upper = [3]int{0, low[1] + 1, 0}
		}
		return cmp >= 0 && compareVersions(version, upper) < 0
	case "~":
		upper := [3]int{low[0] + 1, 0, 0}
		if given >= 3 {
			upper = [3]int{low[0], low[1] + 1, 0}
		}
		return cmp >= 0 && compareVersions(version, upper) < 0
	}
	// 8.4, 8.4.*, =8.4.1: the parts given must match
	for i := 0; i < given; i++ {
		if bound[i] >= 0 && bound[i] != version[i] {
			return false
		}
	}
	return true
}

// Allows says whether a Composer constraint (alternatives with ||, terms joined by spaces or commas) allows a
// minor version such as 8.4: its newest patch release is what the image brings.
func Allows(constraint, minor string) bool {
	version, _, ok := parseVersion(minor)
	if !ok {
		return false
	}
	version[2] = 999
	for _, alternative := range regexp.MustCompile(`\|\|?`).Split(constraint, -1) {
		alternative = strings.TrimSpace(alternative)
		if alternative == "" {
			continue
		}
		all := true
		for _, term := range strings.FieldsFunc(alternative, func(r rune) bool { return r == ' ' || r == ',' }) {
			if !fits(term, version) {
				all = false
				break
			}
		}
		if all {
			return true
		}
	}
	return false
}

// What an existing Laravel app needs -------------------------------------------------------------------------------

// phpConstraint is the PHP version the app asks for: composer.json's config.platform.php wins over require.php.
func phpConstraint(folder string) string {
	composer := detect.ReadJSON(filepath.Join(folder, "composer.json"))
	if platform, ok := object(object(composer["config"])["platform"])["php"].(string); ok && platform != "" {
		return platform
	}
	value, _ := object(composer["require"])["php"].(string)
	return value
}

// fitPHP is the first offered PHP version (in the form's order) the constraint allows; "" when none does.
func fitPHP(constraint string) string {
	if strings.TrimSpace(constraint) == "" {
		return firstVersion("laravel")
	}
	for _, version := range apps["laravel"].Versions {
		if Allows(constraint, version) {
			return version
		}
	}
	return ""
}

// baseExtensions are installed in every Laravel image (see dockerfileLaravel); builtInExtensions come with the
// official PHP image.
var (
	baseExtensions    = []string{"pdo_pgsql", "pdo_mysql", "redis", "pcntl", "intl", "zip", "bcmath", "gd", "exif", "opcache"}
	builtInExtensions = []string{"core", "ctype", "curl", "date", "dom", "fileinfo", "filter", "hash", "iconv", "json", "libxml",
		"mbstring", "mysqlnd", "openssl", "pcre", "pdo", "pdo_sqlite", "phar", "posix", "random", "readline", "reflection",
		"session", "simplexml", "sodium", "spl", "sqlite3", "standard", "tokenizer", "xml", "xmlreader", "xmlwriter", "zlib"}
	extensionName = regexp.MustCompile(`^[a-z0-9_]+$`)
)

// PHPExtensions are the ext-* the app and its packages require (composer.json and composer.lock) that the image
// doesn't have yet.
func PHPExtensions(folder string) []string {
	requires := []map[string]any{object(detect.ReadJSON(filepath.Join(folder, "composer.json"))["require"])}
	lock := detect.ReadJSON(filepath.Join(folder, "composer.lock"))
	for _, key := range []string{"packages", "packages-dev"} {
		list, _ := lock[key].([]any)
		for _, item := range list {
			requires = append(requires, object(object(item)["require"]))
		}
	}
	requires = append(requires, object(lock["platform"]), object(lock["platform-dev"]))
	found := []string{}
	for _, require := range requires {
		for name := range require {
			if !strings.HasPrefix(name, "ext-") {
				continue
			}
			ext := strings.ReplaceAll(strings.ToLower(strings.TrimPrefix(name, "ext-")), "-", "_")
			if ext == "zend_opcache" {
				ext = "opcache"
			}
			if extensionName.MatchString(ext) && !slices.Contains(baseExtensions, ext) && !slices.Contains(builtInExtensions, ext) &&
				!slices.Contains(found, ext) {
				found = append(found, ext)
			}
		}
	}
	slices.Sort(found)
	return found
}

// readAppEnv is the app's .env, or its .env.example when there is no .env, and the name of the file read.
func readAppEnv(folder string) (map[string]string, string) {
	for _, name := range []string{".env", ".env.example"} {
		if path := filepath.Join(folder, name); plat.Exists(path) {
			return detect.ParseEnv(detect.ReadText(path)), name
		}
	}
	return nil, ""
}

// Source is the database an existing app uses on this computer now.
type Source struct {
	Kind     string `json:"kind"` // mysql, mariadb or postgres
	Port     int    `json:"port"`
	Database string `json:"database"`
	User     string `json:"user"`
	Version  string `json:"version,omitempty"` // the server's own, when it answers
	EnvFile  string `json:"env_file"`          // its password is read from here when the copy runs, never kept
	URLKey   string `json:"url_key,omitempty"` // the password is in this URL of EnvFile (DATABASE_URL), not in DB_PASSWORD
	// A stopped container that publishes the port: the copy starts it, and stops it again afterwards.
	Container string `json:"container,omitempty"`
	Image     string `json:"image,omitempty"`
}

// serverNumber is the version number in a server's greeting: "8.0.46-0ubuntu…" is 8.0.46, and the "5.5.5-" older
// MariaDB servers put first is left out.
func serverNumber(greeting string) string {
	return strings.SplitN(strings.TrimPrefix(greeting, "5.5.5-"), "-", 2)[0]
}

func (s Source) Title() string {
	title := map[string]string{"mysql": "MySQL", "mariadb": "MariaDB", "postgres": "PostgreSQL"}[s.Kind]
	if s.Version != "" {
		title += " " + serverNumber(s.Version)
	}
	if s.Container != "" {
		return fmt.Sprintf("%s in the stopped container %s (port %d), database %s", title, s.Container, s.Port, s.Database)
	}
	return fmt.Sprintf("%s on this computer (port %d), database %s", title, s.Port, s.Database)
}

// Hooks for tests: the containers of the engine, whatever this computer has.
var (
	containerOnPort = stoppedContainerOnPort
	stackPorts      = publishedPorts
)

// Stopped is a container that is not running and publishes a port of this computer.
type Stopped struct{ Name, Image string }

// stoppedContainerOnPort is the stopped container that would take a port on this computer when started (a
// database kept in a container of its own, say). A stopped container publishes nothing, so its settings are read.
func stoppedContainerOnPort(port int) *Stopped {
	engine := getEngine(false)
	if !engine.OK {
		return nil
	}
	ids, err := exec.Command(engine.Argv[0], append(engine.Argv[1:], "ps", "-a", "-q", "--filter", "status=exited", "--filter", "status=created")...).Output()
	if err != nil || len(strings.Fields(string(ids))) == 0 {
		return nil
	}
	args := append(append(engine.Argv[1:], "inspect", "--format", "{{.Name}}\t{{.Config.Image}}\t{{json .HostConfig.PortBindings}}"), strings.Fields(string(ids))...)
	lines, err := exec.Command(engine.Argv[0], args...).Output()
	if err != nil {
		return nil
	}
	for _, line := range strings.Split(string(lines), "\n") {
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) < 3 {
			continue
		}
		var bindings map[string][]struct{ HostIp, HostPort string }
		_ = json.Unmarshal([]byte(parts[2]), &bindings)
		for _, list := range bindings {
			for _, binding := range list {
				if binding.HostPort == strconv.Itoa(port) {
					return &Stopped{strings.TrimPrefix(parts[0], "/"), parts[1]}
				}
			}
		}
	}
	return nil
}

// withContainer: a source that doesn't answer may be a stopped container; its image then says the kind and version.
func withContainer(source *Source) {
	if source == nil || source.Container != "" || portInUse(source.Port) {
		return
	}
	found := containerOnPort(source.Port)
	if found == nil {
		return
	}
	source.Container, source.Image = found.Name, found.Image
	repo, tag, _ := strings.Cut(found.Image[strings.LastIndex(found.Image, "/")+1:], ":")
	switch repo {
	case "mysql", "mariadb":
		source.Kind = repo
	case "postgres", "postgis":
		source.Kind = "postgres"
	default:
		return
	}
	if _, _, ok := parseVersion(tag); ok {
		source.Version = tag
	}
}

// publishedPorts are the ports a stack's Compose file publishes, by service.
func publishedPorts(dir string) map[string]int {
	found := map[string]int{}
	if !getEngine(false).OK {
		return found
	}
	data, _ := compose.Config(dir)
	for _, service := range compose.Services(data) {
		if len(service.Ports) > 0 {
			found[service.Name] = service.Ports[0].Published
		}
	}
	return found
}

var localHosts = []string{"127.0.0.1", "localhost", "::1", ""}

// sourceOf is the local database an app's settings point to; nil for SQLite, a remote server or no settings.
func sourceOf(env map[string]string, envFile string) *Source {
	connection := strings.ToLower(env["DB_CONNECTION"])
	kind := map[string]string{"mysql": "mysql", "mariadb": "mariadb", "pgsql": "postgres"}[connection]
	if kind == "" || !slices.Contains(localHosts, strings.ToLower(env["DB_HOST"])) || env["DB_DATABASE"] == "" {
		return nil
	}
	port := databases[kind].Port
	if value, err := strconv.Atoi(env["DB_PORT"]); err == nil && value > 0 {
		port = value
	}
	source := &Source{Kind: kind, Port: port, Database: env["DB_DATABASE"], User: env["DB_USERNAME"], EnvFile: envFile}
	if source.User == "" {
		source.User = map[string]string{"postgres": "postgres"}[kind]
		if source.User == "" {
			source.User = "root"
		}
	}
	if kind != "postgres" {
		if source.Version = serverVersion(port); strings.Contains(strings.ToLower(source.Version), "mariadb") {
			source.Kind = "mariadb"
		}
	}
	return source
}

// databaseFor is the stack's database for a source: the same kind, at a version the form offers.
func databaseFor(source Source) (string, string) {
	versions := databases[source.Kind].Versions
	numbers, _, _ := parseVersion(serverNumber(source.Version))
	for _, version := range versions {
		if wanted, _, _ := parseVersion(version); source.Version != "" && wanted[0] == numbers[0] && wanted[1] == numbers[1] {
			return source.Kind, version
		}
	}
	if source.Kind == "mysql" && numbers[0] >= 9 {
		for _, version := range versions {
			if strings.HasPrefix(version, "9.") {
				return source.Kind, version
			}
		}
	}
	return source.Kind, versions[0]
}

func usesRedis(env map[string]string) bool {
	for _, key := range []string{"CACHE_STORE", "CACHE_DRIVER", "QUEUE_CONNECTION", "SESSION_DRIVER", "BROADCAST_CONNECTION"} {
		if strings.EqualFold(env[key], "redis") {
			return true
		}
	}
	return false
}

// usesLocalMail: the app sends mail over SMTP to this computer (Mailpit, MailHog, a catcher on port 1025).
func usesLocalMail(env map[string]string) bool {
	mailer := strings.ToLower(orText(env["MAIL_MAILER"], env["MAIL_DRIVER"]))
	host := strings.ToLower(env["MAIL_HOST"])
	return mailer == "smtp" && (slices.Contains(localHosts, host) || host == "mailpit" || host == "mailhog" || env["MAIL_PORT"] == "1025")
}

func usesQueue(env map[string]string) bool {
	queue := strings.ToLower(env["QUEUE_CONNECTION"])
	return queue != "" && queue != "sync" && queue != "null"
}

var scheduleCall = regexp.MustCompile(`Schedule::|\$schedule->|->withSchedule\(`)

func usesScheduler(folder string) bool {
	for _, path := range []string{"routes/console.php", "app/Console/Kernel.php", "bootstrap/app.php"} {
		if scheduleCall.MatchString(detect.ReadText(filepath.Join(folder, path))) {
			return true
		}
	}
	return false
}

// isExpo: a React Native app made with Expo; without it the app is a bare React Native one.
func isExpo(folder string) bool {
	pkg := detect.ReadJSON(filepath.Join(folder, "package.json"))
	return object(pkg["dependencies"])["expo"] != nil || object(pkg["devDependencies"])["expo"] != nil
}

// Copying the data ---------------------------------------------------------------------------------------------------

// CopyStep moves a database on this computer into the stack's: a dump in a throwaway container of the database's
// own image, read by the client in the stack's container. It runs only while the stack's database has no tables.
type CopyStep struct {
	Source   Source   `json:"source"`
	Dump     []string `json:"dump"`            // after the engine's own command (docker / podman)
	Password string   `json:"password"`        // the variable the dump reads the password from
	Load     []string `json:"load"`            // docker compose …
	Tables   []string `json:"tables"`          // docker compose …: prints how many tables the stack's database has
	Target   string   `json:"target"`          // the stack's database service
	Start    string   `json:"start,omitempty"` // a stopped container that holds the source: started, then stopped
}

// dumpImage is an image whose dump tool fits the source server.
func dumpImage(source Source, target Database) string {
	if source.Image != "" { // the source's own image is here already and fits it best
		return source.Image
	}
	switch source.Kind {
	case "mariadb":
		if target.Type == "mariadb" {
			return "mariadb:" + target.Version
		}
		return "mariadb:" + databases["mariadb"].Versions[0]
	case "postgres":
		return "postgres:" + strings.SplitN(target.Version, "-", 2)[0]
	}
	numbers, _, _ := parseVersion(serverNumber(source.Version))
	switch {
	case numbers[0] >= 9:
		return "mysql:9.4"
	case numbers[0] == 8 && numbers[1] >= 4:
		return "mysql:8.4"
	}
	return "mysql:8.0" // 5.7 and 8.0
}

func copyStep(source Source, target Database, service string) CopyStep {
	host, network := "127.0.0.1", []string{"--network", "host"}
	if !plat.Linux { // Docker Desktop: the computer is host.docker.internal
		host, network = "host.docker.internal", nil
	}
	port := strconv.Itoa(source.Port)
	run := append(append([]string{"run", "--rm"}, network...), "-e")
	step := CopyStep{Source: source, Target: service, Start: source.Container}
	switch source.Kind {
	case "postgres":
		step.Password = "PGPASSWORD"
		step.Dump = append(run, "PGPASSWORD", dumpImage(source, target), "pg_dump", "--no-owner", "--no-privileges",
			"--host", host, "--port", port, "--username", source.User, source.Database)
		step.Load = []string{"exec", "-T", service, "sh", "-c", `exec psql -q -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB"`}
		step.Tables = []string{"exec", "-T", service, "sh", "-c",
			`exec psql -tA -U "$POSTGRES_USER" -d "$POSTGRES_DB" -c "SELECT count(*) FROM information_schema.tables WHERE table_schema = current_schema()"`}
	default:
		step.Password = "MYSQL_PWD"
		tool, extra := "mysqldump", []string{"--set-gtid-purged=OFF", "--column-statistics=0"}
		if source.Kind == "mariadb" {
			tool, extra = "mariadb-dump", nil
		}
		step.Dump = append(append(append(run, "MYSQL_PWD", dumpImage(source, target), tool, "--host", host, "--port", port,
			"--user", source.User, "--single-transaction", "--routines", "--triggers", "--no-tablespaces"), extra...), source.Database)
		client := "mysql"
		if target.Type == "mariadb" {
			client = "mariadb"
		}
		step.Load = []string{"exec", "-T", service, "sh", "-c", `MYSQL_PWD="$MYSQL_ROOT_PASSWORD" exec ` + client + ` -uroot "$MYSQL_DATABASE"`}
		step.Tables = []string{"exec", "-T", service, "sh", "-c", `MYSQL_PWD="$MYSQL_ROOT_PASSWORD" exec ` + client +
			` -uroot -N -B -e "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = DATABASE()" "$MYSQL_DATABASE"`}
	}
	return step
}

// runCopy runs a copy step: nothing when the stack's database has tables already, else the dump into the client.
func runCopy(step CopyStep, infraDir string) int {
	check := exec.Command(compose.Argv(step.Tables...)[0], compose.Argv(step.Tables...)[1:]...)
	check.Dir = infraDir
	check.Stderr = out
	plat.HideWindow(check)
	answer, err := check.Output()
	tables, convErr := strconv.Atoi(strings.TrimSpace(string(answer)))
	if err != nil || convErr != nil {
		say(fmt.Sprintf("✗ The %s container did not say how many tables it has: %v %s", step.Target, err, strings.TrimSpace(string(answer))))
		return 1
	}
	if tables > 0 {
		say(fmt.Sprintf("  skipped: the %s database already has %d %s (copied by an earlier run?)", step.Target, tables,
			map[bool]string{true: "table", false: "tables"}[tables == 1]))
		return 0
	}
	env := detect.ParseEnv(detect.ReadText(step.Source.EnvFile))
	engine := getEngine(false)
	if !engine.OK {
		say("✗ No container engine answers: " + engine.Detail)
		return 1
	}
	if step.Start != "" && !portInUse(step.Source.Port) {
		if code := startSource(engine.Argv, step); code != 0 {
			return code
		}
		defer func() {
			say("$ " + strings.Join(append(slices.Clone(engine.Argv), "stop", step.Start), " "))
			if code, err := call(append(slices.Clone(engine.Argv), "stop", step.Start), ""); err != nil || code != 0 {
				say(fmt.Sprintf("  could not stop %s again: stop it on the Docker page", step.Start))
			} else {
				say("  " + step.Start + " is stopped again, as it was")
			}
		}()
	}
	dumpArgv := append(slices.Clone(engine.Argv), step.Dump...)
	loadArgv := compose.Argv(step.Load...)
	say("$ " + strings.Join(dumpArgv, " ") + " | " + strings.Join(loadArgv, " "))
	dump := exec.Command(dumpArgv[0], dumpArgv[1:]...)
	secret := env["DB_PASSWORD"]
	if step.Source.URLKey != "" {
		if parsed, err := url.Parse(strings.Trim(env[step.Source.URLKey], `"'`)); err == nil {
			secret, _ = parsed.User.Password()
		}
	}
	dump.Env = append(os.Environ(), step.Password+"="+secret)
	dump.Stderr = out
	load := exec.Command(loadArgv[0], loadArgv[1:]...)
	load.Dir = infraDir
	load.Stdout, load.Stderr = out, out
	plat.HideWindow(dump)
	plat.HideWindow(load)
	from, _ := dump.StdoutPipe()
	to, _ := load.StdinPipe()
	if err := load.Start(); err != nil {
		say("✗ could not start " + loadArgv[0] + ": " + err.Error())
		return 1
	}
	if err := dump.Start(); err != nil {
		to.Close()
		load.Wait()
		say("✗ could not start " + dumpArgv[0] + ": " + err.Error())
		return 1
	}
	copied, copyErr := io.Copy(to, bufio.NewReaderSize(from, 1<<20))
	to.Close()
	if copyErr != nil {
		_ = dump.Process.Kill()
	}
	loadErr, dumpErr := load.Wait(), dump.Wait()
	if dumpErr != nil {
		say(fmt.Sprintf("\n✗ The dump from %s failed (%v). Is the server running, and are the user and password in %s right?",
			step.Source.Title(), dumpErr, filepath.Base(step.Source.EnvFile)))
		return 1
	}
	if loadErr != nil || copyErr != nil {
		say(fmt.Sprintf("\n✗ Loading into the %s container failed (%v). Press Create again after a fix: the copy runs only while that database has no tables.", step.Target, orErr(loadErr, copyErr)))
		return 1
	}
	size := fmt.Sprintf("%.1f MB", float64(copied)/1e6)
	if copied < 1e6 {
		size = fmt.Sprintf("%d kB", (copied+999)/1000)
	}
	say(fmt.Sprintf("  copied %s from %s", size, step.Source.Title()))
	return 0
}

// startSource starts the stopped container that holds the data and waits until its database answers: a MySQL
// server greets, a Postgres one takes connections. Docker opens the port before the server inside is ready.
func startSource(engine []string, step CopyStep) int {
	argv := append(slices.Clone(engine), "start", step.Start)
	say("$ " + strings.Join(argv, " "))
	if code, err := call(argv, ""); err != nil || code != 0 {
		say(fmt.Sprintf("✗ %s did not start (%v, exit code %d).", step.Start, err, code))
		return max(1, code)
	}
	for deadline := time.Now().Add(90 * time.Second); time.Now().Before(deadline); time.Sleep(time.Second) {
		if step.Source.Kind == "postgres" && portInUse(step.Source.Port) {
			time.Sleep(3 * time.Second)
			return 0
		}
		if step.Source.Kind != "postgres" && serverVersion(step.Source.Port) != "" {
			return 0
		}
	}
	say(fmt.Sprintf("✗ %s started, but its database did not answer on port %d within 90 seconds: see its log on the Docker page.",
		step.Start, step.Source.Port))
	return 1
}

func orErr(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func sameFamily(a, b string) bool {
	family := func(kind string) string {
		if kind == "postgis" {
			return "postgres"
		}
		if kind == "mariadb" {
			return "mysql"
		}
		return kind
	}
	return family(a) == family(b)
}

// The first form for a folder with code -----------------------------------------------------------------------------

type adoption struct {
	database                         *omap.Map
	source                           *Source // a database on this computer whose data can be copied in
	env                              bool    // an existing Laravel app's .env was read
	redis, mailpit, queue, scheduler bool
	vite                             bool
	appID                            string
	notes                            []string // what was read, and from where: the page shows it above the form
	used                             map[int]bool
	fresh                            bool           // no stack yet, so busy ports are moved
	stack                            map[string]int // the ports of the stack made before, by service
}

func (a *adoption) note(format string, args ...any) {
	a.notes = append(a.notes, fmt.Sprintf(format, args...))
}

// freePort is the first port from wanted on that no app of the form has and, before the first setup, nothing on
// this computer uses.
func (a *adoption) freePort(wanted int) int {
	port := wanted
	for a.used[port] || (a.fresh && portInUse(port)) {
		port++
	}
	a.used[port] = true
	return port
}

// adopt reads what the apps found in a folder need, and changes their part of the form to fit.
func adopt(root string, found []*omap.Map) adoption {
	a := adoption{notes: []string{}, used: map[int]bool{}, fresh: true, stack: map[string]int{}}
	for _, name := range detect.ComposeNames {
		if plat.Exists(filepath.Join(root, "infra", name)) {
			a.fresh = false
		}
	}
	get := func(app *omap.Map, key string) any { value, _ := app.Get(key); return value }
	if !a.fresh { // set up before: the form shows the ports the stack has
		a.stack = stackPorts(filepath.Join(root, "infra"))
		for _, app := range found {
			service := Slug(get(app, "type").(string))
			if folder := get(app, "folder").(string); folder != "." {
				service = Slug(filepath.Base(folder))
			}
			if port, ok := a.stack[service]; ok && get(app, "type") != "expo" {
				app.Set("port", port)
			}
		}
	}
	for _, app := range found {
		a.used[get(app, "port").(int)] = true
	}
	laravel, nodeApps := false, 0
	for _, app := range found {
		kind, folder := get(app, "type").(string), get(app, "folder").(string)
		path, where := filepath.Join(root, folder), folder
		if folder == "." {
			where = "the project folder"
		}
		if port := get(app, "port").(int); kind != "expo" && a.fresh && portInUse(port) {
			delete(a.used, port)
			moved := a.freePort(port)
			app.Set("port", moved)
			a.note("Port %d is taken on this computer, so %s in %s gets %d.", port, apps[kind].Title, where, moved)
		}
		switch {
		case kind == "laravel" && !laravel:
			laravel = true
			a.laravel(app, path, folder)
		case kind == "node" || kind == "nextjs":
			nodeApps++
			a.node(app, path, folder, where)
		case kind == "expo" && !isExpo(path):
			text := "Bare React Native (no Expo) in " + where + ": Metro and the phone work as usual"
			if id := detect.GradleApplicationID(filepath.Join(path, "android")); id != "" {
				a.appID = id
				text += "; its app id " + id + " comes from android/app/build.gradle"
			}
			a.note("%s.", text)
		}
	}
	if !laravel && nodeApps > 0 && a.database == nil { // no app names a database
		a.database = omap.New("type", "none")
	}
	return a
}

// useSource: the stack's database for a database an app uses on this computer, with the copy of its data when
// that can be had. fromExample: the settings come from an example file, so there is nothing to copy.
func (a *adoption) useSource(source *Source, envName string, fromExample bool) {
	withContainer(source)
	kind, version := databaseFor(*source)
	wanted := databases[kind].Port
	a.used[source.Port] = true // the app's own server keeps its port, running or not
	port := a.freePort(wanted)
	if made, ok := a.stack[kind]; ok { // the service is named after the database
		port, wanted = made, made
	}
	a.database = omap.New("type", kind, "version", version, "port", port)
	switch {
	case fromExample:
		a.note("The database settings come from %s, so there is nothing to copy: %s %s starts empty.", envName, databases[kind].Title, version)
	case source.Container != "":
		a.source = source
		a.database.Set("copy", true)
		a.note("%s uses %s: the stack gets %s %s, and Create starts that container, copies the data and stops it again.",
			envName, source.Title(), databases[kind].Title, version)
	case !portInUse(source.Port):
		a.source = source
		a.database.Set("copy", false)
		a.note("%s uses %s, which doesn't answer now: the stack gets %s %s. Start it and tick Copy to bring its data along.",
			envName, source.Title(), databases[kind].Title, version)
	default:
		a.source = source
		a.database.Set("copy", true)
		a.note("%s uses %s: the stack gets %s %s, and Create copies the data into it.", envName, source.Title(), databases[kind].Title, version)
	}
	if port != wanted {
		a.note("Port %d is taken on this computer, so the stack's database is on %d.", wanted, port)
	}
}

func (a *adoption) laravel(app *omap.Map, path, folder string) {
	envPath := func(name string) string { return filepath.ToSlash(filepath.Join(folder, name)) }
	constraint := phpConstraint(path)
	switch version := fitPHP(constraint); {
	case constraint == "":
	case version == "":
		a.note("composer.json asks for PHP %s, which this setup doesn't offer (%s): PHP %s is chosen, check it.",
			constraint, strings.Join(apps["laravel"].Versions, ", "), firstVersion("laravel"))
	default:
		app.Set("version", version)
		a.note("PHP %s: composer.json asks for %s.", version, constraint)
	}
	if extra := PHPExtensions(path); len(extra) > 0 {
		a.note("PHP extensions the app's packages need, added to its image: %s.", strings.Join(extra, ", "))
	}
	env, file := readAppEnv(path)
	if env == nil {
		a.note("No .env in %s: the usual Laravel services are suggested.", envPath("."))
		return
	}
	a.env = true
	connection := strings.ToLower(env["DB_CONNECTION"])
	switch connection {
	case "sqlite":
		a.database = omap.New("type", "none")
		a.note("SQLite (DB_CONNECTION in %s): the database file stays in the project, so no database container.", envPath(file))
	case "mysql", "mariadb", "pgsql":
		source := sourceOf(env, filepath.Join(path, file))
		if source == nil {
			kind := map[string]string{"mysql": "mysql", "mariadb": "mariadb", "pgsql": "postgres"}[connection]
			a.database = omap.New("type", kind, "version", databases[kind].Versions[0], "port", a.freePort(databases[kind].Port))
			a.note("%s names a %s database on %s, not on this computer: the stack gets its own, empty one.",
				envPath(file), databases[kind].Title, orText(env["DB_HOST"], "no host"))
			break
		}
		a.useSource(source, envPath(file), file != ".env")
	}
	a.redis, a.mailpit, a.queue, a.scheduler = usesRedis(env), usesLocalMail(env), usesQueue(env), usesScheduler(path)
	if a.vite = usesVite(path); a.vite {
		a.note("Vite: its dev server runs in a container of its own (Node %s), so CSS and JS change live without Node on this computer.", nodeVersion(path))
	}
	if a.redis {
		a.note("Redis: %s uses it for the cache, the queue or the sessions.", envPath(file))
	}
	if a.mailpit {
		a.note("Mailpit: %s sends mail over SMTP to this computer.", envPath(file))
	} else if mailer := orText(env["MAIL_MAILER"], env["MAIL_DRIVER"]); mailer != "" {
		a.note("No Mailpit: MAIL_MAILER is %s in %s. Tick Mailpit to catch the mail in a web inbox instead.", mailer, envPath(file))
	}
	if a.queue {
		a.note("A queue worker: QUEUE_CONNECTION is %s.", env["QUEUE_CONNECTION"])
	}
	if a.scheduler {
		a.note("The scheduler: the app schedules tasks.")
	}
}

// ownSettings fits the stack to an existing Laravel app's own .env: a SQLite file given with its full path on this
// computer is reached through a second mount of the app's folder at that path. The warnings say what the container
// can't reach.
func ownSettings(app App, own map[string]string, spec Spec, dbService, fromInfra string) ([]string, []any) {
	warnings, mounts := []string{}, []any{}
	if own == nil {
		return warnings, mounts
	}
	where := app.Folder + "/.env"
	if app.Folder == "." {
		where = ".env"
	}
	connection := strings.ToLower(own["DB_CONNECTION"])
	switch {
	case dbService != "":
	case connection == "sqlite":
		mount, ok := sqliteMount(app.Path, fromInfra, own["DB_DATABASE"])
		if !ok {
			warnings = append(warnings, fmt.Sprintf("The SQLite file %s can't be seen from the container: give it as database/database.sqlite "+
				"(or leave DB_DATABASE out) in %s.", own["DB_DATABASE"], where))
		} else if mount != "" {
			mounts = append(mounts, mount)
		}
	case slices.Contains([]string{"mysql", "mariadb", "pgsql"}, connection) && slices.Contains(localHosts, strings.ToLower(own["DB_HOST"])):
		warnings = append(warnings, fmt.Sprintf("%s uses a database on this computer, which the container can't reach: choose a database "+
			"here (its data can be copied in).", where))
	}
	if usesRedis(own) && !spec.Extras["redis"] {
		warnings = append(warnings, fmt.Sprintf("%s uses Redis: tick Redis, or the app in the container won't find it.", where))
	}
	return warnings, mounts
}

// emptyDatabaseHint: an existing Laravel app got a new, empty database, and its migrations are the developer's call.
func emptyDatabaseHint(result Result) string {
	if result.Spec.Database.Type == "none" || slices.ContainsFunc(result.Steps, func(s Step) bool { return s.Copy != nil }) {
		return ""
	}
	if len(result.Tables) > 0 { // a database with tables (from an earlier run, say) needs no hint
		argv := compose.Argv(result.Tables...)
		check := exec.Command(argv[0], argv[1:]...)
		check.Dir = result.InfraDir
		plat.HideWindow(check)
		if answer, err := check.Output(); err == nil {
			if n, err := strconv.Atoi(strings.TrimSpace(string(answer))); err == nil && n > 0 {
				return ""
			}
		}
	}
	for _, app := range result.Spec.Apps {
		if app.Type == "laravel" && app.Mode == "existing" {
			hint := "The database in the container is empty, so the app's pages that read it fail for now."
			if result.Source != nil {
				hint += fmt.Sprintf("\nTo bring the data along: tick “Copy the data” in Project setup and press Create again (from %s).", result.Source.Title())
			}
			return hint + fmt.Sprintf("\nOr make empty tables when you are ready:\n  docker compose exec %s php artisan migrate   (in %s)",
				app.Service, rel(result.InfraDir, result.Root))
		}
	}
	return ""
}

// Vite --------------------------------------------------------------------------------------------------------------

// usesVite: the app's package.json runs Vite (Laravel's own front end since Laravel 9).
func usesVite(folder string) bool {
	pkg := detect.ReadJSON(filepath.Join(folder, "package.json"))
	return object(pkg["devDependencies"])["vite"] != nil || object(pkg["dependencies"])["vite"] != nil
}

// nodeVersion is the Node major the app asks for in .nvmrc, .node-version or package.json's engines, from the ones
// the form offers; the form's first when it says nothing.
func nodeVersion(folder string) string {
	wanted := strings.TrimSpace(orText(detect.ReadText(filepath.Join(folder, ".nvmrc")), detect.ReadText(filepath.Join(folder, ".node-version"))))
	if wanted == "" {
		wanted, _ = object(detect.ReadJSON(filepath.Join(folder, "package.json"))["engines"])["node"].(string)
	}
	if wanted == "" {
		return firstVersion("node")
	}
	for _, version := range apps["node"].Versions {
		if major, _, _ := strings.Cut(strings.TrimPrefix(wanted, "v"), "."); major == version {
			return version
		}
	}
	for _, version := range apps["node"].Versions {
		if Allows(wanted, version) {
			return version
		}
	}
	return firstVersion("node")
}

// staleHot: public/hot sends the pages to a Vite dev server, and none answers on its port.
func staleHot(app App) []string {
	text := strings.TrimSpace(detect.ReadText(filepath.Join(app.Path, "public", "hot")))
	if text == "" {
		return nil
	}
	if found := regexp.MustCompile(`:(\d+)/?$`).FindStringSubmatch(text); found != nil {
		if port, _ := strconv.Atoi(found[1]); portInUse(port) {
			return nil
		}
	}
	return []string{fmt.Sprintf("public/hot sends the pages to Vite at %s, which doesn't answer: the pages will miss their CSS and JS. "+
		"Tick Vite, run `npm run dev`, or delete public/hot to use the built files.", text)}
}

// Node and Next.js apps ----------------------------------------------------------------------------------------------

// nodeEnvFiles in the order Next.js and dotenv read them: the first that has a key wins.
var nodeEnvFiles = []string{".env.development.local", ".env.local", ".env.development", ".env"}

// ReadNodeEnv is a Node app's settings from its env files, and the file each one comes from.
func ReadNodeEnv(folder string) (map[string]string, map[string]string) {
	values, from := map[string]string{}, map[string]string{}
	for _, name := range nodeEnvFiles {
		path := filepath.Join(folder, name)
		for key, value := range detect.ParseEnv(detect.ReadText(path)) {
			if _, ok := values[key]; !ok {
				values[key], from[key] = value, path
			}
		}
	}
	return values, from
}

var urlKinds = map[string]string{"postgres": "postgres", "postgresql": "postgres", "mysql": "mysql", "mysql2": "mysql",
	"mariadb": "mariadb", "file": "sqlite", "sqlite": "sqlite"}

// DatabaseURL is what a DATABASE_URL says: the kind of database, its host and port (0: the kind's own), name and user.
type DatabaseURL struct {
	Kind, Host, Database, User string
	Port                       int
}

func parseDatabaseURL(raw string) (DatabaseURL, bool) {
	parsed, err := url.Parse(strings.Trim(strings.TrimSpace(raw), `"'`))
	if err != nil || urlKinds[parsed.Scheme] == "" {
		return DatabaseURL{}, false
	}
	found := DatabaseURL{Kind: urlKinds[parsed.Scheme], Host: strings.ToLower(parsed.Hostname()), Database: strings.TrimPrefix(parsed.Path, "/"),
		User: parsed.User.Username()}
	found.Port, _ = strconv.Atoi(parsed.Port())
	return found, true
}

// sourceFromURL is the database on this computer a DATABASE_URL points to; nil for SQLite or another computer.
func sourceFromURL(raw, envFile string) *Source {
	found, ok := parseDatabaseURL(raw)
	if !ok || found.Kind == "sqlite" || !slices.Contains(localHosts, found.Host) || found.Database == "" {
		return nil
	}
	source := &Source{Kind: found.Kind, Port: orInt(found.Port, databases[found.Kind].Port), Database: found.Database,
		User: found.User, EnvFile: envFile, URLKey: "DATABASE_URL"}
	if source.User == "" {
		source.User = map[bool]string{true: "postgres", false: "root"}[found.Kind == "postgres"]
	}
	if found.Kind != "postgres" {
		if source.Version = serverVersion(source.Port); strings.Contains(strings.ToLower(source.Version), "mariadb") {
			source.Kind = "mariadb"
		}
	}
	return source
}

func orInt(value, fallback int) int {
	if value != 0 {
		return value
	}
	return fallback
}

var portFlag = regexp.MustCompile(`(?:^|\s)(?:-p|--port)[ =](\d{4,5})\b`)

// devPort is the port the app says it serves on: PORT in its env files, or -p / --port in its dev script.
func devPort(folder string, env map[string]string) int {
	if port, err := strconv.Atoi(env["PORT"]); err == nil && port >= 1024 {
		return port
	}
	script, _ := object(detect.ReadJSON(filepath.Join(folder, "package.json"))["scripts"])["dev"].(string)
	if found := portFlag.FindStringSubmatch(script); found != nil {
		port, _ := strconv.Atoi(found[1])
		return port
	}
	return 0
}

// nodeCommand starts an existing app in its container so that the computer reaches it: Vite and Next.js listen on
// localhost unless told otherwise, so they get 0.0.0.0; an app without a dev script is started.
func nodeCommand(kind, folder string, port int) string {
	scripts := object(detect.ReadJSON(filepath.Join(folder, "package.json"))["scripts"])
	dev, _ := scripts["dev"].(string)
	switch {
	case kind == "nextjs":
		return fmt.Sprintf("npm run dev -- --hostname 0.0.0.0 --port %d", port)
	case strings.HasPrefix(strings.TrimSpace(dev), "vite"):
		return fmt.Sprintf("npm run dev -- --host 0.0.0.0 --port %d --strictPort", port)
	case dev == "" && scripts["start"] != nil:
		return "npm start"
	}
	return "npm run dev"
}

func (a *adoption) node(app *omap.Map, path, folder, where string) {
	envPath := func(file string) string { return filepath.ToSlash(filepath.Join(folder, filepath.Base(file))) }
	value := func(key string) any { found, _ := app.Get(key); return found }
	kind := value("type").(string)
	if version := nodeVersion(path); version != value("version") {
		app.Set("version", version)
		a.note("Node %s for %s in %s: the app asks for it (.nvmrc, .node-version or engines).", version, apps[kind].Title, where)
	}
	env, from := ReadNodeEnv(path)
	if port := devPort(path, env); port != 0 && port != value("port").(int) {
		delete(a.used, value("port").(int))
		moved := a.freePort(port)
		app.Set("port", moved)
		if moved == port {
			a.note("Port %d for %s in %s: the app's own (PORT or its dev script).", port, apps[kind].Title, where)
		} else {
			a.note("%s in %s serves on %d, which is taken on this computer: it gets %d.", apps[kind].Title, where, port, moved)
		}
	}
	if raw := env["DATABASE_URL"]; raw != "" && a.database == nil {
		found, ok := parseDatabaseURL(raw)
		switch {
		case !ok:
		case found.Kind == "sqlite":
			a.database = omap.New("type", "none")
			a.note("SQLite (DATABASE_URL in %s): the file stays in the project, so no database container.", envPath(from["DATABASE_URL"]))
		default:
			if source := sourceFromURL(raw, from["DATABASE_URL"]); source != nil {
				a.useSource(source, envPath(from["DATABASE_URL"]), false)
			} else {
				a.database = omap.New("type", found.Kind, "version", databases[found.Kind].Versions[0], "port", a.freePort(databases[found.Kind].Port))
				a.note("DATABASE_URL in %s points to %s, not to this computer: the stack gets its own, empty %s.",
					envPath(from["DATABASE_URL"]), orText(found.Host, "another computer"), databases[found.Kind].Title)
			}
		}
	}
	if redis, ok := parseRedisURL(env["REDIS_URL"]); ok && redis {
		a.redis, a.env = true, true
		a.note("Redis: REDIS_URL in %s.", envPath(from["REDIS_URL"]))
	}
	if file := testEnvWith(path, "DATABASE_URL"); file != "" {
		a.note("%s has its own DATABASE_URL for the tests: in the container the stack's wins, so run those tests on this computer "+
			"or give them their database another way.", filepath.ToSlash(filepath.Join(folder, file)))
	}
}

// parseRedisURL: the app uses Redis on this computer.
func parseRedisURL(raw string) (bool, bool) {
	parsed, err := url.Parse(strings.Trim(strings.TrimSpace(raw), `"'`))
	if raw == "" || err != nil || (parsed.Scheme != "redis" && parsed.Scheme != "rediss") {
		return false, false
	}
	return slices.Contains(localHosts, strings.ToLower(parsed.Hostname())), true
}

// testEnvWith is the app's test env file that sets the key ("" when none does).
func testEnvWith(folder, key string) string {
	for _, name := range []string{".env.test.local", ".env.test"} {
		if _, ok := detect.ParseEnv(detect.ReadText(filepath.Join(folder, name)))[key]; ok {
			return name
		}
	}
	return ""
}
