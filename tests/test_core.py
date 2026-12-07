"""Core tests: folder scan, .env and Makefile parsing, git/ports parsers, jobs, settings. No Docker or GTK needed."""

import json
import os
import sqlite3
import sys
import tempfile
import time
import unittest

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

TMP = tempfile.mkdtemp(prefix="ervin_dev_tools-test-")
os.environ["XDG_CONFIG_HOME"] = os.path.join(TMP, "config")
os.environ["XDG_CACHE_HOME"] = os.path.join(TMP, "cache")
os.environ["XDG_DATA_HOME"] = os.path.join(TMP, "data")

from ervin_dev_tools.api import git as git_api  # noqa: E402
from ervin_dev_tools.api import ports as ports_api  # noqa: E402
from ervin_dev_tools.core import compose, config, detect, jobs, plat, scripts  # noqa: E402


def write(root, path, text=""):
    full = os.path.join(root, path)
    os.makedirs(os.path.dirname(full), exist_ok=True)
    with open(full, "w", encoding="utf-8") as file:
        file.write(text)
    return full


class ScanTest(unittest.TestCase):
    def setUp(self):
        self.root = tempfile.mkdtemp(dir=TMP)
        write(self.root, "infra/docker-compose.yml", "services: {}\n")
        write(self.root, "infra/Makefile", "up: ## start the stack\n\tdocker compose up\n%.o: %.c\n.PHONY: up\nseed:\n\techo\n")
        write(self.root, "web/package.json", json.dumps({"name": "shop-web", "scripts": {"dev": "vite"}, "devDependencies": {"vite": "5"}}))
        write(self.root, "web/pnpm-lock.yaml")
        write(self.root, "web/node_modules/x/package.json", json.dumps({"name": "x", "scripts": {"a": "b"}}))
        write(self.root, "app/package.json", json.dumps({"name": "shop-app", "dependencies": {"expo": "54", "react-native": "0.8"}}))
        write(self.root, "app/app.json", json.dumps({"expo": {"name": "Shop", "ios": {"bundleIdentifier": "com.shop.ios"}}}))
        write(self.root, "app/android/app/build.gradle", 'android {\n  namespace "com.shop"\n  defaultConfig { applicationId "com.shop.app" }\n}')
        write(self.root, "app/android/settings.gradle", "")
        write(self.root, "api/composer.json", json.dumps({"name": "shop/api", "scripts": {"test": "phpunit", "post-install-cmd": "x"}}))
        write(self.root, "api/artisan", "")
        write(self.root, "api/.env", "DB_CONNECTION=pgsql\nDB_HOST=postgres\nDB_PORT=5432\nDB_DATABASE=shop\nDB_USERNAME=shop\nDB_PASSWORD=\"se cret\"\nREDIS_HOST=redis\nREDIS_PASSWORD=null\n")
        write(self.root, "worker/.env", "export DATABASE_URL='mysql://u:p%40ss@127.0.0.1:3307/jobs' # local\n")
        write(self.root, "flutter_app/pubspec.yaml", "name: shop_flutter\nflutter:\n  uses-material-design: true\n")
        os.makedirs(os.path.join(self.root, "api", ".git"))
        db = sqlite3.connect(os.path.join(self.root, "api", "local.sqlite"))
        db.execute("create table t (id integer)")
        db.close()
        write(self.root, "notes.db", "not sqlite")

    def test_everything_is_found(self):
        facts = detect.scan(self.root)
        self.assertEqual([c["rel"] for c in facts["compose"]], ["infra"])
        names = {n["name"]: n for n in facts["node"]}
        self.assertEqual(set(names), {"shop-web", "shop-app"}, "node_modules must be skipped")
        self.assertEqual(names["shop-web"]["manager"], "pnpm")
        self.assertIn("Vite", names["shop-web"]["kinds"])
        mobile = {m["framework"]: m for m in facts["mobile"]}
        self.assertEqual(mobile["expo"]["android_id"], "com.shop.app")
        self.assertEqual(mobile["expo"]["ios_bundle"], "com.shop.ios")
        self.assertIn("flutter", mobile)
        self.assertNotIn("android", mobile, "an Expo app's android/ folder is not a separate app")
        self.assertEqual(facts["composer"][0]["scripts"], {"test": "phpunit"})
        self.assertTrue(facts["composer"][0]["laravel"])
        targets = [t["name"] for t in facts["make"][0]["targets"]]
        self.assertEqual(targets, ["up", "seed"])
        self.assertEqual(facts["make"][0]["targets"][0]["help"], "start the stack")
        self.assertEqual([g["rel"] for g in facts["git"]], ["api"])
        self.assertEqual([s["rel"] for s in facts["sqlite"]], ["api/local.sqlite"])
        dbs = {(d["engine"], d["from"]): d for d in facts["env_dbs"]}
        self.assertEqual(dbs[("postgres", "DB_CONNECTION")]["password"], "se cret")
        self.assertEqual(dbs[("postgres", "DB_CONNECTION")]["host"], "postgres")
        self.assertEqual(dbs[("redis", "REDIS_HOST")]["password"], "")
        mysql = dbs[("mysql", "DATABASE_URL")]
        self.assertEqual((mysql["host"], mysql["port"], mysql["user"], mysql["password"], mysql["database"]), ("127.0.0.1", 3307, "u", "p@ss", "jobs"))
        self.assertNotIn("se cret", json.dumps(detect.public(facts)), "passwords never go to the page")

    def test_native_android_project(self):
        root = tempfile.mkdtemp(dir=TMP)
        write(root, "settings.gradle.kts", "")
        write(root, "app/build.gradle.kts", 'plugins { id("com.android.application") }\nandroid { namespace = "org.example.native" }')
        facts = detect.scan(root)
        self.assertEqual([(m["framework"], m["android_id"]) for m in facts["mobile"]], [("android", "org.example.native")])

    def test_env_values(self):
        values = detect.parse_env("A=\nB=\"x y\" # note\nC=plain # note\nexport D='q'\n# E=no\n")
        self.assertEqual(values, {"A": "", "B": "x y", "C": "plain", "D": "q"})

    def test_sqlite_url(self):
        self.assertEqual(detect.db_from_url("sqlite:///var/data/app.db")["path"], "/var/data/app.db")
        self.assertEqual(detect.db_from_url("postgresql+psycopg://a:b@db/x")["engine"], "postgres")
        self.assertIsNone(detect.db_from_url("https://example.com"))


