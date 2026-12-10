package blueprint

// PHP sites the way XAMPP serves them: Apache with PHP, so .htaccess and mod_rewrite work. Plain PHP, WordPress,
// Symfony and the other frameworks with a front controller in public/ or web/.

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/ahmedturbe/ervin-dev-tools/internal/detect"
	"github.com/ahmedturbe/ervin-dev-tools/internal/omap"
	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
)

// siteExtensions are installed in every PHP site's image: what WordPress, Symfony and the usual PHP code ask for.
var siteExtensions = []string{"mysqli", "pdo_mysql", "pdo_pgsql", "gd", "intl", "zip", "exif", "bcmath", "opcache"}

func isWordPress(folder string) bool {
	return plat.Exists(filepath.Join(folder, "wp-load.php")) && isDir(filepath.Join(folder, "wp-includes"))
}

func isSymfony(folder string) bool {
	_, ok := object(detect.ReadJSON(filepath.Join(folder, "composer.json"))["require"])["symfony/framework-bundle"]
	return ok
}

// isPHPSite: a folder Apache with PHP serves: WordPress, a composer.json, or an index.php in it, public/ or web/.
func isPHPSite(folder string) bool {
	if isWordPress(folder) || plat.Exists(filepath.Join(folder, "composer.json")) {
		return true
	}
	return slices.ContainsFunc([]string{"", "public", "web"}, func(dir string) bool {
		return plat.Exists(filepath.Join(folder, dir, "index.php"))
	})
}

// docRoot is the folder Apache serves, inside the app: public/ or web/ when the front controller is there (Symfony,
// Slim, CodeIgniter 4, Yii), else the app's own folder (WordPress, plain PHP).
func docRoot(folder string) string {
	if isWordPress(folder) {
		return ""
	}
	for _, dir := range []string{"public", "web"} {
		if plat.Exists(filepath.Join(folder, dir, "index.php")) {
			return dir
		}
	}
	return ""
}

var (
	rewriteBase = regexp.MustCompile(`(?m)^\s*RewriteBase\s+(/\S*)`)
	plainName   = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
)

// sitePath is where the site was under XAMPP (http://localhost/blog/): it answers there too, so .htaccess rules
// and links written for that path keep working. WordPress says it in its .htaccess; a plain PHP site was in
// htdocs under its folder's name. "" for a framework, which has its own routes.
func sitePath(folder string) string {
	if isWordPress(folder) {
		if found := rewriteBase.FindStringSubmatch(detect.ReadText(filepath.Join(folder, ".htaccess"))); found != nil && found[1] != "/" {
			return "/" + strings.Trim(found[1], "/")
		}
		return ""
	}
	if docRoot(folder) != "" || plat.Exists(filepath.Join(folder, "composer.json")) || !plainName.MatchString(filepath.Base(folder)) {
		return ""
	}
	return "/" + filepath.Base(folder)
}

