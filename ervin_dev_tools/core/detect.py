"""Looks through a project folder and says what is in it: Docker Compose stacks, Node / PHP / Python packages and
their scripts, Makefiles, git repos, mobile apps (Expo, React Native, Flutter, native Android and iOS), databases in
.env files and SQLite files. Nothing is run and nothing is written; it only reads files, a few levels deep, skipping
dependency and build folders, so even a big monorepo is scanned in well under a second.
"""

from __future__ import annotations

import glob
import json
import os
import re
from urllib.parse import unquote, urlparse

COMPOSE_NAMES = ("compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml")
SKIP = {
    "node_modules", "vendor", "dist", "build", "out", "target", "coverage", "tmp", "temp", "logs", "storage",
    "Pods", "DerivedData", "__pycache__", "venv", "env", "site-packages", "bower_components", "jspm_packages",
}
LOCKFILES = (("bun.lock", "bun"), ("bun.lockb", "bun"), ("pnpm-lock.yaml", "pnpm"), ("yarn.lock", "yarn"),
             ("package-lock.json", "npm"))
WEB_KINDS = {"next": "Next.js", "nuxt": "Nuxt", "vite": "Vite", "@sveltejs/kit": "SvelteKit", "@angular/core": "Angular",
             "@remix-run/react": "Remix", "astro": "Astro", "gatsby": "Gatsby", "electron": "Electron", "express": "Express",
             "@nestjs/core": "NestJS", "fastify": "Fastify", "hono": "Hono", "react-scripts": "Create React App",
             "vue": "Vue", "react": "React", "svelte": "Svelte"}
SQLITE_NAMES = (".sqlite", ".sqlite3", ".db", ".db3")
ENV_NAMES = (".env", ".env.local", ".env.development", ".env.development.local")
DB_ENGINES = {"pgsql": "postgres", "postgres": "postgres", "postgresql": "postgres", "mysql": "mysql", "mariadb": "mysql",
              "sqlite": "sqlite", "sqlite3": "sqlite", "file": "sqlite", "redis": "redis", "rediss": "redis",
              "mongodb": "mongo", "mongodb+srv": "mongo", "sqlsrv": "sqlserver"}


def read_json(path: str) -> dict:
    try:
        with open(path, encoding="utf-8") as file:
            data = json.load(file)
            return data if isinstance(data, dict) else {}
    except (OSError, ValueError):
        return {}


def read_text(path: str, limit: int = 400_000) -> str:
    try:
        with open(path, encoding="utf-8", errors="replace") as file:
            return file.read(limit)
    except OSError:
        return ""


def parse_env(text: str) -> dict:
    """KEY=value lines of a .env file; quotes, `export` and comments dropped."""
    values = {}
    for line in text.splitlines():
        line = line.strip()
        if not line or line.startswith("#") or "=" not in line:
            continue
        key, _, value = line.partition("=")
        key = key.strip()
        if key.startswith("export "):
            key = key[7:].strip()
        value = value.strip()
        if value and value[0] in "\"'":
            end = value.find(value[0], 1)
            value = value[1:end] if end > 0 else value[1:]
        elif " #" in value:
            value = value.split(" #", 1)[0].strip()
        if re.match(r"^[A-Za-z_][A-Za-z0-9_.]*$", key):
            values[key] = value
    return values


def db_from_url(url: str) -> dict | None:
    """postgres://user:pass@host:5432/db, mysql://…, sqlite:///path, redis://… as a connection."""
    try:
        parts = urlparse(url)
    except ValueError:
        return None
    engine = DB_ENGINES.get(parts.scheme.split("+")[0].lower())
    if not engine:
        return None
    if engine == "sqlite":
        return {"engine": "sqlite", "path": unquote(parts.path if parts.netloc in ("", "localhost") else parts.netloc + parts.path)}
    return {
        "engine": engine, "host": parts.hostname or "localhost", "port": parts.port,
        "user": unquote(parts.username or ""), "password": unquote(parts.password or ""),
        "database": unquote(parts.path.lstrip("/").split("?")[0]) if engine != "redis" else (parts.path.lstrip("/") or "0"),
    }