SHOP_PRESET = {
    "match": {"compose_name": "shop"},
    "name": "Shop",
    "containers": {"compose_dirs": ["${COMPOSE_DIR}"], "services": ["postgres", "api"]},
    "mobile": {"app_id": "com.example.shop", "tunnels": [8000, 8081]},
}


class PresetTest(unittest.TestCase):
    """Presets are the user's own files in the config folder; none ship with the tool."""

    @classmethod
    def setUpClass(cls):
        write(os.path.join(plat.CONFIG, "presets"), "shop.json", json.dumps(SHOP_PRESET))

    @classmethod
    def tearDownClass(cls):
        os.remove(os.path.join(plat.CONFIG, "presets", "shop.json"))

    def test_a_user_preset_is_known_by_its_compose_name(self):
        from ervin_dev_tools.core import project as projects

        root = tempfile.mkdtemp(dir=TMP)
        write(root, "infra-renamed/docker-compose.yml", "name: shop\nservices: {}\n")
        write(root, "web/package.json", json.dumps({"name": "x", "dependencies": {"expo": "54"}}))
        project = projects.Project(root)
        self.assertEqual(project.name, "Shop")
        self.assertEqual(project.preset, "shop")
        self.assertEqual(project.compose_dirs(), [os.path.join(root, "infra-renamed")])
        self.assertEqual(project.section("mobile")["app_id"], "com.example.shop")

    def test_own_file_wins_key_by_key(self):
        from ervin_dev_tools.core import project as projects

        root = tempfile.mkdtemp(dir=TMP)
        write(root, "compose.yml", "name: shop\nservices: {}\n")
        write(root, ".edt.json", json.dumps({"name": "Mine", "mobile": {"tunnels": [9000]}}))
        project = projects.Project(root)
        self.assertEqual(project.name, "Mine")
        self.assertEqual(project.section("mobile")["tunnels"], [9000])
        self.assertEqual(project.section("mobile")["app_id"], "com.example.shop", "the rest of the preset stays")

    def test_no_presets_ship_with_the_tool(self):
        from ervin_dev_tools import presets

        self.assertEqual([p["_preset"] for p in presets.presets()], ["shop"], "only the user's own preset")

    @unittest.skipIf(plat.WINDOWS, "symlinks need extra rights on Windows")
    def test_discovery_finds_a_project_once_however_it_is_reached(self):
        from ervin_dev_tools import presets

        home = tempfile.mkdtemp(dir=TMP)
        write(home, "projects/shop/infra/compose.yml", "name: shop\nservices: {}\n")
        write(home, "projects/shop/api/composer.json", "{}")
        os.symlink(os.path.join(home, "projects"), os.path.join(home, "code"))
        original = plat.HOME
        plat.HOME = home
        try:
            found = presets.discover()
        finally:
            plat.HOME = original
        self.assertEqual([plat.folder_key(f["path"]) for f in found], [plat.folder_key(os.path.join(home, "projects", "shop"))])

    def test_the_same_folder_is_added_once(self):
        root = tempfile.mkdtemp(dir=TMP)
        os.makedirs(os.path.join(root, "work"))
        if not plat.WINDOWS:
            os.symlink(os.path.join(root, "work"), os.path.join(root, "link"))
        config.add_workspace(os.path.join(root, "work"))
        data = config.add_workspace(os.path.join(root, "link") if not plat.WINDOWS else os.path.join(root, "work"))
        matching = [w for w in data["workspaces"] if plat.same_folder(w["path"], os.path.join(root, "work"))]
        self.assertEqual(len(matching), 1)
        self.assertEqual(data["last"], os.path.join(root, "work"))

    def test_other_projects_get_no_preset(self):
        from ervin_dev_tools.core import project as projects

        root = tempfile.mkdtemp(dir=TMP)
        write(root, "compose.yml", "name: blog\nservices: {}\n")
        project = projects.Project(root)
        self.assertIsNone(project.preset)
        self.assertEqual(project.overrides, {})


