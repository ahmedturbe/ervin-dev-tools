package blueprint

// A project that already exists: the setup reads what its apps need from their own files.

import (
	"encoding/json"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/ahmedturbe/ervin-dev-tools/internal/detect"
	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
)

// suggestion is Suggest's answer as the page gets it.
func suggestion(t *testing.T, root string) map[string]any {
	t.Helper()
	data, _ := json.Marshal(Suggest(root))
	var value map[string]any
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatal(err)
	}
	return value
}

// localServer: a database answers on these ports, with this greeting.
func localServer(t *testing.T, greeting string, ports ...int) {
	saved := serverVersion
	t.Cleanup(func() { serverVersion = saved })
	serverVersion = func(port int) string {
		if slices.Contains(ports, port) {
			return greeting
		}
		return ""
	}
	portInUse = func(port int) bool { return slices.Contains(ports, port) }
}

func TestComposerConstraints(t *testing.T) {
	for _, c := range []struct {
		constraint, version string
		want                bool
	}{
		{"^8.3", "8.4", true}, {"^8.3", "8.2", false}, {"^8.4", "8.5", true}, {"~8.4.28", "8.4", true}, {"~8.4.28", "8.5", false},
		{"~8.4", "8.5", true}, {"~8.4.28 || ^8.5.13", "8.5", true}, {">=8.2 <8.4", "8.3", true}, {">=8.2,<8.4", "8.4", false},
		{"8.3.*", "8.3", true}, {"8.3.*", "8.4", false}, {"^7.4|^8.0", "8.4", true}, {">=7.2 <8.0", "8.4", false}, {"*", "8.2", true},
	} {
		if got := Allows(c.constraint, c.version); got != c.want {
			t.Errorf("Allows(%q, %s) = %v", c.constraint, c.version, got)
		}
	}
	for constraint, want := range map[string]string{"^8.3": "8.4", "^8.4": "8.4", "~8.4.28 || ^8.5.13": "8.4", "^8.5": "8.5",
		"~8.2.0": "8.2", ">=7.2 <8.0": "", "": "8.4"} {
		if got := fitPHP(constraint); got != want {
			t.Errorf("fitPHP(%q) = %q, want %q", constraint, got, want)
		}
	}
}

