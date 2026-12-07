"""Project setup: the form's checks, the Compose file it writes, the steps, and that nothing is overwritten. No Docker
needed: the engine and port checks are replaced where they matter."""

from __future__ import annotations

import json
import os
import sys
import tempfile
import unittest

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

TMP = tempfile.mkdtemp(prefix="edt-blueprint-test-")
os.environ["XDG_CONFIG_HOME"] = os.path.join(TMP, "config")
os.environ["XDG_CACHE_HOME"] = os.path.join(TMP, "cache")
os.environ["XDG_DATA_HOME"] = os.path.join(TMP, "data")

from ervin_dev_tools.core import blueprint, compose, plat  # noqa: E402

FULL = {"name": "shop", "infra": "infra",
        "apps": [{"type": "laravel", "folder": "backend", "mode": "new"}, {"type": "expo", "folder": "app", "mode": "new"},
                 {"type": "nextjs", "folder": "web", "mode": "new"}],
        "database": {"type": "postgres", "version": "17"}, "extras": {"redis": True, "mailpit": True},
        "phone": {"target": "android", "app_id": "com.example.shop"}, "queue": True}


def write(root, path, text=""):
    full = os.path.join(root, path)
    os.makedirs(os.path.dirname(full), exist_ok=True)
    with open(full, "w", encoding="utf-8") as file:
        file.write(text)
    return full


class Quiet(unittest.TestCase):
    """The engine answers and no port is taken, whatever this computer has."""

    def setUp(self):
        self.saved = (compose.engine, blueprint.port_in_use, plat.which)
        compose.engine = lambda refresh=False: {"ok": True, "detail": "Docker 28", "argv": ["docker"], "compose_argv": ["docker", "compose"]}
        blueprint.port_in_use = lambda port: False
        plat.which = lambda name: f"/usr/bin/{name}" if name in ("npx", "npm", "node") else None
        self.root = tempfile.mkdtemp(dir=TMP)

    def tearDown(self):
        compose.engine, blueprint.port_in_use, plat.which = self.saved

    def files(self, result):
        return {f["rel"]: f for f in result["files"]}


class FormTest(Quiet):
    def refused(self, spec, words):
        with self.assertRaises(blueprint.BlueprintError) as raised:
            blueprint.plan(spec, self.root)
        self.assertIn(words, str(raised.exception))

    def test_bad_forms_are_refused_with_a_reason(self):
        self.refused({"name": "My Shop"}, "project name")
        self.refused({"name": "shop", "apps": [{"type": "laravel", "folder": "../outside"}]}, "not a folder name")
        self.refused({"name": "shop", "apps": [{"type": "laravel", "folder": "a/../../x"}]}, "not a folder name")
        self.refused({"name": "shop", "apps": []}, "at least one app")
        self.refused({"name": "shop", "apps": [{"type": "laravel", "folder": "a", "port": 8000}, {"type": "node", "folder": "b", "port": 8000}]}, "used twice")
        self.refused({"name": "shop", "apps": [{"type": "laravel", "folder": "infra"}]}, "share the folder")
        self.refused({"name": "shop", "apps": [{"type": "laravel", "folder": "a", "version": "5.6"}]}, "not offered")
        self.refused({"name": "shop", "apps": [{"type": "nextjs", "folder": "Web App", "mode": "new"}]}, "not a folder name")
        self.refused({"name": "shop", "apps": [{"type": "nextjs", "folder": "Web", "mode": "new"}]}, "lowercase")
        self.refused({"name": "shop", "apps": [{"type": "expo", "folder": "a"}], "phone": {"target": "android", "app_id": "shop"}}, "app id")

    def test_metro_always_gets_8081(self):
        spec = blueprint.validate({"name": "shop", "apps": [{"type": "expo", "folder": "app", "port": 18081}]}, self.root)
        self.assertEqual(spec["apps"][0]["port"], 8081)
        self.refused({"name": "shop", "apps": [{"type": "expo", "folder": "app"}, {"type": "node", "folder": "api", "port": 8081}]}, "used twice")

    def test_a_new_app_never_goes_into_a_folder_with_code(self):
        write(self.root, "backend/composer.json", json.dumps({"require": {"laravel/framework": "^12"}}))
        self.refused({"name": "shop", "apps": [{"type": "laravel", "folder": "backend", "mode": "new"}]}, "already has files (a Laravel API)")

    def test_existing_code_needs_files(self):
        os.makedirs(os.path.join(self.root, "backend"))
        self.refused({"name": "shop", "apps": [{"type": "laravel", "folder": "backend", "mode": "existing"}]}, "is empty")

    def test_ios_only_on_a_mac(self):
        saved = plat.MAC
        plat.MAC = False
        try:
            self.refused({"name": "shop", "apps": [{"type": "expo", "folder": "app"}], "phone": {"target": "ios"}}, "only on a Mac")
        finally:
            plat.MAC = saved

    def test_suggestion_finds_the_apps_already_there(self):
        write(self.root, "backend/composer.json", json.dumps({"require": {"laravel/framework": "^12"}}))
        write(self.root, "mobile/package.json", json.dumps({"dependencies": {"expo": "54", "react-native": "0.81"}}))
        write(self.root, "site/package.json", json.dumps({"dependencies": {"next": "16"}}))
        suggestion = blueprint.suggest(self.root)
        found = {(a["type"], a["folder"], a["mode"]) for a in suggestion["apps"]}
        self.assertEqual(found, {("laravel", "backend", "existing"), ("expo", "mobile", "existing"), ("nextjs", "site", "existing")})
        self.assertEqual(suggestion["phone"]["target"], "android")
        blueprint.validate(suggestion, self.root)  # the suggestion itself passes the checks