class ComposeTest(unittest.TestCase):
    def test_services_and_kinds(self):
        data = {"services": {
            "db": {"image": "postgis/postgis:18-3.6", "ports": [{"published": "5432", "target": 5432, "host_ip": "127.0.0.1", "protocol": "tcp"}],
                   "environment": {"POSTGRES_PASSWORD": "x"}},
            "cache": {"image": "valkey/valkey:8"},
            "mail": {"image": "axllent/mailpit:v1", "ports": [{"published": "8025", "target": 8025}]},
            "api": {"build": {"context": "."}, "ports": [{"published": "8000", "target": 8000}], "environment": ["A=1", "B"]},
            "gdal": {"image": "ghcr.io/osgeo/gdal:ubuntu", "profiles": ["tools"]},
        }}
        services = {s["name"]: s for s in compose.services(data)}
        self.assertEqual(services["db"]["kind"], "postgres")
        self.assertEqual(services["cache"]["kind"], "redis")
        self.assertEqual(services["mail"]["kind"], "mail")
        self.assertEqual(services["api"]["image"], "(built here)")
        self.assertEqual(services["api"]["environment"], {"A": "1", "B": ""})
        self.assertNotIn("environment", compose.public_services(list(services.values()))[0])
        self.assertIsNone(compose.kind_of("node:22-alpine"))
        self.assertEqual(compose.kind_of("mariadb:11"), "mysql")