func dockerfilePHPSite(php string, extra []string, root string, frontController, wordpress bool, path string) string {
	why, more, fallback, serves, alias := "", "", "", "/app", ""
	if len(extra) > 0 {
		why = "\n# The app's packages also ask for: " + strings.Join(extra, ", ") + " (composer.json / composer.lock)."
	}
	if wordpress {
		more = "# WP-CLI: Create uses it to give the copied site its new address.\nCOPY --from=wordpress:cli /usr/local/bin/wp /usr/local/bin/wp\n"
	}
	if root != "" {
		serves += "/" + root
	}
	if frontController { // the framework's routes, also without its .htaccess
		fallback = `\tFallbackResource /index.php\n`
	}
	if path != "" {
		alias = fmt.Sprintf(`Alias %s /app\n`, path)
	}
	return fmt.Sprintf(`# PHP %s with Apache, the way XAMPP serves a site: .htaccess and mod_rewrite work.%s
# install-php-extensions is the standard installer used by the official PHP images' docs.
FROM php:%s-apache
COPY --from=mlocati/php-extension-installer /usr/bin/install-php-extensions /usr/local/bin/
RUN install-php-extensions %s \
 && apt-get update && apt-get install -y --no-install-recommends git unzip \
 && rm -rf /var/lib/apt/lists/* \
 && a2enmod rewrite headers expires
COPY --from=composer:2 /usr/bin/composer /usr/local/bin/composer
%s# Apache serves %s on $PORT (compose.yaml sets it)%s, as the user who owns the files. PHP shows its errors, as
# XAMPP's does, and $_ENV has the container's settings (Symfony reads them there).
ENV PORT=8080 APACHE_DOCUMENT_ROOT=%s COMPOSER_HOME=/tmp/composer
RUN cp "$PHP_INI_DIR/php.ini-development" "$PHP_INI_DIR/php.ini" \
 && printf 'variables_order = "EGPCS"\nupload_max_filesize = 64M\npost_max_size = 64M\nmemory_limit = 512M\n' > "$PHP_INI_DIR/conf.d/site.ini" \
 && sed -ri 's!/var/www/html!${APACHE_DOCUMENT_ROOT}!g; s!<VirtualHost \*:80>!<VirtualHost *:${PORT}>!' /etc/apache2/sites-available/000-default.conf \
 && sed -ri 's!^Listen 80$!Listen ${PORT}!' /etc/apache2/ports.conf \
 && printf '%s<Directory /app>\n\tOptions FollowSymLinks\n\tAllowOverride All\n\tRequire all granted\n%s</Directory>\n' > /etc/apache2/conf-enabled/app.conf
WORKDIR /app
`, php, why, php, strings.Join(append(slices.Clone(siteExtensions), extra...), " "), more, serves, map[bool]string{true: ", and at " + path + "/ as under XAMPP"}[path != ""],
		serves, alias, fallback)
}

const phpStarter = `<?php
// A first page: replace it with the site. The database's settings are in the container's environment.
$db = getenv('DB_HOST') ? sprintf('%s on %s', getenv('DB_DATABASE'), getenv('DB_HOST')) : 'none';
?>
<!doctype html>
<meta charset="utf-8">
<title>It works</title>
<h1>PHP <?= PHP_VERSION ?> works</h1>
<p>Database: <?= htmlspecialchars($db) ?></p>
`

// Symfony's env files in the order it reads them for APP_ENV=dev: the first that has a key wins.
var symfonyEnvFiles = []string{".env.dev.local", ".env.dev", ".env.local", ".env"}

func readEnvFiles(folder string, names []string) (map[string]string, map[string]string) {
	values, from := map[string]string{}, map[string]string{}
	for _, name := range names {
		path := filepath.Join(folder, name)
		for key, value := range detect.ParseEnv(detect.ReadText(path)) {
			if _, ok := values[key]; !ok {
				values[key], from[key] = value, path
			}
		}
	}
	return values, from
}

// doctrineURL is the stack's DATABASE_URL with the app's own options (charset…). serverVersion, when the app
// names one, becomes the stack's.
func doctrineURL(stack, own string, db Database) string {
	parsed, err := url.Parse(strings.Trim(strings.TrimSpace(own), `"'`))
	if err != nil || parsed.RawQuery == "" {
		return stack
	}
	query := parsed.Query()
	if query.Has("serverVersion") {
		version := strings.Split(db.Version, "-")[0]
		if db.Type == "mariadb" {
			version = "mariadb-" + version + ".0"
		}
		query.Set("serverVersion", version)
	}
	return stack + "?" + query.Encode()
}

// WordPress -----------------------------------------------------------------------------------------------------------

// wpConfigPath is the site's wp-config.php: WordPress also looks one folder up.
func wpConfigPath(folder string) string {
	for _, path := range []string{filepath.Join(folder, "wp-config.php"), filepath.Join(filepath.Dir(folder), "wp-config.php")} {
		if plat.Exists(path) {
			return path
		}
	}
	return ""
}