func TestAnExistingLaravelAppIsReadFromItsOwnFiles(t *testing.T) {
	root := quiet(t)
	localServer(t, "8.0.46-0ubuntu0.24.04.6", 3306, 8000)
	write(t, root, "composer.json", `{"require": {"php": "^8.3", "laravel/framework": "^13.0"}}`)
	write(t, root, "composer.lock", `{"packages": [{"name": "x/y", "require": {"ext-imagick": "*", "ext-mbstring": "*", "ext-pdo_mysql": "*"}}]}`)
	write(t, root, ".env", "DB_CONNECTION=mysql\nDB_HOST=127.0.0.1\nDB_PORT=3306\nDB_DATABASE=shop_l13\nDB_USERNAME=shop\n"+
		"DB_PASSWORD=secret\nQUEUE_CONNECTION=database\nCACHE_STORE=database\nREDIS_HOST=127.0.0.1\nMAIL_MAILER=log\n")
	write(t, root, "routes/console.php", "<?php\nSchedule::command('reports:send')->daily();\n")
	s := suggestion(t, root)
	app := s["apps"].([]any)[0].(map[string]any)
	if app["version"] != "8.4" || app["port"] != float64(8001) {
		t.Errorf("app %v: want PHP 8.4 on 8001 (8000 is taken)", app)
	}
	db := s["database"].(map[string]any)
	if db["type"] != "mysql" || db["version"] != "8.4" || db["port"] != float64(3307) || db["copy"] != true {
		t.Errorf("database %v: want MySQL 8.4 on 3307 (3306 is the app's own), with its data copied", db)
	}
	extras := s["extras"].(map[string]any)
	if extras["redis"] != false || extras["mailpit"] != false || s["queue"] != true || s["scheduler"] != true {
		t.Errorf("extras %v queue %v scheduler %v", extras, s["queue"], s["scheduler"])
	}
	if from, _ := s["copy_from"].(string); !strings.Contains(from, "MySQL 8.0.46") || !strings.Contains(from, "shop_l13") {
		t.Errorf("copy_from %q", from)
	}
	notes := strings.Join(func() []string {
		found := []string{}
		for _, note := range s["found"].([]any) {
			found = append(found, note.(string))
		}
		return found
	}(), "\n")
	for _, words := range []string{"PHP 8.4: composer.json asks for ^8.3", "imagick", "Port 8000 is taken", "copies the data", "No Mailpit"} {
		if !strings.Contains(notes, words) {
			t.Errorf("notes lack %q:\n%s", words, notes)
		}
	}

	result := mustPlan(t, s, root)
	files := filesOf(result)
	if dockerfile := files["infra/docker/"+result.Spec.Apps[0].Service+"/Dockerfile"].Content; !strings.Contains(dockerfile, "opcache imagick") ||
		strings.Contains(dockerfile, "mbstring") {
		t.Errorf("Dockerfile:\n%s", dockerfile)
	}
	compose := files["infra/compose.yaml"].Content
	// The app keeps its own .env: the container gets only the way to the stack, the database keeps the app's name.
	if !strings.Contains(compose, "DB_HOST: mysql") || !strings.Contains(compose, `DB_USERNAME: "${DB_USER}"`) ||
		strings.Contains(compose, "DB_CONNECTION") || strings.Contains(compose, "DB_DATABASE") || strings.Contains(compose, "APP_URL") ||
		strings.Contains(compose, "QUEUE_CONNECTION") || !strings.Contains(compose, `"127.0.0.1:3307:3306"`) {
		t.Errorf("compose.yaml:\n%s", compose)
	}
	if !strings.Contains(files["infra/.env"].Content, "DB_NAME=shop_l13\n") {
		t.Errorf("infra/.env:\n%s", files["infra/.env"].Content)
	}
	var copy *CopyStep
	for _, step := range result.Steps {
		if step.Copy != nil {
			copy = step.Copy
		}
	}
	if copy == nil {
		t.Fatalf("no copy step: %v", commandsOf(result))
	}
	dump := strings.Join(copy.Dump, " ")
	for _, words := range []string{"-e MYSQL_PWD mysql:8.0 mysqldump", "--port 3306 --user shop", "--single-transaction", "shop_l13"} {
		if !strings.Contains(dump, words) {
			t.Errorf("dump %q lacks %q", dump, words)
		}
	}
	if copy.Source.EnvFile != filepath.Join(root, ".env") || strings.Contains(dump, "secret") {
		t.Errorf("the password must be read from .env when the copy runs, never kept: %+v", copy)
	}
	plan, _ := json.Marshal(Public(result))
	if strings.Contains(string(plan), "secret") {
		t.Error("the password reached the page")
	}
	if slices.ContainsFunc(commandsOf(result), func(c string) bool { return strings.Contains(c, "migrate") }) {
		t.Error("migrations of existing code are the developer's call")
	}
	if len(result.Warnings) > 0 {
		t.Errorf("warnings %v", result.Warnings)
	}
}

func TestADatabaseThatIsDownCanStillBeCopiedLater(t *testing.T) {
	root := quiet(t)
	localServer(t, "")
	write(t, root, "composer.json", `{"require": {"php": "^8.3", "laravel/framework": "^13.0"}}`)
	write(t, root, ".env", "DB_CONNECTION=mysql\nDB_HOST=127.0.0.1\nDB_PORT=3307\nDB_DATABASE=tefsir\n")
	s := suggestion(t, root)
	db := s["database"].(map[string]any)
	if db["type"] != "mysql" || db["copy"] != false || s["copy_from"] == nil || db["port"] != float64(3306) {
		t.Errorf("database %v copy_from %v", db, s["copy_from"])
	}
	db["copy"] = true
	result := mustPlan(t, s, root)
	if !slices.ContainsFunc(result.Warnings, func(w string) bool { return strings.Contains(w, "Nothing answers on port 3307") }) {
		t.Errorf("warnings %v", result.Warnings)
	}
}