class ParsersTest(unittest.TestCase):
    def test_git_status(self):
        text = ("# branch.oid abc\n# branch.head feature/x\n# branch.upstream origin/feature/x\n# branch.ab +2 -5\n"
                "1 M. N... 100644 100644 100644 a b src/a.ts\n1 .M N... 100644 100644 100644 a b src/b.ts\n"
                "2 RM N... 100644 100644 100644 a b R100 new.ts\told.ts\nu UU N... 1 2 3 4 a b c conflict.ts\n? notes.txt\n")
        info = git_api.parse_status(text)
        self.assertEqual((info["branch"], info["ahead"], info["behind"]), ("feature/x", 2, 5))
        self.assertEqual((info["staged"], info["changed"], info["untracked"], info["conflicts"]), (2, 2, 1, 1))

    def test_remote_without_token(self):
        self.assertEqual(git_api.safe_remote("https://user:ghp_secret@github.com/a/b.git"), "https://github.com/a/b.git")
        self.assertEqual(git_api.safe_remote("git@github.com:a/b.git"), "git@github.com:a/b.git")

    def test_ss(self):
        text = ('LISTEN 0 4096 127.0.0.1:5432 0.0.0.0:* users:(("docker-proxy",pid=1234,fd=4))\n'
                "LISTEN 0 511 *:8081 *:*\nLISTEN 0 128 [::1]:631 [::]:*\n")
        rows = ports_api.parse_ss(text)
        self.assertEqual([(r["port"], r["process"], r["pid"]) for r in rows], [(5432, "docker-proxy", 1234), (8081, "", None), (631, "", None)])
        self.assertEqual(rows[2]["address"], "::1")

    def test_lsof_and_netstat(self):
        rows = ports_api.parse_lsof("p501\ncnode\nn*:3000\nn127.0.0.1:9229\np77\ncpostgres\nn[::1]:5432\n")
        self.assertEqual([(r["port"], r["process"], r["pid"]) for r in rows], [(3000, "node", 501), (9229, "node", 501), (5432, "postgres", 77)])
        netstat = "  TCP    0.0.0.0:135   0.0.0.0:0   LISTENING   1100\n  TCP    [::]:8081   [::]:0   LISTENING   4242\n  TCP  1.2.3.4:5 6.7.8.9:1 ESTABLISHED 1\n"
        rows = ports_api.parse_netstat(netstat, {4242: "node.exe"})
        self.assertEqual([(r["port"], r["process"]) for r in rows], [(135, ""), (8081, "node.exe")])


class ConfigTest(unittest.TestCase):
    def test_workspaces_and_overrides(self):
        folder = tempfile.mkdtemp(dir=TMP)
        write(folder, ".edt.json", json.dumps({"name": "Mine", "variables": {"INFRA": "infra"},
                                                     "containers": {"compose_dirs": ["${INFRA}"], "start": "${FOLDER}/up.sh"}}))
        data = config.add_workspace(folder)
        self.assertTrue(any(w["path"] == folder for w in data["workspaces"]))
        config.add_workspace(folder)
        self.assertEqual(sum(w["path"] == folder for w in config.load()["workspaces"]), 1, "added twice is still once")
        overrides = config.project_overrides(folder)
        self.assertEqual(overrides["containers"]["compose_dirs"], ["infra"])
        self.assertEqual(overrides["containers"]["start"], f"{folder}/up.sh")
        self.assertEqual(config.resolve(folder, "infra"), os.path.join(folder, "infra"))
        config.remove_workspace(folder)
        self.assertFalse(any(w["path"] == folder for w in config.load()["workspaces"]))

    def test_broken_file_is_reported(self):
        folder = tempfile.mkdtemp(dir=TMP)
        write(folder, ".edt.json", "{not json")
        self.assertIn("_error", config.project_overrides(folder))


