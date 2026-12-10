package blueprint

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ahmedturbe/ervin-dev-tools/internal/detect"
)

const wpConfig = `<?php
define( 'DB_NAME', 'blog' );
define( 'DB_USER', 'root' );
define( 'DB_PASSWORD', '' );
define( 'DB_HOST', 'localhost:3307' );
$table_prefix = 'wp_';

/* That's all, stop editing! Happy publishing. */
require_once ABSPATH . 'wp-settings.php';
`

func wordpress(t *testing.T, root, folder string) {
	write(t, root, filepath.Join(folder, "wp-load.php"), "<?php\n")
	write(t, root, filepath.Join(folder, "wp-includes", "version.php"), "<?php\n")
	write(t, root, filepath.Join(folder, "wp-admin", "index.php"), "<?php\n")
	write(t, root, filepath.Join(folder, "wp-content", "index.php"), "<?php\n")
	write(t, root, filepath.Join(folder, "wp-config.php"), wpConfig)
}

func TestPHPSitesAreFound(t *testing.T) {
	root := quiet(t)
	write(t, root, "shop/index.php", "<?php echo 1;")
	write(t, root, "api/composer.json", `{"require": {"php": ">=8.3", "symfony/framework-bundle": "7.3.*"}}`)
	write(t, root, "api/public/index.php", "<?php\n")
	wordpress(t, root, "blog")
	s := suggestion(t, root)
	kinds := map[string]float64{}
	for _, app := range s["apps"].([]any) {
		app := app.(map[string]any)
		kinds[app["folder"].(string)+" "+app["type"].(string)+" "+app["version"].(string)] = app["port"].(float64)
	}
	if len(kinds) != 3 || kinds["shop php 8.4"] == 0 || kinds["api php 8.4"] == 0 || kinds["blog php 8.4"] == 0 {
		t.Errorf("apps %v", kinds)
	}
	if db := s["database"].(map[string]any); db["type"] != "mariadb" {
		t.Errorf("database %v", db)
	}
	plan := filesOf(mustPlan(t, s, root))
	if shop := plan["infra/docker/shop/Dockerfile"].Content; !strings.Contains(shop, `Alias /shop /app\n`) || strings.Contains(shop, "FallbackResource") {
		t.Errorf("a plain site also answers under its folder's name, as in XAMPP:\n%s", shop)
	}
	dockerfile := plan["infra/docker/api/Dockerfile"].Content
	for _, words := range []string{"FROM php:8.4-apache", "APACHE_DOCUMENT_ROOT=/app/public", `\tFallbackResource /index.php\n`, "a2enmod rewrite"} {
		if !strings.Contains(dockerfile, words) {
			t.Errorf("Dockerfile lacks %s:\n%s", words, dockerfile)
		}
	}

	// WordPress's own folders and a Laravel app's public/ are not sites of their own.
	for _, folder := range []string{"blog", "laravel"} {
		alone := t.TempDir()
		if folder == "blog" {
			wordpress(t, alone, ".")
		} else {
			write(t, alone, "composer.json", `{"require": {"laravel/framework": "^13.0"}}`)
			write(t, alone, "public/index.php", "<?php\n")
		}
		if apps := suggestion(t, alone)["apps"].([]any); len(apps) != 1 {
			t.Errorf("%s: %v", folder, apps)
		}
	}
}

