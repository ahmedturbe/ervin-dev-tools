package blueprint

// The app's own settings and its tests.
//
// A setting in the container's environment wins over everything else, also over the <env> lines of phpunit.xml:
// PHPUnit sets those only when the variable is not there yet. With DB_DATABASE in the container's environment a test
// run in the container would use the development database, and RefreshDatabase would empty it. So the container's
// environment carries only what the container needs to reach the stack (the hosts, the ports, the stack's user). A
// new app gets the rest in its own .env, and an existing app keeps its own: the stack's database takes its name.

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/ahmedturbe/ervin-dev-tools/internal/detect"
	"github.com/ahmedturbe/ervin-dev-tools/internal/omap"
	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
)

// TestSetting is one <env> line of phpunit.xml.
type TestSetting struct {
	Value string
	Force bool // force="true": PHPUnit sets it even over the environment
}

var (
	xmlComment = regexp.MustCompile(`(?s)<!--.*?-->`)
	envTag     = regexp.MustCompile(`<env\b[^>]*>`)
	xmlAttr    = regexp.MustCompile(`([\w-]+)\s*=\s*"([^"]*)"`)
)

// PHPUnitEnv is the <env> lines of the app's phpunit.xml, or of phpunit.xml.dist when there is none.
func PHPUnitEnv(folder string) map[string]TestSetting {
	found := map[string]TestSetting{}
	text := detect.ReadText(filepath.Join(folder, "phpunit.xml"))
	if text == "" {
		text = detect.ReadText(filepath.Join(folder, "phpunit.xml.dist"))
	}
	for _, tag := range envTag.FindAllString(xmlComment.ReplaceAllString(text, ""), -1) {
		attrs := map[string]string{}
		for _, match := range xmlAttr.FindAllStringSubmatch(tag, -1) {
			attrs[match[1]] = match[2]
		}
		if attrs["name"] != "" {
			found[attrs["name"]] = TestSetting{attrs["value"], attrs["force"] == "true"}
		}
	}
	return found
}

// connectionKind is the stack's kind of database for a Laravel DB_CONNECTION.
func connectionKind(connection string) string {
	return map[string]string{"mysql": "mysql", "mariadb": "mariadb", "pgsql": "postgres", "sqlite": "sqlite"}[strings.ToLower(connection)]
}

// testDatabase is the database the app's tests use on the stack's server; "" when they bring their own (SQLite,
// usually in memory) or use the development database itself.
func testDatabase(appPath string, own map[string]string, dbType, devName string) string {
	tests := PHPUnitEnv(appPath)
	connection := own["DB_CONNECTION"]
	if setting, ok := tests["DB_CONNECTION"]; ok {
		connection = setting.Value
	}
	name := tests["DB_DATABASE"].Value
	if name == "" || name == ":memory:" || name == devName || strings.ContainsAny(name, "`'\"\\$") ||
		!sameFamily(connectionKind(connection), dbType) {
		return ""
	}
	return name
}

// testDatabaseStep makes the test database on the stack's server, for the stack's user; nothing when it is there.
func testDatabaseStep(service, dbType, name string) Step {
	script := `psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -tAc "SELECT 1 FROM pg_database WHERE datname = '$TEST_DB'" | grep -q 1 ` +
		`|| createdb -U "$POSTGRES_USER" "$TEST_DB"`
	if dbType == "mysql" || dbType == "mariadb" {
		client := map[string]string{"mysql": "mysql", "mariadb": "mariadb"}[dbType]
		script = `MYSQL_PWD="$MYSQL_ROOT_PASSWORD" exec ` + client + ` -uroot -e "CREATE DATABASE IF NOT EXISTS \` + "`" + `$TEST_DB\` + "`" +
			`; GRANT ALL ON \` + "`" + `$TEST_DB\` + "`" + `.* TO '$MYSQL_USER'@'%'"`
	}
	return Step{Title: fmt.Sprintf("The tests' database %s (phpunit.xml), for the stack's user", name),
		Compose: []string{"exec", "-T", "-e", "TEST_DB=" + name, service, "sh", "-c", script}}
}

// collisions: settings of the container that phpunit.xml also sets. In the container the container's win, so the
// tests run with them; the page says so.
func collisions(app App, settings *omap.Map) []string {
	tests := PHPUnitEnv(app.Path)
	clash := []string{}
	for _, key := range settings.Keys() {
		if setting, ok := tests[key]; ok && !setting.Force {
			clash = append(clash, key)
		}
	}
	if len(clash) == 0 {
		return nil
	}
	return []string{fmt.Sprintf("phpunit.xml sets %s for the tests, but in the container the container's setting wins, so the tests "+
		"in it run with the stack's value. Add force=\"true\" to those lines of phpunit.xml, or set them in the app's .env instead.",
		strings.Join(clash, ", "))}
}

// EnvValues sets keys in an app's .env.
type EnvValues struct {
	Path   string      `json:"path"`
	Values [][2]string `json:"values"`
}

// SetEnvValues sets keys in an .env file: the line with the key, also a commented one as Laravel's .env has for
// DB_HOST, gets the new value; a missing key is added at the end. It says how many lines changed.
func SetEnvValues(path string, values [][2]string) (int, error) {
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return 0, err
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(data) == 0 {
		lines = nil
	}
	changed := 0
	for _, pair := range values {
		line := pair[0] + "=" + pair[1]
		pattern := regexp.MustCompile(`^\s*#?\s*` + regexp.QuoteMeta(pair[0]) + `\s*=`)
		found := false
		for i, existing := range lines {
			if pattern.MatchString(existing) {
				if existing != line {
					lines[i] = line
					changed++
				}
				found = true
				break
			}
		}
		if !found {
			lines = append(lines, line)
			changed++
		}
	}
	if changed == 0 {
		return 0, nil
	}
	return changed, os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

// resolved is a Compose value with the ${VAR} of the stack's .env filled in, for a file the app reads itself.
func resolved(value string, env *omap.Map) string {
	return regexp.MustCompile(`\$\{(\w+)\}`).ReplaceAllStringFunc(value, func(match string) string {
		found, _ := env.Get(match[2 : len(match)-1])
		return fmt.Sprint(found)
	})
}

// sqliteMount is a second mount of the app's folder at its own path on this computer, so that a SQLite file given in
// .env with its full path is the same file in the container. ok is false for a file the container can't see.
func sqliteMount(appPath, fromInfra, file string) (string, bool) {
	if file == "" || file == ":memory:" || !filepath.IsAbs(file) {
		return "", true
	}
	inside, err := filepath.Rel(appPath, file)
	if err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) || plat.Windows {
		return "", false
	}
	return fromInfra + ":" + filepath.ToSlash(appPath), true
}