class ScriptsTest(unittest.TestCase):
    def test_argv(self):
        folder = tempfile.mkdtemp(dir=TMP)
        sh = write(folder, "up.sh", "#!/bin/sh\necho hi\n")
        py = write(folder, "seed.py", "print(1)")
        self.assertEqual(scripts.argv_for("seed.py", folder), [sys.executable, py])
        if not plat.WINDOWS:
            self.assertEqual(scripts.argv_for("up.sh", folder), ["bash", sh])
            os.chmod(sh, 0o755)
            self.assertEqual(scripts.argv_for("up.sh", folder), [sh])
            self.assertEqual(scripts.argv_for("echo hi", folder), ["sh", "-c", "echo hi"])
        self.assertEqual(scripts.argv_for(["a", 1], folder), ["a", "1"])


class JobsTest(unittest.TestCase):
    def test_start_log_url_stop(self):
        job_list = jobs.Jobs("test-" + str(time.time()))
        code = "import time,sys\nprint('Local: \\x1b[32mhttp://localhost:5199/\\x1b[0m', flush=True)\nprint('žđ 100%', flush=True)\ntime.sleep(60)\n"
        job_list.start("server", [sys.executable, "-c", code], "test server")
        with self.assertRaises(RuntimeError):
            job_list.start("server", [sys.executable, "-c", "pass"], "again")
        deadline = time.time() + 10
        while time.time() < deadline and not (job_list.get("server") or {}).get("url"):
            time.sleep(0.2)
        self.assertEqual(job_list.get("server")["url"], "http://localhost:5199/")
        log = job_list.read_log("server")
        self.assertIn("žđ 100%", log["text"])
        self.assertNotIn("\x1b", log["text"])
        self.assertTrue(job_list.stop("server", wait=True))
        self.assertFalse(job_list.running("server"))
        self.assertIn("── stopped ──", job_list.read_log("server")["text"])
        # A later read from the end returns nothing new.
        again = job_list.read_log("server", log["offset"] + 10**6)
        self.assertTrue(again["reset"])

    def test_found_again_after_restart(self):
        key = "test-" + str(time.time())
        first = jobs.Jobs(key)
        first.start("sleeper", [sys.executable, "-c", "import time; time.sleep(30)"], "sleeper")
        second = jobs.Jobs(key)
        self.assertTrue(second.running("sleeper"), "a job of an earlier panel is found again")
        second.stop("sleeper", wait=True)
        self.assertFalse(jobs.Jobs(key).running("sleeper"))

    def test_utf8_cut(self):
        data = "ab€".encode()
        self.assertEqual(jobs.complete_utf8(data[:-1]), 2)
        self.assertEqual(jobs.complete_utf8(data), len(data))