func TestWordPressFromXAMPP(t *testing.T) {
	root := quiet(t)
	localServer(t, "10.4.32-MariaDB", 3307)
	wordpress(t, root, ".")
	write(t, root, ".htaccess", "# BEGIN WordPress\nRewriteEngine On\nRewriteBase /blog/\nRewriteRule . /blog/index.php [L]\n")
	s := suggestion(t, root)
	db := s["database"].(map[string]any)
	if db["type"] != "mariadb" || db["copy"] != true {
		t.Fatalf("database %v; found %v", db, s["found"])
	}
	result := mustPlan(t, s, root)
	files := filesOf(result)
	compose := files["infra/compose.yaml"].Content
	for _, words := range []string{`WORDPRESS_DB_HOST: mariadb`, `WP_HOME: "http://localhost:8080/blog"`, `"127.0.0.1:8080:8080"`} {
		if !strings.Contains(compose, words) {
			t.Errorf("compose.yaml lacks %s:\n%s", words, compose)
		}
	}
	if !strings.Contains(files["infra/.env"].Content, "DB_NAME=blog\n") || !strings.Contains(files["infra/docker/php/Dockerfile"].Content, "COPY --from=wordpress:cli") ||
		!strings.Contains(files["infra/docker/php/Dockerfile"].Content, `Alias /blog /app\n`) {
		t.Errorf(".env:\n%s", files["infra/.env"].Content)
	}
	titles := []string{}
	for _, step := range result.Steps {
		titles = append(titles, step.Title)
		if step.Copy != nil && (step.Copy.Source.Port != 3307 || step.Copy.Source.User != "root" || step.Copy.Source.Database != "blog") {
			t.Errorf("copy %+v", step.Copy.Source)
		}
	}
	at := func(words string) int {
		return slices.IndexFunc(titles, func(t string) bool { return strings.Contains(t, words) })
	}
	if !(at("wp-config.php") >= 0 && at("wp-config.php") < at("Start the stack") && at("Start the stack") < at("Copy the data") &&
		at("Copy the data") < at("its address")) {
		t.Errorf("steps %v", titles)
	}
}

func TestWPConfigReadsTheContainer(t *testing.T) {
	path := write(t, t.TempDir(), "wp-config.php", wpConfig)
	if changed, err := patchWPConfig(path); err != nil || changed != 5 {
		t.Fatalf("changed %d, %v", changed, err)
	}
	text := detect.ReadText(path)
	for _, words := range []string{"define( 'DB_HOST', getenv( 'WORDPRESS_DB_HOST' ) ?: 'localhost:3307' );",
		"define( 'DB_PASSWORD', getenv( 'WORDPRESS_DB_PASSWORD' ) ?: '' );", "define( 'WP_HOME', getenv( 'WP_HOME' ) );"} {
		if !strings.Contains(text, words) {
			t.Errorf("wp-config.php lacks %s:\n%s", words, text)
		}
	}
	if strings.Index(text, "WP_HOME") > strings.Index(text, "That's all") {
		t.Errorf("WP_HOME after the end of the settings:\n%s", text)
	}
	if detect.ReadText(path+".bak") != wpConfig {
		t.Error("the old file is kept")
	}
	if changed, _ := patchWPConfig(path); changed != 0 {
		t.Errorf("a second run changed %d", changed)
	}
	if settings := wpSettings(path); settings["DB_HOST"] != "localhost" || settings["DB_PORT"] != "3307" || settings["DB_DATABASE"] != "blog" {
		t.Errorf("the old values are still read: %v", settings)
	}
}

func TestSymfonyKeepsItsOptionsAndTestDatabase(t *testing.T) {
	root := quiet(t)
	write(t, root, "composer.json", `{"require": {"symfony/framework-bundle": "7.3.*"}}`)
	write(t, root, "public/index.php", "<?php\n")
	write(t, root, ".env", `DATABASE_URL="postgresql://app:!ChangeMe!@127.0.0.1:5432/app?serverVersion=16&charset=utf8"`+"\n")
	write(t, root, "config/packages/doctrine.yaml", "when@test:\n    doctrine:\n        dbal:\n            dbname_suffix: '_test%env(default::TEST_TOKEN)%'\n")
	s := suggestion(t, root)
	if db := s["database"].(map[string]any); db["type"] != "postgres" || db["copy"] != false {
		t.Fatalf("database %v; found %v", db, s["found"])
	}
	result := mustPlan(t, s, root)
	if compose := filesOf(result)["infra/compose.yaml"].Content; !strings.Contains(compose,
		`DATABASE_URL: "postgres://${POSTGRES_USER}:${POSTGRES_PASSWORD}@postgres:5432/${POSTGRES_DB}?charset=utf8&serverVersion=17"`) {
		t.Errorf("compose.yaml:\n%s", compose)
	}
	if !slices.ContainsFunc(commandsOf(result), func(c string) bool { return strings.Contains(c, "TEST_DB=app_test") }) {
		t.Errorf("steps %v", commandsOf(result))
	}
}