// wpDefine finds define( 'DB_HOST', 'value' ), also once it reads getenv( … ) ?: 'value' (see patchWPConfig).
var wpDefine = regexp.MustCompile(`define\(\s*['"](DB_NAME|DB_USER|DB_PASSWORD|DB_HOST)['"]\s*,\s*(getenv\([^)]*\)\s*\?:\s*)?(?:'((?:[^'\\]|\\.)*)'|"((?:[^"\\]|\\.)*)")\s*\)`)

// wpSettings is wp-config.php's database in Laravel's names, so that sourceOf and the copy read it like an .env.
func wpSettings(path string) map[string]string {
	text := detect.ReadText(path)
	if text == "" {
		return nil
	}
	found := map[string]string{}
	for _, match := range wpDefine.FindAllStringSubmatch(text, -1) {
		found[match[1]] = strings.ReplaceAll(match[3]+match[4], `\'`, `'`)
	}
	host, port, _ := strings.Cut(found["DB_HOST"], ":")
	if strings.HasPrefix(port, "/") { // localhost:/path/to/mysql.sock
		port = ""
	}
	return map[string]string{"DB_CONNECTION": "mysql", "DB_HOST": host, "DB_PORT": port, "DB_DATABASE": found["DB_NAME"],
		"DB_USERNAME": found["DB_USER"], "DB_PASSWORD": found["DB_PASSWORD"]}
}

// sourceSettings are the settings a copy's source names: wp-config.php or an env file.
func sourceSettings(path string) map[string]string {
	if filepath.Base(path) == "wp-config.php" {
		return wpSettings(path)
	}
	return detect.ParseEnv(detect.ReadText(path))
}

var wpEnvNames = map[string]string{"DB_NAME": "WORDPRESS_DB_NAME", "DB_USER": "WORDPRESS_DB_USER", "DB_PASSWORD": "WORDPRESS_DB_PASSWORD",
	"DB_HOST": "WORDPRESS_DB_HOST"}

const wpHomeBlock = `// Ervin Dev Tools: in its stack the site's address comes from the container, like the database's above.
if ( getenv( 'WP_HOME' ) && ! defined( 'WP_HOME' ) ) {
	define( 'WP_HOME', getenv( 'WP_HOME' ) );
	define( 'WP_SITEURL', getenv( 'WP_HOME' ) );
}

`

// patchWPConfig makes wp-config.php read the database and the address from the container's environment, with its
// own values as the fallback, so the site still works where it ran before. The first time, the old file is kept
// as wp-config.php.bak. It says how many settings it changed.
func patchWPConfig(path string) (int, error) {
	text := detect.ReadText(path)
	changed := 0
	text = wpDefine.ReplaceAllStringFunc(text, func(found string) string {
		match := wpDefine.FindStringSubmatch(found)
		if match[2] != "" {
			return found
		}
		changed++
		value := found[strings.Index(found, match[1])+len(match[1])+1:]
		value = strings.TrimLeft(value[strings.Index(value, ",")+1:], " \t")
		return fmt.Sprintf("define( '%s', getenv( '%s' ) ?: %s", match[1], wpEnvNames[match[1]], value)
	})
	if !strings.Contains(text, "getenv( 'WP_HOME' )") {
		for _, mark := range []string{"/* That's all, stop editing!", "/** Absolute path to the WordPress directory. */", "require_once ABSPATH"} {
			if at := strings.Index(text, mark); at >= 0 {
				text = text[:at] + wpHomeBlock + text[at:]
				changed++
				break
			}
		}
	}
	if changed == 0 {
		return 0, nil
	}
	if !plat.Exists(path + ".bak") {
		if err := os.Rename(path, path+".bak"); err != nil {
			return 0, err
		}
	}
	return changed, os.WriteFile(path, []byte(text), 0o644)
}