class CrossPlatformTest(unittest.TestCase):
    """Fixes for macOS and Windows, checked here with the system calls replaced."""

    def fake_run(self, answers):
        def run(argv, **_kwargs):
            for prefix, result in answers:
                if argv[:len(prefix)] == prefix:
                    return plat.Result(*result)
            return plat.Result(127, "", "not found")
        return run

    def test_compose_plugin_is_used_when_it_answers(self):
        original = plat.run
        plat.run = self.fake_run([(["docker", "compose", "version"], (0, "2.39.1\n", ""))])
        try:
            self.assertEqual(compose.find_compose(["docker"]), (["docker", "compose"], "2.39.1"))
        finally:
            plat.run = original

    def test_standalone_docker_compose_when_the_plugin_is_missing(self):
        # Homebrew's docker-compose on Apple silicon: `docker compose` fails, `docker-compose` works.
        original_run, original_which = plat.run, plat.which
        plat.run = self.fake_run([(["/opt/homebrew/bin/docker-compose", "version"], (0, "v2.39.1\n", ""))])
        plat.which = lambda name: "/opt/homebrew/bin/docker-compose" if name == "docker-compose" else None
        try:
            self.assertEqual(compose.find_compose(["docker"]), (["/opt/homebrew/bin/docker-compose"], "2.39.1"))
        finally:
            plat.run, plat.which = original_run, original_which

    def test_compose_v1_is_not_used(self):
        original_run, original_which = plat.run, plat.which
        plat.run = self.fake_run([(["/usr/bin/docker-compose", "version"], (0, "1.29.2\n", ""))])
        plat.which = lambda name: "/usr/bin/docker-compose" if name == "docker-compose" else None
        try:
            self.assertEqual(compose.find_compose(["docker"]), (None, ""))
        finally:
            plat.run, plat.which = original_run, original_which

    def test_macos_java_stub_is_not_a_java(self):
        saved = (plat.MAC, plat.run, plat.shutil.which, plat.os.path.realpath)
        plat.MAC = True
        plat.shutil.which = lambda name: "/usr/bin/java" if name == "java" else None
        real = plat.os.path.realpath
        plat.os.path.realpath = lambda p: p if p == "/usr/bin/java" else real(p)
        try:
            plat.run = self.fake_run([(["/usr/libexec/java_home"], (1, "", "Unable to locate a Java Runtime."))])
            if os.path.exists("/usr/libexec/java_home"):
                self.assertIsNone(plat.java_on_path())
            plat.run = self.fake_run([(["/usr/libexec/java_home"], (0, "/Library/Java/JavaVirtualMachines/temurin-21.jdk/Contents/Home\n", ""))])
            if os.path.exists("/usr/libexec/java_home"):
                self.assertEqual(plat.java_on_path(), "/usr/bin/java")
            else:
                self.assertIsNone(plat.java_on_path(), "no java_home tool: the stub can't be told from a JDK")
        finally:
            plat.MAC, plat.run, plat.shutil.which, plat.os.path.realpath = saved

    @unittest.skipIf(plat.WINDOWS, "nvm for Windows keeps no alias files (and * is no file name there)")
    def test_nvm_default_follows_lts_aliases(self):
        home = tempfile.mkdtemp(dir=TMP)
        for version in ("v18.20.4", "v20.18.0", "v22.11.0", "v2.0.0"):
            os.makedirs(os.path.join(home, ".nvm", "versions", "node", version, "bin"))
        write(home, ".nvm/alias/default", "lts/*\n")
        write(home, ".nvm/alias/lts/*", "lts/jod\n")
        write(home, ".nvm/alias/lts/jod", "v22.11.0\n")
        original = plat.HOME
        plat.HOME = home
        try:
            self.assertEqual(plat.nvm_default_bin(), [os.path.join(home, ".nvm", "versions", "node", "v22.11.0", "bin")])
            write(home, ".nvm/alias/default", "node\n")
            self.assertEqual(plat.nvm_default_bin(), [os.path.join(home, ".nvm", "versions", "node", "v22.11.0", "bin")])
            write(home, ".nvm/alias/default", "20\n")
            self.assertEqual(plat.nvm_default_bin(), [os.path.join(home, ".nvm", "versions", "node", "v20.18.0", "bin")])
            write(home, ".nvm/alias/default", "2\n")
            self.assertEqual(plat.nvm_default_bin(), [os.path.join(home, ".nvm", "versions", "node", "v2.0.0", "bin")])
        finally:
            plat.HOME = original

    def test_windows_script_line_keeps_shell_text_in_one_argument(self):
        line = plat.windows_script_line(["docker", "compose", "exec", "db", "sh", "-c", "command -v bash >/dev/null 2>&1; exec sh", "100%"])
        self.assertIn('"command -v bash >/dev/null 2>&1; exec sh"', line)
        self.assertTrue(line.endswith("100%%"), "a % is doubled in a .cmd file")

    def test_page_files_have_fixed_types(self):
        from ervin_dev_tools import server

        self.assertEqual(server.FIXED_TYPES[".js"], "application/javascript")
        self.assertEqual(server.FIXED_TYPES[".css"], "text/css")

    def test_inside_and_same_folder(self):
        root = tempfile.mkdtemp(dir=TMP)
        os.makedirs(os.path.join(root, "a", "b"))
        self.assertTrue(plat.inside(os.path.join(root, "a", "b"), os.path.join(root, "a")))
        self.assertFalse(plat.inside(os.path.join(root, "ab"), os.path.join(root, "a")))
        self.assertTrue(plat.same_folder(os.path.join(root, "a", "..", "a"), os.path.join(root, "a")))


if __name__ == "__main__":
    unittest.main()