def dbs_from_env(values: dict) -> list[dict]:
    found = []
    for key in ("DATABASE_URL", "DB_URL", "POSTGRES_URL", "MYSQL_URL", "MONGODB_URI", "MONGO_URL", "REDIS_URL"):
        if values.get(key):
            db = db_from_url(values[key])
            if db:
                db["from"] = key
                found.append(db)
    connection = values.get("DB_CONNECTION", "").lower()
    if connection and not values.get("DB_URL"):
        engine = DB_ENGINES.get(connection)
        if engine == "sqlite":
            found.append({"engine": "sqlite", "path": values.get("DB_DATABASE") or "database/database.sqlite", "from": "DB_CONNECTION"})
        elif engine:
            found.append({
                "engine": engine, "host": values.get("DB_HOST", "127.0.0.1"), "from": "DB_CONNECTION",
                "port": int(values["DB_PORT"]) if values.get("DB_PORT", "").isdigit() else None,
                "user": values.get("DB_USERNAME", ""), "password": values.get("DB_PASSWORD", ""), "database": values.get("DB_DATABASE", ""),
            })
    if values.get("REDIS_HOST") and not values.get("REDIS_URL"):
        found.append({"engine": "redis", "host": values["REDIS_HOST"], "from": "REDIS_HOST",
                      "port": int(values["REDIS_PORT"]) if values.get("REDIS_PORT", "").isdigit() else None,
                      "password": "" if values.get("REDIS_PASSWORD", "null") in ("null", "") else values["REDIS_PASSWORD"],
                      "database": values.get("REDIS_DB", "0")})
    return found


def make_targets(text: str) -> list[dict]:
    """Targets of a Makefile with their `## help` text and the first lines of their recipe; pattern rules and
    .SPECIAL targets skipped."""
    targets, seen, current = [], set(), None
    for line in text.splitlines():
        if line.startswith("\t") and current is not None:
            if len(current["recipe"]) < 12:
                current["recipe"].append(line.strip())
            continue
        match = re.match(r"^([A-Za-z0-9][A-Za-z0-9_./-]*)\s*:(?![=:])([^#]*)(?:##\s*(.*))?$", line)
        current = None
        if match and "%" not in match.group(1) and match.group(1) not in seen:
            seen.add(match.group(1))
            current = {"name": match.group(1), "help": (match.group(3) or "").strip(), "recipe": []}
            targets.append(current)
    for target in targets:
        target["recipe"] = "\n".join(target["recipe"])
    return targets


def package_manager(folder: str, root: str, package: dict) -> str:
    declared = str(package.get("packageManager", "")).split("@")[0]
    if declared in ("bun", "pnpm", "yarn", "npm"):
        return declared
    current = folder
    while True:
        for name, manager in LOCKFILES:
            if os.path.exists(os.path.join(current, name)):
                return manager
        if os.path.normcase(current) == os.path.normcase(root) or os.path.dirname(current) == current:
            return "npm"
        current = os.path.dirname(current)


def gradle_application_id(android_dir: str) -> str:
    for name in ("build.gradle", "build.gradle.kts"):
        text = read_text(os.path.join(android_dir, "app", name))
        match = re.search(r"applicationId\s*=?\s*[\"']([\w.]+)[\"']", text) or re.search(r"namespace\s*=?\s*[\"']([\w.]+)[\"']", text)
        if match:
            return match.group(1)
    return ""


def ios_bundle_id(ios_dir: str) -> str:
    for project in glob.glob(os.path.join(ios_dir, "*.xcodeproj", "project.pbxproj")):
        match = re.search(r"PRODUCT_BUNDLE_IDENTIFIER\s*=\s*\"?([\w.\-]+)\"?;", read_text(project))
        if match and "$(" not in match.group(1):
            return match.group(1)
    return ""