// wpAddress gives the copied site its new address: WP-CLI changes the old one (http://localhost/blog under XAMPP,
// say) everywhere in the stack's database, serialized settings too. Nothing happens on a fresh site or a second run.
const wpAddress = `wp core is-installed 2>/dev/null || exit 0
old=$(wp eval 'global $wpdb; echo $wpdb->get_var("SELECT option_value FROM $wpdb->options WHERE option_name = '"'home'"'");')
if [ -z "$old" ] || [ "$old" = "$WP_HOME" ]; then echo "  the site's address is $WP_HOME already"; exit 0; fi
echo "  $old -> $WP_HOME"
wp search-replace "$old" "$WP_HOME" --all-tables-with-prefix --skip-columns=guid --report-changed-only`

// The adoption --------------------------------------------------------------------------------------------------------

func (a *adoption) php(app *omap.Map, path, folder, where string) {
	root := path // the project folder: names are shown from there
	if folder != "." {
		root = filepath.Dir(path)
	}
	envPath := func(file string) string {
		if shown, err := filepath.Rel(root, file); err == nil {
			return filepath.ToSlash(shown)
		}
		return file
	}
	value := func(key string) any { found, _ := app.Get(key); return found }
	what := "A PHP site"
	switch {
	case isWordPress(path):
		what = "WordPress"
	case isSymfony(path):
		what = "Symfony"
	case plat.Exists(filepath.Join(path, "composer.json")):
		what = "A Composer app"
	}
	served := where
	if dir := docRoot(path); dir != "" {
		served = dir + "/ of " + where
	}
	a.note("%s in %s: Apache with PHP serves %s, and .htaccess works as in XAMPP.", what, where, served)
	if constraint := phpConstraint(path); constraint != "" {
		if version := fitPHP(constraint); version != "" && version != value("version") {
			app.Set("version", version)
			a.note("PHP %s: composer.json asks for %s.", version, constraint)
		}
	}
	if a.database != nil {
		return
	}
	if isWordPress(path) {
		config := wpConfigPath(path)
		settings := wpSettings(config)
		switch source := sourceOf(settings, config); {
		case config == "":
			a.note("WordPress has no wp-config.php yet: its installer asks for the database. Give it host mariadb and " +
				"the name, user and password in infra/.env.")
		case source != nil:
			a.useSource(source, envPath(config), false)
			a.note("wp-config.php will read the database and the site's address from the container (its own values stay " +
				"as the fallback, the old file as wp-config.php.bak), and the copy gets the stack's address.")
		default:
			a.note("wp-config.php names a database on %s, not on this computer: the stack gets its own, empty one.", settings["DB_HOST"])
		}
	} else if env, from := readEnvFiles(path, symfonyEnvFiles); env["DATABASE_URL"] != "" {
		a.databaseFromURL(env["DATABASE_URL"], from["DATABASE_URL"], envPath(from["DATABASE_URL"]))
	}
	if a.database == nil {
		port := a.freePort(3306)
		a.database = omap.New("type", "mariadb", "version", databases["mariadb"].Versions[0], "port", port)
		if !isWordPress(path) {
			a.note("MariaDB, as in XAMPP. From the site: host mariadb, port 3306, and the name, user and password in "+
				"infra/.env (the container also has them as DB_HOST, DB_DATABASE, DB_USERNAME and DB_PASSWORD); from this "+
				"computer 127.0.0.1:%d.", port)
		}
	}
}

// databaseFromURL: the stack's database for an app's DATABASE_URL (Node, Next.js, Symfony).
func (a *adoption) databaseFromURL(raw, file, shown string) {
	found, ok := parseDatabaseURL(raw)
	switch {
	case !ok:
	case found.Kind == "sqlite":
		a.database = omap.New("type", "none")
		a.note("SQLite (DATABASE_URL in %s): the file stays in the project, so no database container.", shown)
	default:
		if source := sourceFromURL(raw, file); source != nil {
			a.useSource(source, shown, false)
		} else {
			a.database = omap.New("type", found.Kind, "version", databases[found.Kind].Versions[0], "port", a.freePort(databases[found.Kind].Port))
			a.note("DATABASE_URL in %s points to %s, not to this computer: the stack gets its own, empty %s.",
				shown, orText(found.Host, "another computer"), databases[found.Kind].Title)
		}
	}
}
