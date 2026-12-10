package blueprint

// Project setup: the form's checks, the Compose file it writes, the steps, and that nothing is overwritten. No
// Docker needed: the engine and port checks are replaced where they matter.

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/ahmedturbe/ervin-dev-tools/internal/compose"
	"github.com/ahmedturbe/ervin-dev-tools/internal/detect"
	"github.com/ahmedturbe/ervin-dev-tools/internal/omap"
	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
)

func mapOf(pairs ...any) *omap.Map { return omap.New(pairs...) }

func full() map[string]any {
	return form(`{"name": "shop", "infra": "infra",
		"apps": [{"type": "laravel", "folder": "backend", "mode": "new"}, {"type": "expo", "folder": "app", "mode": "new"},
		         {"type": "nextjs", "folder": "web", "mode": "new"}],
		"database": {"type": "postgres", "version": "17"}, "extras": {"redis": true, "mailpit": true},
		"phone": {"target": "android", "app_id": "com.example.shop"}, "queue": true}`)
}

// form is a form as the page sends it: JSON.
func form(text string) map[string]any {
	var value map[string]any
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		panic(err)
	}
	return value
}

func write(t *testing.T, root, path, text string) string {
	t.Helper()
	path = filepath.Join(root, path)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// quiet: the engine answers and no port is taken, whatever this computer has. It returns an empty project folder.
func quiet(t *testing.T) string {
	savedEngine, savedPort, savedWhich, savedMac, savedOut := getEngine, portInUse, which, plat.Mac, out
	savedContainer, savedStack := containerOnPort, stackPorts
	t.Cleanup(func() {
		getEngine, portInUse, which, plat.Mac, out = savedEngine, savedPort, savedWhich, savedMac, savedOut
		containerOnPort, stackPorts = savedContainer, savedStack
	})
	containerOnPort = func(int) *Stopped { return nil }
	stackPorts = func(string) map[string]int { return map[string]int{} }
	out = io.Discard
	getEngine = func(bool) compose.Engine {
		return compose.Engine{OK: true, Detail: "Docker 28", Argv: []string{"docker"}, ComposeArgv: []string{"docker", "compose"}}
	}
	portInUse = func(int) bool { return false }
	which = func(name string) string {
		if name == "npx" || name == "npm" || name == "node" {
			return "/usr/bin/" + name
		}
		return ""
	}
	return t.TempDir()
}

func filesOf(result Result) map[string]File {
	found := map[string]File{}
	for _, file := range result.Files {
		found[file.Rel] = file
	}
	return found
}

func mustPlan(t *testing.T, spec any, root string) Result {
	t.Helper()
	result, err := Plan(spec, root)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func commandsOf(result Result) []string {
	commands := []string{}
	for _, step := range Public(result)["steps"].([]map[string]any) {
		commands = append(commands, step["command"].(string))
	}
	return commands
}

func refused(t *testing.T, root, spec, words string) {
	t.Helper()
	_, err := Plan(form(spec), root)
	if err == nil || !strings.Contains(err.Error(), words) {
		t.Errorf("%s: want an error with %q, got %v", spec, words, err)
	}
}

func TestBadFormsAreRefusedWithAReason(t *testing.T) {
	root := quiet(t)
	refused(t, root, `{"name": "My Shop"}`, "project name")
	refused(t, root, `{"name": "shop", "apps": [{"type": "laravel", "folder": "../outside"}]}`, "not a folder name")
	refused(t, root, `{"name": "shop", "apps": [{"type": "laravel", "folder": "a/../../x"}]}`, "not a folder name")
	refused(t, root, `{"name": "shop", "apps": []}`, "at least one app")
	refused(t, root, `{"name": "shop", "apps": [{"type": "laravel", "folder": "a", "port": 8000}, {"type": "node", "folder": "b", "port": 8000}]}`, "used twice")
	refused(t, root, `{"name": "shop", "apps": [{"type": "laravel", "folder": "infra"}]}`, "share the folder")
	refused(t, root, `{"name": "shop", "apps": [{"type": "laravel", "folder": "a", "version": "5.6"}]}`, "not offered")
	refused(t, root, `{"name": "shop", "apps": [{"type": "nextjs", "folder": "Web App", "mode": "new"}]}`, "not a folder name")
	refused(t, root, `{"name": "shop", "apps": [{"type": "nextjs", "folder": "Web", "mode": "new"}]}`, "lowercase")
	refused(t, root, `{"name": "shop", "apps": [{"type": "expo", "folder": "a"}], "phone": {"target": "android", "app_id": "shop"}}`, "app id")
	refused(t, root, `{"name": "shop", "apps": [{"type": "rails"}]}`, "Unknown kind of app: rails.")
}

func TestMetroAlwaysGets8081(t *testing.T) {
	root := quiet(t)
	spec, err := Validate(form(`{"name": "shop", "apps": [{"type": "expo", "folder": "app", "port": 18081}]}`), root)
	if err != nil || spec.Apps[0].Port != 8081 {
		t.Fatal(spec, err)
	}
	refused(t, root, `{"name": "shop", "apps": [{"type": "expo", "folder": "app"}, {"type": "node", "folder": "api", "port": 8081}]}`, "used twice")
}

func TestANewAppNeverGoesIntoAFolderWithCode(t *testing.T) {
	root := quiet(t)
	write(t, root, "backend/composer.json", `{"require": {"laravel/framework": "^12"}}`)
	refused(t, root, `{"name": "shop", "apps": [{"type": "laravel", "folder": "backend", "mode": "new"}]}`, "already has files (a Laravel API)")
}

func TestExistingCodeNeedsFiles(t *testing.T) {
	root := quiet(t)
	os.Mkdir(filepath.Join(root, "backend"), 0o755)
	refused(t, root, `{"name": "shop", "apps": [{"type": "laravel", "folder": "backend", "mode": "existing"}]}`, "is empty")
}

func TestIOSOnlyOnAMac(t *testing.T) {
	root := quiet(t)
	plat.Mac = false
	refused(t, root, `{"name": "shop", "apps": [{"type": "expo", "folder": "app"}], "phone": {"target": "ios"}}`, "only on a Mac")
}

func TestSuggestionFindsTheAppsAlreadyThere(t *testing.T) {
	root := quiet(t)
	write(t, root, "backend/composer.json", `{"require": {"laravel/framework": "^12"}}`)
	write(t, root, "mobile/package.json", `{"dependencies": {"expo": "54", "react-native": "0.81"}}`)
	write(t, root, "site/package.json", `{"dependencies": {"next": "16"}}`)
	write(t, root, "node_modules/x/package.json", `{}`)
	data, _ := json.Marshal(Suggest(root))
	var suggestion map[string]any
	json.Unmarshal(data, &suggestion)
	found := []string{}
	for _, app := range suggestion["apps"].([]any) {
		a := app.(map[string]any)
		found = append(found, a["type"].(string)+" "+a["folder"].(string)+" "+a["mode"].(string))
	}
	if want := []string{"laravel backend existing", "expo mobile existing", "nextjs site existing"}; !slices.Equal(found, want) {
		t.Errorf("apps %v, want %v", found, want)
	}
	if target := suggestion["phone"].(map[string]any)["target"]; target != "android" {
		t.Errorf("phone %v", target)
	}
	if _, err := Validate(suggestion, root); err != nil { // the suggestion itself passes the checks
		t.Error(err)
	}
}

func TestTwoFoundAppsOfOneKindGetDifferentPorts(t *testing.T) {
	root := quiet(t)
	write(t, root, "a/package.json", `{"dependencies": {"express": "5"}}`)
	write(t, root, "b/package.json", `{"dependencies": {"express": "5"}}`)
	data, _ := json.Marshal(Suggest(root))
	if !strings.Contains(string(data), `"port":4000`) || !strings.Contains(string(data), `"port":4001`) {
		t.Error(string(data))
	}
}

func TestAFullStack(t *testing.T) {
	root := quiet(t)
	result := mustPlan(t, full(), root)
	files := filesOf(result)
	names := []string{}
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	if want := []string{".edt.json", "infra/.env", "infra/.env.example", "infra/.gitignore", "infra/compose.yaml", "infra/docker/backend/Dockerfile"}; !slices.Equal(names, want) {
		t.Fatalf("files %v", names)
	}
	text := files["infra/compose.yaml"].Content
	for _, line := range []string{"name: shop", `"127.0.0.1:8000:8000"`, `"../backend:/app"`, `"../web:/app"`, "condition: service_healthy",
		`"php artisan queue:work --tries=3"`,
		`API_INTERNAL_URL: "http://backend:8000"`, `"postgres_data:/var/lib/postgresql/data"`,
		// not `artisan serve`: it drops the settings above and the app would fall back to its own .env
		`"cd public && exec php -S 0.0.0.0:8000 ../vendor/laravel/framework/src/Illuminate/Foundation/resources/server.php"`} {
		if !strings.Contains(text, line) {
			t.Errorf("compose.yaml lacks %s", line)
		}
	}
	// The new Laravel app gets the stack's settings in its own .env, so its tests keep phpunit.xml's database.
	if strings.Contains(text, "DB_") || strings.Contains(text, "REDIS_HOST") || strings.Contains(text, "MAIL_") {
		t.Errorf("settings in the container's environment win over phpunit.xml:\n%s", text)
	}
	var settings string
	for _, step := range Public(result)["steps"].([]map[string]any) {
		if strings.Contains(step["title"].(string), "backend/.env") {
			settings = step["command"].(string)
		}
	}
	for _, words := range []string{"DB_CONNECTION=pgsql DB_HOST=postgres DB_PORT=5432 DB_DATABASE=shop DB_USERNAME=shop DB_PASSWORD=••••••••",
		"REDIS_HOST=redis", "CACHE_STORE=redis", "MAIL_HOST=mailpit", "APP_URL=http://localhost:8000"} {
		if !strings.Contains(settings, words) {
			t.Errorf("the .env step %q lacks %q", settings, words)
		}
	}
	if strings.Contains(strings.ReplaceAll(strings.Split(text, "volumes:\n  postgres_data")[0], "/app", ""), "app:") {
		t.Error("the Expo app runs on the computer, not in a container")
	}
	if !regexp.MustCompile(`POSTGRES_PASSWORD=\S{16,}`).MatchString(files["infra/.env"].Content) {
		t.Error(files["infra/.env"].Content)
	}
	if !strings.Contains(files["infra/.gitignore"].Content, ".env") {
		t.Error("no .gitignore for .env")
	}
	var edt map[string]any
	json.Unmarshal([]byte(files[".edt.json"].Content), &edt)
	if dirs, _ := json.Marshal(edt["containers"].(map[string]any)["compose_dirs"]); string(dirs) != `["infra"]` {
		t.Error(string(dirs))
	}
	mobile := edt["mobile"].(map[string]any)
	if tunnels, _ := json.Marshal(mobile["tunnels"]); string(tunnels) != "[3000,8000,8025,8081]" {
		t.Error(string(tunnels))
	}
	if mobile["app_id"] != "com.example.shop" || mobile["needs_service"] != "backend" {
		t.Error(mobile)
	}
}

func TestTheComposeFileIsWrittenInOrder(t *testing.T) {
	root := quiet(t)
	text := filesOf(mustPlan(t, form(`{"name": "shop", "apps": [], "database": {"type": "postgres"}}`), root))["infra/compose.yaml"].Content
	want := `name: shop
services:
  postgres:
    image: "postgres:17"
    restart: unless-stopped
    environment:
      POSTGRES_DB: "${POSTGRES_DB}"
      POSTGRES_USER: "${POSTGRES_USER}"
      POSTGRES_PASSWORD: "${POSTGRES_PASSWORD}"
    ports:
      - "127.0.0.1:5432:5432"
    volumes:
      - "postgres_data:/var/lib/postgresql/data"
    healthcheck:
      test:
        - CMD-SHELL
        - "pg_isready -U $${POSTGRES_USER} -d $${POSTGRES_DB}"
      interval: "5s"
      timeout: "5s"
      retries: 20
volumes:
  postgres_data: {}
`
	if !strings.HasSuffix(text, want) {
		t.Errorf("compose.yaml:\n%s", text)
	}
}

func TestStepsUseTheStandardInstallers(t *testing.T) {
	root := quiet(t)
	commands := commandsOf(mustPlan(t, full(), root))
	for _, part := range []string{"composer create-project --prefer-dist laravel/laravel .", "create-expo-app@latest app --yes",
		"create-next-app@latest . --yes"} {
		if !slices.ContainsFunc(commands, func(c string) bool { return strings.Contains(c, part) }) {
			t.Errorf("no step with %q in %v", part, commands)
		}
	}
	if !slices.ContainsFunc(commands, func(c string) bool { return strings.HasPrefix(c, "docker compose up -d --build --wait") }) {
		t.Error("no compose up")
	}
	if !strings.HasSuffix(commands[len(commands)-1], "php artisan migrate --force") {
		t.Error(commands[len(commands)-1])
	}
}

func TestANewNodeAppGetsAServerThatRuns(t *testing.T) {
	root := quiet(t)
	result := mustPlan(t, form(`{"name": "shop", "apps": [{"type": "node", "folder": "api"}, {"type": "nextjs", "folder": "web"}]}`), root)
	files := filesOf(result)
	var pkg map[string]any
	json.Unmarshal([]byte(files["api/package.json"].Content), &pkg)
	if pkg["name"] != "api" || pkg["scripts"].(map[string]any)["dev"] != "node --watch index.js" {
		t.Error(pkg)
	}
	if !strings.Contains(files["api/index.js"].Content, "process.env.PORT") {
		t.Error("the starter does not read PORT")
	}
	commands := commandsOf(result)
	if slices.ContainsFunc(commands, func(c string) bool { return strings.Contains(c, "npm init") }) {
		t.Error("npm init")
	}
	// create-next-app also writes next to its folder: it works in /tmp/app, where it may
	web := filepath.Join(root, "web")
	if want := "docker compose run --rm --no-deps -v " + web + ":/tmp/app -w /tmp/app web npx --yes create-next-app@latest . --yes"; !slices.Contains(commands, want) {
		t.Errorf("no %q in %v", want, commands)
	}
}

func TestPasswordsNeverReachThePage(t *testing.T) {
	root := quiet(t)
	result := mustPlan(t, full(), root)
	password := detect.ParseEnv(filesOf(result)["infra/.env"].Content)["POSTGRES_PASSWORD"]
	page, _ := json.Marshal(Public(result))
	if password == "" || strings.Contains(string(page), password) {
		t.Error("the password reaches the page")
	}
	if !strings.Contains(string(page), "POSTGRES_PASSWORD=••••••••") {
		t.Error("the .env is not shown masked")
	}
}

func TestAnExistingEnvKeepsItsPasswords(t *testing.T) {
	root := quiet(t)
	write(t, root, "infra/.env", "POSTGRES_PASSWORD=kept-from-before\n")
	env := filesOf(mustPlan(t, full(), root))["infra/.env"]
	if !env.Exists || !strings.Contains(env.Content, "POSTGRES_PASSWORD=kept-from-before") {
		t.Error(env)
	}
}

func TestPostgres18MountsItsNewDataFolder(t *testing.T) {
	root := quiet(t)
	spec := full()
	spec["database"] = map[string]any{"type": "postgres", "version": "18"}
	if text := filesOf(mustPlan(t, spec, root))["infra/compose.yaml"].Content; !strings.Contains(text, `"postgres_data:/var/lib/postgresql"`+"\n") {
		t.Error(text)
	}
}

func TestMySQLWiresTheApps(t *testing.T) {
	root := quiet(t)
	result := mustPlan(t, form(`{"name": "blog", "apps": [{"type": "laravel", "folder": "api"}, {"type": "node", "folder": "worker"}],
		"database": {"type": "mariadb"}}`), root)
	if !slices.ContainsFunc(commandsOf(result), func(c string) bool { return strings.Contains(c, "DB_CONNECTION=mariadb DB_HOST=mariadb") }) {
		t.Errorf("steps %v", commandsOf(result))
	}
	text := filesOf(result)["infra/compose.yaml"].Content
	for _, line := range []string{`DATABASE_URL: "mysql://${DB_USER}:${DB_PASSWORD}@mariadb:3306/${DB_NAME}"`, `"mariadb_data:/var/lib/mysql"`} {
		if !strings.Contains(text, line) {
			t.Errorf("compose.yaml lacks %s", line)
		}
	}
}

func TestExistingAppsGetTheirDependenciesInstalled(t *testing.T) {
	root := quiet(t)
	write(t, root, "backend/composer.json", `{"require": {"laravel/framework": "^12"}}`)
	write(t, root, "app/package.json", `{"dependencies": {"expo": "54"}}`)
	write(t, root, "app/bun.lock", "")
	commands := commandsOf(mustPlan(t, form(`{"name": "shop", "apps": [{"type": "laravel", "folder": "backend", "mode": "existing"},
		{"type": "expo", "folder": "app", "mode": "existing"}], "database": {"type": "postgres"}}`), root))
	if !slices.Contains(commands, "docker compose run --rm --no-deps backend composer install") || !slices.Contains(commands, "bun install") {
		t.Error(commands)
	}
	if slices.ContainsFunc(commands, func(c string) bool { return strings.Contains(c, "migrate") }) {
		t.Error("migrations of existing code are the developer's call")
	}
}

func TestWithoutNodeAnExpoAppCannotBeCreated(t *testing.T) {
	root := quiet(t)
	which = func(string) string { return "" }
	preview := Public(mustPlan(t, full(), root))
	if preview["can_create"] != false || !slices.ContainsFunc(preview["warnings"].([]string), func(w string) bool { return strings.HasPrefix(w, "Node.js is needed") }) {
		t.Error(preview["warnings"])
	}
}

func TestWithoutAnEngineNothingRuns(t *testing.T) {
	root := quiet(t)
	getEngine = func(bool) compose.Engine {
		return compose.Engine{OK: false, Detail: "the engine is not running", Argv: []string{"docker"}}
	}
	if preview := Public(mustPlan(t, full(), root)); preview["can_create"] != false {
		t.Error(preview["warnings"])
	}
}

func TestPortsInUseAreNamed(t *testing.T) {
	root := quiet(t)
	portInUse = func(port int) bool { return port == 5432 }
	if warnings := mustPlan(t, full(), root).Warnings; !slices.ContainsFunc(warnings, func(w string) bool { return strings.Contains(w, "port 5432") }) {
		t.Error(warnings)
	}
}

func TestStringsThatYAMLWouldMisreadAreQuoted(t *testing.T) {
	text := ToYAML(mapOf("a", "80:80", "b", "yes", "c", "${X}", "d", "plain", "e", 5, "f", true, "g", []any{}, "h", mapOf()), 0)
	want := []string{`a: "80:80"`, `b: "yes"`, `c: "${X}"`, "d: plain", "e: 5", "f: true", "g: []", "h: {}"}
	if got := strings.Split(text, "\n"); !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}

func TestNestedListsOfMaps(t *testing.T) {
	text := ToYAML(mapOf("s", []any{mapOf("k", "v", "m", mapOf("x", 1)), "z"}), 0)
	if want := "s:\n  - k: v\n    m:\n      x: 1\n  - z"; text != want {
		t.Errorf("%q", text)
	}
}

func TestFilesAreWrittenOnceAndNeverOverwritten(t *testing.T) {
	root := quiet(t)
	write(t, root, ".edt.json", "{\"name\": \"mine\"}\n")
	result := mustPlan(t, form(`{"name": "shop", "apps": [], "database": {"type": "postgres"}}`), root)
	result.Steps = nil
	if code := Run(result); code != 0 {
		t.Fatal(code)
	}
	if data, _ := os.ReadFile(filepath.Join(root, ".edt.json")); string(data) != "{\"name\": \"mine\"}\n" {
		t.Error(string(data))
	}
	if !plat.Exists(filepath.Join(root, "infra", "compose.yaml")) {
		t.Error("no compose.yaml")
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(filepath.Join(root, "infra", ".env")); err != nil || info.Mode().Perm() != 0o600 {
			t.Error("the .env is not this user's only", err)
		}
	}
}

func TestEnvKeyAndAppIDOnlyFillWhatIsMissing(t *testing.T) {
	root := quiet(t)
	env := write(t, root, "app/.env", "EXPO_PUBLIC_API_URL=http://mine\n")
	if done, _ := SetEnvKey(env, "EXPO_PUBLIC_API_URL", "http://localhost:8000"); done {
		t.Error("an existing key was changed")
	}
	if done, _ := SetEnvKey(env, "OTHER", "1"); !done {
		t.Error("a missing key was not added")
	}
	if data, _ := os.ReadFile(env); string(data) != "EXPO_PUBLIC_API_URL=http://mine\nOTHER=1\n" {
		t.Errorf("%q", data)
	}
	appJSON := write(t, root, "app/app.json", `{"expo": {"name": "Shop", "ios": {"bundleIdentifier": "com.mine"}, "version": 1.0}}`)
	if done, err := SetAppID(appJSON, "com.example.shop"); !done || err != nil {
		t.Fatal(done, err)
	}
	data, _ := os.ReadFile(appJSON)
	want := "{\n  \"expo\": {\n    \"name\": \"Shop\",\n    \"ios\": {\n      \"bundleIdentifier\": \"com.mine\"\n    },\n" +
		"    \"version\": 1.0,\n    \"android\": {\n      \"package\": \"com.example.shop\"\n    }\n  }\n}\n"
	if string(data) != want {
		t.Errorf("app.json:\n%s", data) // an id already set stays; the rest keeps its order and numbers
	}
}

func TestAFailingStepStopsTheRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	root := quiet(t)
	result := mustPlan(t, form(`{"name": "shop", "apps": [], "database": {"type": "postgres"}}`), root)
	result.Steps = []Step{{Title: "fails", Argv: []string{"sh", "-c", "exit 3"}, Cwd: root},
		{Title: "never", Argv: []string{"sh", "-c", "touch ran"}, Cwd: root}}
	if code := Run(result); code != 3 {
		t.Error(code)
	}
	if plat.Exists(filepath.Join(root, "ran")) {
		t.Error("the step after the failing one ran")
	}
}

func TestAPlanSurvivesTheFileToTheJob(t *testing.T) {
	root := quiet(t)
	result := mustPlan(t, full(), root)
	data, _ := json.Marshal(result)
	var back Result
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	again, _ := json.Marshal(back)
	if string(again) != string(data) {
		t.Error("the plan changes on its way to the job")
	}
}

func TestComposeReadsTheFile(t *testing.T) {
	engine := compose.GetEngine(false)
	if !engine.OK || !engine.Compose || os.Getenv("EDT_COMPOSE_CHECK") == "" {
		t.Skip("set EDT_COMPOSE_CHECK=1 with a container engine to let Compose check the file")
	}
	root := quiet(t)
	getEngine = func(bool) compose.Engine { return engine }
	result := mustPlan(t, full(), root)
	for _, file := range result.Files {
		write(t, root, file.Rel, file.Content)
	}
	data, problem := compose.Config(filepath.Join(root, "infra"))
	if problem != "" {
		t.Fatal(problem)
	}
	names := []string{}
	for name := range data["services"].(map[string]any) {
		names = append(names, name)
	}
	slices.Sort(names)
	if want := []string{"backend", "backend-queue", "mailpit", "postgres", "redis", "web"}; !slices.Equal(names, want) {
		t.Error(names)
	}
}