class StackTest(Quiet):
    def test_a_full_stack(self):
        result = blueprint.plan(FULL, self.root)
        files = self.files(result)
        self.assertEqual(set(files), {"infra/docker/backend/Dockerfile", "infra/compose.yaml", "infra/.env", "infra/.env.example",
                                      "infra/.gitignore", ".edt.json"})
        text = files["infra/compose.yaml"]["content"]
        self.assertIn("name: shop", text)
        for line in ('"127.0.0.1:8000:8000"', '"../backend:/app"', '"../web:/app"', "condition: service_healthy",
                     'DB_HOST: postgres', 'REDIS_HOST: redis', 'MAIL_HOST: mailpit', '"php artisan queue:work --tries=3"',
                     'API_INTERNAL_URL: "http://backend:8000"', '"postgres_data:/var/lib/postgresql/data"',
                     # not `artisan serve`: it drops the settings above and the app would fall back to its own .env
                     '"cd public && exec php -S 0.0.0.0:8000 ../vendor/laravel/framework/src/Illuminate/Foundation/resources/server.php"'):
            self.assertIn(line, text)
        self.assertNotIn("app:", text.split("volumes:\n  postgres_data")[0].replace("/app", ""), "the Expo app runs on the computer, not in a container")
        env = files["infra/.env"]["content"]
        self.assertRegex(env, r"POSTGRES_PASSWORD=\S{16,}")
        self.assertIn(".env", files["infra/.gitignore"]["content"])
        edt = json.loads(files[".edt.json"]["content"])
        self.assertEqual(edt["containers"]["compose_dirs"], ["infra"])
        self.assertEqual(edt["mobile"]["tunnels"], [3000, 8000, 8025, 8081])
        self.assertEqual(edt["mobile"]["app_id"], "com.example.shop")

    def test_steps_use_the_standard_installers(self):
        steps = blueprint.public(blueprint.plan(FULL, self.root))["steps"]
        commands = [s["command"] for s in steps]
        self.assertTrue(any("composer create-project --prefer-dist laravel/laravel ." in c for c in commands))
        self.assertTrue(any("create-expo-app@latest app --yes" in c for c in commands))
        self.assertTrue(any("create-next-app@latest . --yes" in c for c in commands))
        self.assertTrue(any(c.startswith("docker compose up -d --build --wait") for c in commands))
        self.assertTrue(commands[-1].endswith("php artisan migrate --force"))

    def test_a_new_node_app_gets_a_server_that_runs(self):
        result = blueprint.plan({"name": "shop", "apps": [{"type": "node", "folder": "api"}, {"type": "nextjs", "folder": "web"}]}, self.root)
        files = self.files(result)
        package = json.loads(files["api/package.json"]["content"])
        self.assertEqual((package["name"], package["scripts"]["dev"]), ("api", "node --watch index.js"))
        self.assertIn("process.env.PORT", files["api/index.js"]["content"])
        commands = [s["command"] for s in blueprint.public(result)["steps"]]
        self.assertFalse(any("npm init" in c for c in commands))
        # create-next-app also writes next to its folder: it works in /tmp/app, where it may
        web = os.path.join(self.root, "web")
        self.assertIn(f"docker compose run --rm --no-deps -v {web}:/tmp/app -w /tmp/app web npx --yes create-next-app@latest . --yes", commands)

    def test_passwords_never_reach_the_page(self):
        result = blueprint.plan(FULL, self.root)
        password = blueprint.detect.parse_env(self.files(result)["infra/.env"]["content"])["POSTGRES_PASSWORD"]
        self.assertNotIn(password, json.dumps(blueprint.public(result)))

    def test_an_existing_env_keeps_its_passwords(self):
        write(self.root, "infra/.env", "POSTGRES_PASSWORD=kept-from-before\n")
        result = blueprint.plan(FULL, self.root)
        self.assertTrue(self.files(result)["infra/.env"]["exists"])
        self.assertIn("POSTGRES_PASSWORD=kept-from-before", self.files(result)["infra/.env"]["content"])

    def test_postgres_18_mounts_its_new_data_folder(self):
        spec = dict(FULL, database={"type": "postgres", "version": "18"})
        text = self.files(blueprint.plan(spec, self.root))["infra/compose.yaml"]["content"]
        self.assertIn('"postgres_data:/var/lib/postgresql"', text)

    def test_mysql_wires_the_apps(self):
        spec = {"name": "blog", "apps": [{"type": "laravel", "folder": "api"}, {"type": "node", "folder": "worker"}],
                "database": {"type": "mariadb"}}
        text = self.files(blueprint.plan(spec, self.root))["infra/compose.yaml"]["content"]
        self.assertIn("DB_CONNECTION: mariadb", text)
        self.assertIn('DATABASE_URL: "mysql://${DB_USER}:${DB_PASSWORD}@mariadb:3306/${DB_NAME}"', text)
        self.assertIn('"mariadb_data:/var/lib/mysql"', text)

    def test_existing_apps_get_their_dependencies_installed(self):
        write(self.root, "backend/composer.json", json.dumps({"require": {"laravel/framework": "^12"}}))
        write(self.root, "app/package.json", json.dumps({"dependencies": {"expo": "54"}}))
        write(self.root, "app/bun.lock", "")
        spec = {"name": "shop", "apps": [{"type": "laravel", "folder": "backend", "mode": "existing"}, {"type": "expo", "folder": "app", "mode": "existing"}],
                "database": {"type": "postgres"}}
        commands = [s["command"] for s in blueprint.public(blueprint.plan(spec, self.root))["steps"]]
        self.assertIn("docker compose run --rm --no-deps backend composer install", commands)
        self.assertIn("bun install", commands)
        self.assertFalse(any("migrate" in c for c in commands), "migrations of existing code are the developer's call")

    def test_without_node_an_expo_app_cannot_be_created(self):
        plat.which = lambda name: None
        preview = blueprint.public(blueprint.plan(FULL, self.root))
        self.assertFalse(preview["can_create"])
        self.assertTrue(any(w.startswith("Node.js is needed") for w in preview["warnings"]))

    def test_without_an_engine_nothing_runs(self):
        compose.engine = lambda refresh=False: {"ok": False, "detail": "the engine is not running", "argv": ["docker"]}
        preview = blueprint.public(blueprint.plan(FULL, self.root))
        self.assertFalse(preview["can_create"])

    def test_ports_in_use_are_named(self):
        blueprint.port_in_use = lambda port: port == 5432
        warnings = blueprint.plan(FULL, self.root)["warnings"]
        self.assertTrue(any("port 5432" in w for w in warnings))