func TestSQLiteStaysInTheProject(t *testing.T) {
	root := quiet(t)
	write(t, root, "composer.json", `{"require": {"php": "^8.4", "laravel/framework": "^13.0"}}`)
	write(t, root, ".env", "DB_CONNECTION=sqlite\nDB_DATABASE="+filepath.Join(root, "database", "database.sqlite")+"\nMAIL_MAILER=log\n")
	s := suggestion(t, root)
	if db := s["database"].(map[string]any); db["type"] != "none" {
		t.Errorf("database %v", db)
	}
	result := mustPlan(t, s, root)
	compose := filesOf(result)["infra/compose.yaml"].Content
	if runtime.GOOS != "windows" && !strings.Contains(compose, `"..:`+filepath.ToSlash(root)+`"`) || strings.Contains(compose, "DB_") {
		t.Errorf("the full path is the same file through a second mount, and DB_DATABASE stays the app's own:\n%s", compose)
	}

	write(t, root, ".env", "DB_CONNECTION=sqlite\nDB_DATABASE="+filepath.Join(filepath.Dir(root), "else.sqlite")+"\n") // a full path on every system
	if result := mustPlan(t, s, root); !slices.ContainsFunc(result.Warnings, func(w string) bool { return strings.Contains(w, "can't be seen") }) {
		t.Errorf("warnings %v", result.Warnings)
	}
}

func TestAMariaDBServerGetsMariaDB(t *testing.T) {
	root := quiet(t)
	localServer(t, "5.5.5-10.4.32-MariaDB", 3306)
	write(t, root, "backend/composer.json", `{"require": {"laravel/framework": "^11.0"}}`)
	write(t, root, "backend/.env", "DB_CONNECTION=mysql\nDB_DATABASE=clinic\nDB_USERNAME=root\nDB_PASSWORD=\n")
	s := suggestion(t, root)
	if db := s["database"].(map[string]any); db["type"] != "mariadb" || db["version"] != "11.8" {
		t.Errorf("database %v", db)
	}
	if from := s["copy_from"].(string); !strings.Contains(from, "MariaDB 10.4.32") {
		t.Errorf("copy_from %q", from)
	}
	result := mustPlan(t, s, root)
	var copy *CopyStep
	for _, step := range result.Steps {
		if step.Copy != nil {
			copy = step.Copy
		}
	}
	if copy == nil || !strings.Contains(strings.Join(copy.Dump, " "), "mariadb:11.8 mariadb-dump") ||
		!strings.Contains(strings.Join(copy.Load, " "), "exec mariadb -uroot") {
		t.Errorf("copy %+v", copy)
	}
}

func TestDataIsCopiedOnlyBetweenTheSameKind(t *testing.T) {
	root := quiet(t)
	localServer(t, "8.0.46", 3306)
	write(t, root, "composer.json", `{"require": {"laravel/framework": "^13.0"}}`)
	write(t, root, ".env", "DB_CONNECTION=mysql\nDB_DATABASE=shop\n")
	s := suggestion(t, root)
	s["database"] = map[string]any{"type": "postgres", "version": "17", "copy": true}
	result := mustPlan(t, s, root)
	if !slices.ContainsFunc(result.Warnings, func(w string) bool { return strings.Contains(w, "can't be copied") }) ||
		slices.ContainsFunc(result.Steps, func(s Step) bool { return s.Copy != nil }) {
		t.Errorf("warnings %v", result.Warnings)
	}
}