def expo_config(folder: str) -> dict:
    data = read_json(os.path.join(folder, "app.json"))
    return data.get("expo", data) if isinstance(data, dict) else {}


def is_sqlite(path: str) -> bool:
    try:
        with open(path, "rb") as file:
            return file.read(16) == b"SQLite format 3\x00"
    except OSError:
        return False


def scan(root: str, max_depth: int = 4, max_entries: int = 40_000) -> dict:
    root = os.path.abspath(root)
    facts = {key: [] for key in ("compose", "node", "composer", "make", "python", "git", "mobile", "env_dbs", "sqlite")}
    facts["root"] = root
    facts["truncated"] = False
    seen = 0
    queue = [(root, 0)]

    def rel(path: str) -> str:
        relative = os.path.relpath(path, root)
        return "." if relative == "." else relative.replace("\\", "/")

    while queue:
        folder, depth = queue.pop(0)
        try:
            entries = list(os.scandir(folder))
        except OSError:
            continue
        seen += len(entries)
        if seen > max_entries:
            facts["truncated"] = True
            break
        names = {entry.name for entry in entries}
        mobile_parent = "package.json" in names or "pubspec.yaml" in names

        if ".git" in names:
            facts["git"].append({"dir": folder, "rel": rel(folder)})

        compose_files = [name for name in COMPOSE_NAMES if name in names]
        if compose_files:
            facts["compose"].append({"dir": folder, "rel": rel(folder), "files": compose_files})

        if "package.json" in names:
            package = read_json(os.path.join(folder, "package.json"))
            dependencies = {**package.get("dependencies", {}), **package.get("devDependencies", {})}
            kinds = [label for dep, label in WEB_KINDS.items() if dep in dependencies]
            entry = {"dir": folder, "rel": rel(folder), "name": package.get("name") or os.path.basename(folder),
                     "manager": package_manager(folder, root, package), "scripts": package.get("scripts") or {},
                     "kinds": kinds, "workspaces": bool(package.get("workspaces"))}
            facts["node"].append(entry)
            if "expo" in dependencies or "react-native" in dependencies:
                expo = expo_config(folder) if "expo" in dependencies else {}
                android_dir = os.path.join(folder, "android")
                ios_dir = os.path.join(folder, "ios")
                facts["mobile"].append({
                    "dir": folder, "rel": rel(folder), "framework": "expo" if "expo" in dependencies else "react-native",
                    "name": expo.get("name") or package.get("name") or os.path.basename(folder),
                    "android_id": (expo.get("android") or {}).get("package") or gradle_application_id(android_dir),
                    "ios_bundle": (expo.get("ios") or {}).get("bundleIdentifier") or ios_bundle_id(ios_dir),
                    "android_dir": android_dir if os.path.isdir(android_dir) else None,
                    "ios_dir": ios_dir if os.path.isdir(ios_dir) else None,
                    "metro_port": 8081,
                })

        if "pubspec.yaml" in names and "flutter:" in read_text(os.path.join(folder, "pubspec.yaml")):
            android_dir, ios_dir = os.path.join(folder, "android"), os.path.join(folder, "ios")
            name = re.search(r"^name:\s*(\S+)", read_text(os.path.join(folder, "pubspec.yaml")), re.M)
            facts["mobile"].append({
                "dir": folder, "rel": rel(folder), "framework": "flutter", "name": name.group(1) if name else os.path.basename(folder),
                "android_id": gradle_application_id(android_dir), "ios_bundle": ios_bundle_id(ios_dir),
                "android_dir": android_dir if os.path.isdir(android_dir) else None, "ios_dir": ios_dir if os.path.isdir(ios_dir) else None,
            })

        # A native Android project. The android/ folder of a React Native or Flutter app is never walked into.
        if ("settings.gradle" in names or "settings.gradle.kts" in names) and not mobile_parent:
            app_gradle = read_text(os.path.join(folder, "app", "build.gradle")) + read_text(os.path.join(folder, "app", "build.gradle.kts"))
            if "com.android.application" in app_gradle or "android {" in app_gradle:
                facts["mobile"].append({"dir": folder, "rel": rel(folder), "framework": "android", "name": os.path.basename(folder),
                                        "android_id": gradle_application_id(folder), "ios_bundle": "", "android_dir": folder, "ios_dir": None})

        xcode = [name for name in names if name.endswith(".xcodeproj")]
        if xcode and os.path.basename(folder) != "ios":
            facts["mobile"].append({"dir": folder, "rel": rel(folder), "framework": "ios", "name": xcode[0][:-10],
                                    "android_id": "", "ios_bundle": ios_bundle_id(folder), "android_dir": None, "ios_dir": folder})

        if "composer.json" in names:
            composer = read_json(os.path.join(folder, "composer.json"))
            scripts = {k: v if isinstance(v, str) else " && ".join(map(str, v)) for k, v in (composer.get("scripts") or {}).items()
                       if not k.startswith(("pre-", "post-"))}
            facts["composer"].append({"dir": folder, "rel": rel(folder), "name": composer.get("name") or os.path.basename(folder),
                                      "scripts": scripts, "laravel": "artisan" in names})

        for makefile in ("Makefile", "makefile", "GNUmakefile"):
            if makefile in names:
                facts["make"].append({"dir": folder, "rel": rel(folder), "file": makefile,
                                      "targets": make_targets(read_text(os.path.join(folder, makefile)))})
                break

        if "manage.py" in names and "django" in read_text(os.path.join(folder, "manage.py")).lower():
            facts["python"].append({"dir": folder, "rel": rel(folder), "kind": "django"})
        elif "pyproject.toml" in names:
            facts["python"].append({"dir": folder, "rel": rel(folder), "kind": "pyproject"})

        for env_name in ENV_NAMES:
            if env_name in names:
                for db in dbs_from_env(parse_env(read_text(os.path.join(folder, env_name)))):
                    if db["engine"] == "sqlite" and db.get("path") and not os.path.isabs(db["path"]):
                        db["path"] = os.path.normpath(os.path.join(folder, db["path"]))
                    db.update({"file": os.path.join(folder, env_name), "rel": rel(os.path.join(folder, env_name)), "dir": folder})
                    facts["env_dbs"].append(db)

        for entry in entries:
            if entry.is_file(follow_symlinks=False) and entry.name.lower().endswith(SQLITE_NAMES) and is_sqlite(entry.path):
                facts["sqlite"].append({"path": entry.path, "rel": rel(entry.path), "size": entry.stat().st_size})

        if depth >= max_depth:
            continue
        for entry in sorted(entries, key=lambda e: e.name):
            if not entry.is_dir(follow_symlinks=False) or entry.name.startswith(".") or entry.name in SKIP:
                continue
            # The android/ and ios/ folders of a React Native or Flutter app belong to that app (found above).
            if mobile_parent and entry.name in ("android", "ios", "web", "macos", "windows", "linux"):
                continue
            queue.append((entry.path, depth + 1))

    # SQLite files that a .env names but that live deeper or in a skipped folder.
    known = {os.path.normcase(item["path"]) for item in facts["sqlite"]}
    for db in facts["env_dbs"]:
        path = db.get("path")
        if db["engine"] == "sqlite" and path and os.path.normcase(path) not in known and is_sqlite(path):
            facts["sqlite"].append({"path": path, "rel": rel(path), "size": os.path.getsize(path)})
            known.add(os.path.normcase(path))
    return facts


def public(facts: dict) -> dict:
    """The facts for the page: database passwords stay in the panel's server."""
    copy = dict(facts)
    copy["env_dbs"] = [{k: ("•••" if k == "password" and v else v) for k, v in db.items()} for db in facts.get("env_dbs", [])]
    return copy