class YamlTest(unittest.TestCase):
    def test_strings_that_yaml_would_misread_are_quoted(self):
        text = blueprint.to_yaml({"a": "80:80", "b": "yes", "c": "${X}", "d": "plain", "e": 5, "f": True, "g": [], "h": {}})
        self.assertEqual(text.split("\n"), ['a: "80:80"', 'b: "yes"', 'c: "${X}"', "d: plain", "e: 5", "f: true", "g: []", "h: {}"])

    def test_nested_lists_of_maps(self):
        text = blueprint.to_yaml({"s": [{"k": "v", "m": {"x": 1}}, "z"]})
        self.assertEqual(text, "s:\n  - k: v\n    m:\n      x: 1\n  - z")

    def test_compose_reads_the_file(self):
        """When Docker is here, Compose itself must accept the written file."""
        engine = compose.engine()
        if not engine["ok"] or not engine.get("compose"):
            self.skipTest("no container engine with Compose here")
        root = tempfile.mkdtemp(dir=TMP)
        saved = blueprint.port_in_use
        blueprint.port_in_use = lambda port: False
        try:
            result = blueprint.plan(FULL, root)
        finally:
            blueprint.port_in_use = saved
        for item in result["files"]:
            write(root, item["rel"], item["content"])
        checked = compose.run(os.path.join(root, "infra"), "config", "--format", "json", timeout=30)
        self.assertTrue(checked.ok, checked.text)
        services = json.loads(checked.out)["services"]
        self.assertEqual(set(services), {"postgres", "redis", "mailpit", "backend", "backend-queue", "web"})
        self.assertEqual(services["backend"]["ports"][0]["published"], "8000")