func TestABareReactNativeAppKeepsItsAppID(t *testing.T) {
	root := quiet(t)
	write(t, root, "package.json", `{"dependencies": {"react-native": "0.88.0"}}`)
	write(t, root, "android/app/build.gradle", "android {\n  defaultConfig {\n    applicationId \"com.asistent\"\n  }\n}\n")
	s := suggestion(t, root)
	if phone := s["phone"].(map[string]any); phone["app_id"] != "com.asistent" || phone["target"] != "android" {
		t.Errorf("phone %v", phone)
	}
	result := mustPlan(t, s, root)
	if slices.ContainsFunc(result.Steps, func(s Step) bool { return s.AppID != nil || s.EnvKey != nil }) {
		t.Errorf("a bare app's id and settings are in android/ and ios/: %v", commandsOf(result))
	}
	if settings := filesOf(result)[".edt.json"].Content; !strings.Contains(settings, `"app_id": "com.asistent"`) {
		t.Errorf(".edt.json:\n%s", settings)
	}
}

func TestAStoppedContainerWithTheDataIsStartedForTheCopy(t *testing.T) {
	root := quiet(t)
	localServer(t, "8.0.46", 3306)
	containerOnPort = func(port int) *Stopped {
		if port == 3307 {
			return &Stopped{"tefsir-mysql", "mysql:8.4"}
		}
		return nil
	}
	write(t, root, "composer.json", `{"require": {"laravel/framework": "^13.0"}}`)
	write(t, root, ".env", "DB_CONNECTION=mysql\nDB_HOST=127.0.0.1\nDB_PORT=3307\nDB_DATABASE=tefsir\nDB_USERNAME=tefsir\n")
	s := suggestion(t, root)
	db := s["database"].(map[string]any)
	if db["copy"] != true || db["port"] != float64(3308) || !strings.Contains(s["copy_from"].(string), "stopped container tefsir-mysql") {
		t.Errorf("database %v copy_from %v", db, s["copy_from"])
	}
	result := mustPlan(t, s, root)
	var copy *CopyStep
	for _, step := range result.Steps {
		if step.Copy != nil {
			copy = step.Copy
		}
	}
	if copy == nil || copy.Start != "tefsir-mysql" || !strings.Contains(strings.Join(copy.Dump, " "), "MYSQL_PWD mysql:8.4 mysqldump") {
		t.Fatalf("copy %+v", copy)
	}
	if len(result.Warnings) > 0 {
		t.Errorf("a stopped container is started by the copy, so nothing to warn about: %v", result.Warnings)
	}

	// Without the copy, the run ends by saying where the data is.
	s["database"].(map[string]any)["copy"] = false
	if hint := emptyDatabaseHint(mustPlan(t, s, root)); !strings.Contains(hint, "tick “Copy the data”") || !strings.Contains(hint, "tefsir-mysql") {
		t.Errorf("hint %q", hint)
	}
}

func TestASecondSetupShowsThePortsOfTheStackItMade(t *testing.T) {
	root := quiet(t)
	localServer(t, "8.0.46", 3306, 8000)
	write(t, root, "composer.json", `{"require": {"laravel/framework": "^13.0"}}`)
	write(t, root, ".env", "DB_CONNECTION=mysql\nDB_HOST=127.0.0.1\nDB_PORT=3307\nDB_DATABASE=tefsir\n")
	write(t, root, "infra/compose.yaml", "services: {}\n")
	stackPorts = func(string) map[string]int { return map[string]int{"laravel": 8000, "mysql": 3308} }
	s := suggestion(t, root)
	if app, db := s["apps"].([]any)[0].(map[string]any), s["database"].(map[string]any); app["port"] != float64(8000) || db["port"] != float64(3308) {
		t.Errorf("app %v database %v: want the stack's own 8000 and 3308", app, db)
	}
	result := mustPlan(t, s, root)
	if slices.ContainsFunc(result.Warnings, func(w string) bool { return strings.Contains(w, "Already in use") }) {
		t.Errorf("the kept stack's ports are its own: %v", result.Warnings)
	}
	if settings := filesOf(result)[".edt.json"].Content; !strings.Contains(settings, `"label": "Laravel API"`) {
		t.Errorf(".edt.json:\n%s", settings)
	}
}

