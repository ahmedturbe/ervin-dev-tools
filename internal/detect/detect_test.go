package detect

// The folder scan, .env values and database URLs (from tests/test_core.py).

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ahmedturbe/ervin-dev-tools/internal/testutil"
)

func shop(t *testing.T) string {
	root := t.TempDir()
	w := func(path, text string) { testutil.Write(t, root, path, text) }
	w("infra/docker-compose.yml", "services: {}\n")
	w("infra/Makefile", "up: ## start the stack\n\tdocker compose up\n%.o: %.c\n.PHONY: up\nseed:\n\techo\n")
	w("web/package.json", `{"name": "shop-web", "scripts": {"dev": "vite"}, "devDependencies": {"vite": "5"}}`)
	w("web/pnpm-lock.yaml", "")
	w("web/node_modules/x/package.json", `{"name": "x", "scripts": {"a": "b"}}`)
	w("app/package.json", `{"name": "shop-app", "dependencies": {"expo": "54", "react-native": "0.8"}}`)
	w("app/app.json", `{"expo": {"name": "Shop", "ios": {"bundleIdentifier": "com.shop.ios"}}}`)
	w("app/android/app/build.gradle", "android {\n  namespace \"com.shop\"\n  defaultConfig { applicationId \"com.shop.app\" }\n}")
	w("app/android/settings.gradle", "")
	w("api/composer.json", `{"name": "shop/api", "scripts": {"test": "phpunit", "post-install-cmd": "x"}}`)
	w("api/artisan", "")
	w("api/.env", "DB_CONNECTION=pgsql\nDB_HOST=postgres\nDB_PORT=5432\nDB_DATABASE=shop\nDB_USERNAME=shop\nDB_PASSWORD=\"se cret\"\nREDIS_HOST=redis\nREDIS_PASSWORD=null\n")
	w("worker/.env", "export DATABASE_URL='mysql://u:p%40ss@127.0.0.1:3307/jobs' # local\n")
	w("flutter_app/pubspec.yaml", "name: shop_flutter\nflutter:\n  uses-material-design: true\n")
	os.MkdirAll(filepath.Join(root, "api", ".git"), 0o755)
	w("api/local.sqlite", "SQLite format 3\x00"+strings.Repeat("\x00", 84))
	w("notes.db", "not sqlite")
	return root
}

func TestEverythingIsFound(t *testing.T) {
	facts := Scan(shop(t), 4, 40_000)
	rels := func(dirs []Dir) []string {
		found := []string{}
		for _, d := range dirs {
			found = append(found, d.Rel)
		}
		return found
	}
	composeDirs := []Dir{}
	for _, c := range facts.Compose {
		composeDirs = append(composeDirs, c.Dir)
	}
	if got := rels(composeDirs); !slices.Equal(got, []string{"infra"}) {
		t.Error("compose", got)
	}
	names := map[string]Node{}
	for _, n := range facts.Node {
		names[n.Name] = n
	}
	if len(names) != 2 || names["shop-web"].Manager != "pnpm" || names["shop-app"].Name == "" {
		t.Error("node_modules must be skipped; pnpm found by its lockfile", names)
	}
	if !slices.Contains(names["shop-web"].Kinds, "Vite") {
		t.Error(names["shop-web"].Kinds)
	}
	mobile := map[string]Mobile{}
	for _, m := range facts.Mobile {
		mobile[m.Framework] = m
	}
	if mobile["expo"].AndroidID != "com.shop.app" || mobile["expo"].IOSBundle != "com.shop.ios" {
		t.Error(mobile["expo"])
	}
	if _, ok := mobile["flutter"]; !ok {
		t.Error("no flutter app")
	}
	if _, ok := mobile["android"]; ok {
		t.Error("an Expo app's android/ folder is not a separate app")
	}
	if got := testutil.JSON(facts.Composer[0].Scripts); got != `{"test":"phpunit"}` || !facts.Composer[0].Laravel {
		t.Error(got)
	}
	targets := []string{}
	for _, target := range facts.Make[0].Targets {
		targets = append(targets, target.Name)
	}
	if !slices.Equal(targets, []string{"up", "seed"}) || facts.Make[0].Targets[0].Help != "start the stack" {
		t.Error(facts.Make[0].Targets)
	}
	if got := rels(facts.Git); !slices.Equal(got, []string{"api"}) {
		t.Error("git", got)
	}
	if len(facts.SQLite) != 1 || facts.SQLite[0].Rel != "api/local.sqlite" {
		t.Error("sqlite", facts.SQLite)
	}
	dbs := map[string]DB{}
	for _, db := range facts.EnvDBs {
		dbs[db.Engine+" "+db.From] = db
	}
	if pg := dbs["postgres DB_CONNECTION"]; pg.Password != "se cret" || pg.Host != "postgres" {
		t.Error(pg)
	}
	if redis, ok := dbs["redis REDIS_HOST"]; !ok || redis.Password != "" {
		t.Error(redis)
	}
	mysql := dbs["mysql DATABASE_URL"]
	if mysql.Host != "127.0.0.1" || mysql.Port == nil || *mysql.Port != 3307 || mysql.User != "u" || mysql.Password != "p@ss" || mysql.Database != "jobs" {
		t.Error(mysql)
	}
	if strings.Contains(testutil.JSON(Public(facts)), "se cret") {
		t.Error("passwords never go to the page")
	}
}

func TestNativeAndroidProject(t *testing.T) {
	root := t.TempDir()
	testutil.Write(t, root, "settings.gradle.kts", "")
	testutil.Write(t, root, "app/build.gradle.kts", "plugins { id(\"com.android.application\") }\nandroid { namespace = \"org.example.native\" }")
	facts := Scan(root, 4, 40_000)
	if len(facts.Mobile) != 1 || facts.Mobile[0].Framework != "android" || facts.Mobile[0].AndroidID != "org.example.native" {
		t.Error(facts.Mobile)
	}
}

func TestEnvValues(t *testing.T) {
	values := ParseEnv("A=\nB=\"x y\" # note\nC=plain # note\nexport D='q'\n# E=no\n")
	if got := testutil.JSON(values); got != `{"A":"","B":"x y","C":"plain","D":"q"}` {
		t.Error(got)
	}
}

func TestDatabaseURLs(t *testing.T) {
	if db := DBFromURL("sqlite:///var/data/app.db"); db == nil || db.Path != "/var/data/app.db" {
		t.Error(db)
	}
	if db := DBFromURL("postgresql+psycopg://a:b@db/x"); db == nil || db.Engine != "postgres" {
		t.Error(db)
	}
	if db := DBFromURL("https://example.com"); db != nil {
		t.Error(db)
	}
}