class RunTest(Quiet):
    def test_files_are_written_once_and_never_overwritten(self):
        write(self.root, ".edt.json", '{"name": "mine"}\n')
        result = blueprint.plan({"name": "shop", "apps": [], "database": {"type": "postgres"}}, self.root)
        result["steps"] = []
        self.assertEqual(blueprint.run(result), 0)
        with open(os.path.join(self.root, ".edt.json"), encoding="utf-8") as file:
            self.assertEqual(file.read(), '{"name": "mine"}\n')
        self.assertTrue(os.path.exists(os.path.join(self.root, "infra", "compose.yaml")))
        if not plat.WINDOWS:
            self.assertEqual(os.stat(os.path.join(self.root, "infra", ".env")).st_mode & 0o777, 0o600)

    def test_env_key_and_app_id_only_fill_what_is_missing(self):
        env = write(self.root, "app/.env", "EXPO_PUBLIC_API_URL=http://mine\n")
        self.assertFalse(blueprint.set_env_key(env, "EXPO_PUBLIC_API_URL", "http://localhost:8000"))
        self.assertTrue(blueprint.set_env_key(env, "OTHER", "1"))
        with open(env, encoding="utf-8") as file:
            self.assertEqual(file.read(), "EXPO_PUBLIC_API_URL=http://mine\nOTHER=1\n")
        app_json = write(self.root, "app/app.json", json.dumps({"expo": {"name": "Shop", "ios": {"bundleIdentifier": "com.mine"}}}))
        self.assertTrue(blueprint.set_app_id(app_json, "com.example.shop"))
        with open(app_json, encoding="utf-8") as file:
            data = json.load(file)
        self.assertEqual(data["expo"]["android"]["package"], "com.example.shop")
        self.assertEqual(data["expo"]["ios"]["bundleIdentifier"], "com.mine", "an id already set stays")

    def test_a_failing_step_stops_the_run(self):
        result = blueprint.plan({"name": "shop", "apps": [], "database": {"type": "postgres"}}, self.root)
        result["steps"] = [{"title": "fails", "argv": [sys.executable, "-c", "raise SystemExit(3)"], "cwd": self.root},
                           {"title": "never", "argv": [sys.executable, "-c", "open('ran', 'w')"], "cwd": self.root}]
        self.assertEqual(blueprint.run(result), 3)
        self.assertFalse(os.path.exists(os.path.join(self.root, "ran")))


if __name__ == "__main__":
    unittest.main()