func TestTheTestsKeepTheirOwnDatabase(t *testing.T) {
	root := quiet(t)
	localServer(t, "8.4.3", 3306)
	write(t, root, "composer.json", `{"require": {"laravel/framework": "^13.0"}}`)
	write(t, root, ".env", "DB_CONNECTION=mysql\nDB_HOST=127.0.0.1\nDB_DATABASE=tefsir\nDB_USERNAME=root\nDB_PASSWORD=x\nMAIL_MAILER=log\n")
	write(t, root, "phpunit.xml", `<phpunit><php>
		<env name="APP_ENV" value="testing"/>
		<!-- <env name="DB_DATABASE" value=":memory:"/> -->
		<env name="DB_CONNECTION" value="mysql"/>
		<env name="DB_DATABASE" value="tefsir-lokalno-test"/>
		<env name="MAIL_MAILER" value="array"/>
	</php></phpunit>`)
	s := suggestion(t, root)
	result := mustPlan(t, s, root)
	steps := commandsOf(result)
	if !slices.ContainsFunc(steps, func(c string) bool {
		return strings.Contains(c, "exec -T -e TEST_DB=tefsir-lokalno-test mysql sh -c") && strings.Contains(c, "GRANT ALL ON")
	}) {
		t.Errorf("no test database: %v", steps)
	}
	if len(result.Warnings) > 0 {
		t.Errorf("warnings %v", result.Warnings)
	}

	// Mailpit sets MAIL_MAILER in the container, which phpunit.xml sets for the tests too: the page says so.
	s["extras"].(map[string]any)["mailpit"] = true
	if result := mustPlan(t, s, root); !slices.ContainsFunc(result.Warnings, func(w string) bool { return strings.Contains(w, "phpunit.xml sets MAIL_MAILER") }) {
		t.Errorf("warnings %v", result.Warnings)
	}

	// Tests in SQLite (Laravel's own default) need nothing from the stack.
	write(t, root, "phpunit.xml", `<phpunit><php><env name="DB_CONNECTION" value="sqlite"/><env name="DB_DATABASE" value=":memory:"/></php></phpunit>`)
	if steps := commandsOf(mustPlan(t, suggestion(t, root), root)); slices.ContainsFunc(steps, func(c string) bool { return strings.Contains(c, "TEST_DB") }) {
		t.Errorf("steps %v", steps)
	}
}

func TestSetEnvValuesFillsLaravelsEnv(t *testing.T) {
	root := t.TempDir()
	path := write(t, root, ".env", "APP_NAME=Laravel\nDB_CONNECTION=sqlite\n# DB_HOST=127.0.0.1\n# DB_PORT=3306\n")
	changed, err := SetEnvValues(path, [][2]string{{"DB_CONNECTION", "pgsql"}, {"DB_HOST", "postgres"}, {"DB_PORT", "5432"}, {"REDIS_HOST", "redis"}})
	text := detect.ReadText(path)
	if err != nil || changed != 4 || text != "APP_NAME=Laravel\nDB_CONNECTION=pgsql\nDB_HOST=postgres\nDB_PORT=5432\nREDIS_HOST=redis\n" {
		t.Errorf("%d %v\n%s", changed, err, text)
	}
	if again, _ := SetEnvValues(path, [][2]string{{"DB_HOST", "postgres"}}); again != 0 {
		t.Error("a second run changes nothing")
	}
}

func TestViteRunsInItsOwnContainer(t *testing.T) {
	root := quiet(t)
	write(t, root, "composer.json", `{"require": {"laravel/framework": "^13.0"}}`)
	write(t, root, ".env", "DB_CONNECTION=sqlite\n")
	write(t, root, "package.json", `{"devDependencies": {"vite": "^8.0.0", "laravel-vite-plugin": "^3.1"}, "engines": {"node": ">=24"}}`)
	write(t, root, "node_modules/vite/package.json", `{}`)
	s := suggestion(t, root)
	if s["vite"] != true {
		t.Fatalf("vite %v", s["vite"])
	}
	result := mustPlan(t, s, root)
	compose := filesOf(result)["infra/compose.yaml"].Content
	for _, words := range []string{"laravel-vite:", `image: "node:24"`, "init: true", "LARAVEL_SAIL: \"1\"", `VITE_PORT: "5173"`,
		`"127.0.0.1:5173:5173"`, `command: "npm run dev"`} {
		if !strings.Contains(compose, words) {
			t.Errorf("compose.yaml lacks %s:\n%s", words, compose)
		}
	}
	installs := slices.ContainsFunc(commandsOf(result), func(c string) bool { return strings.Contains(c, "laravel-vite npm install") })
	if installs != !plat.Linux { // on Linux the computer's node_modules works in the container
		t.Errorf("npm install %v: %v", installs, commandsOf(result))
	}

	// Without Vite, a public/hot that points nowhere is named.
	s["vite"] = false
	write(t, root, "public/hot", "http://127.0.0.1:5173")
	if result := mustPlan(t, s, root); !slices.ContainsFunc(result.Warnings, func(w string) bool { return strings.Contains(w, "public/hot") }) {
		t.Errorf("warnings %v", result.Warnings)
	}
}

func TestNodeVersionFromTheApp(t *testing.T) {
	root := t.TempDir()
	if v := nodeVersion(root); v != "22" {
		t.Errorf("nothing said: %s", v)
	}
	write(t, root, ".nvmrc", "v20.19.0\n")
	if v := nodeVersion(root); v != "20" {
		t.Errorf(".nvmrc: %s", v)
	}
}

func TestTheStacksOwnFilesCanBeWrittenAgain(t *testing.T) {
	root := quiet(t)
	write(t, root, "composer.json", `{"require": {"laravel/framework": "^13.0"}}`)
	write(t, root, ".env", "DB_CONNECTION=sqlite\n")
	write(t, root, "infra/compose.yaml", "# old: the local stack, made by Ervin Dev Tools' project setup.\nservices: {}\n")
	write(t, root, "infra/.env", "UID=1000\n")
	s := suggestion(t, root)
	s["rewrite"] = true
	result := mustPlan(t, s, root)
	files := filesOf(result)
	if !files["infra/compose.yaml"].Replace || files["infra/.env"].Replace || files[".edt.json"].Replace {
		t.Errorf("only the stack's own files are written again: %+v", files)
	}
	if err := writeFiles(result); err != nil {
		t.Fatal(err)
	}
	if old := detect.ReadText(filepath.Join(root, "infra", "compose.yaml.bak")); !strings.Contains(old, "services: {}") {
		t.Errorf("the old file is kept as .bak: %q", old)
	}
	if text := detect.ReadText(filepath.Join(root, "infra", "compose.yaml")); !strings.Contains(text, "laravel:") {
		t.Errorf("compose.yaml:\n%s", text)
	}

	// A compose.yaml someone wrote by hand is never written again.
	write(t, root, "infra/compose.yaml", "services: {}\n")
	if mustPlan(t, s, root).Files[1].Replace {
		t.Error("a hand-written compose.yaml was to be replaced")
	}
}

func TestAnExistingNodeAppIsReadFromItsOwnFiles(t *testing.T) {
	root := quiet(t)
	localServer(t, "", 5433)
	write(t, root, "api/package.json", `{"dependencies": {"pg": "^8"}, "scripts": {"dev": "node --watch index.js"}}`)
	write(t, root, "api/.nvmrc", "24\n")
	write(t, root, "api/.env", "PORT=4100\nDATABASE_URL=\"postgresql://shop:s%40cret@127.0.0.1:5433/shopdb\"\nREDIS_URL=redis://localhost:6379\n")
	write(t, root, "api/.env.test", "DATABASE_URL=postgresql://shop:secret@127.0.0.1:5433/shop_test\n")
	s := suggestion(t, root)
	app := s["apps"].([]any)[0].(map[string]any)
	db := s["database"].(map[string]any)
	if app["port"] != float64(4100) || app["version"] != "24" || db["type"] != "postgres" || db["port"] != float64(5432) || db["copy"] != true ||
		s["extras"].(map[string]any)["redis"] != true {
		t.Errorf("app %v database %v extras %v", app, db, s["extras"])
	}
	if from, _ := s["copy_from"].(string); !strings.Contains(from, "PostgreSQL on this computer (port 5433), database shopdb") {
		t.Errorf("copy_from %q", from)
	}
	result := mustPlan(t, s, root)
	files := filesOf(result)
	compose := files["infra/compose.yaml"].Content
	for _, words := range []string{`DATABASE_URL: "postgres://${POSTGRES_USER}:${POSTGRES_PASSWORD}@postgres:5432/${POSTGRES_DB}"`,
		`REDIS_URL: "redis://redis:6379"`, `image: "node:24"`, `"127.0.0.1:4100:4100"`, `command: "npm run dev"`} {
		if !strings.Contains(compose, words) {
			t.Errorf("compose.yaml lacks %s:\n%s", words, compose)
		}
	}
	if !strings.Contains(files["infra/.env"].Content, "POSTGRES_DB=shopdb\n") {
		t.Errorf("the stack's database takes the app's name:\n%s", files["infra/.env"].Content)
	}
	var copy *CopyStep
	for _, step := range result.Steps {
		if step.Copy != nil {
			copy = step.Copy
		}
	}
	if copy == nil || copy.Source.URLKey != "DATABASE_URL" || !strings.Contains(strings.Join(copy.Dump, " "), "pg_dump --no-owner --no-privileges --host 127.0.0.1 --port 5433 --username shop shopdb") {
		t.Fatalf("copy %+v", copy)
	}
	if !slices.ContainsFunc(result.Warnings, func(w string) bool { return strings.Contains(w, "api/.env.test sets DATABASE_URL") }) {
		t.Errorf("warnings %v", result.Warnings)
	}
}

func TestAViteAppListensWhereTheComputerReachesIt(t *testing.T) {
	root := quiet(t)
	write(t, root, "package.json", `{"devDependencies": {"vite": "^8"}, "scripts": {"dev": "vite", "build": "vite build"}}`)
	s := suggestion(t, root)
	if db := s["database"].(map[string]any); db["type"] != "none" {
		t.Errorf("an app that names no database gets none: %v", db)
	}
	if compose := filesOf(mustPlan(t, s, root))["infra/compose.yaml"].Content; !strings.Contains(compose, `command: "npm run dev -- --host 0.0.0.0 --port 4000 --strictPort"`) {
		t.Errorf("compose.yaml:\n%s", compose)
	}

	// Next to an API with a database, the front end still gets no DATABASE_URL.
	s["database"] = map[string]any{"type": "postgres", "version": "17", "port": float64(5432)}
	if compose := filesOf(mustPlan(t, s, root))["infra/compose.yaml"].Content; strings.Contains(compose, "DATABASE_URL") || strings.Contains(compose, "depends_on") {
		t.Errorf("compose.yaml:\n%s", compose)
	}
}

func TestANextAppWithPrismaGetsItsDatabase(t *testing.T) {
	root := quiet(t)
	write(t, root, "web/package.json", `{"dependencies": {"next": "16", "@prisma/client": "6"}, "scripts": {"dev": "next dev -p 3005"}}`)
	write(t, root, "web/.env.local", "DATABASE_URL=mysql://root:pw@db.example.com:3306/shop\n")
	s := suggestion(t, root)
	if app, db := s["apps"].([]any)[0].(map[string]any), s["database"].(map[string]any); app["port"] != float64(3005) || db["type"] != "mysql" || db["copy"] != nil {
		t.Errorf("app %v database %v", app, db)
	}
	if compose := filesOf(mustPlan(t, s, root))["infra/compose.yaml"].Content; !strings.Contains(compose, `DATABASE_URL: "mysql://${DB_USER}:${DB_PASSWORD}@mysql:3306/${DB_NAME}"`) ||
		!strings.Contains(compose, "--hostname 0.0.0.0 --port 3005") {
		t.Errorf("compose.yaml:\n%s", compose)
	}
}
