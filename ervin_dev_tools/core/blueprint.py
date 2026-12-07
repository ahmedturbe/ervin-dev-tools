"""Project setup: from a short form (which apps go in which folder, which database, Redis, mail, the phone) to the
files a project needs and the standard commands that make it run.

Nothing here invents its own way of doing things. The result is a plain Docker Compose stack in one folder (by default
`infra/`) with a Dockerfile per app that needs one, an `.env` with the passwords, and the project's `.edt.json`. New
apps are made by their own official installers (`composer create-project laravel/laravel`, `create-next-app`,
`create-expo-app`, `npm init`), run inside the app's container where the app runs in one, so PHP or Node don't have
to be installed on the computer. The phone side (Metro, tunnels, emulator) is the Phone page's job; the setup only
writes the settings it needs.

    plan(spec, root)            what would be written and run (the page shows it before anything happens)
    python -m ervin_dev_tools.core.blueprint run <plan.json>
                                writes the files and runs the steps one by one (as a job, so the log shows it)

Files that already exist are never overwritten, so running the setup again only adds what is missing.
"""

from __future__ import annotations

import json
import os
import platform
import re
import secrets
import socket
import subprocess
import sys

from . import compose, detect, plat

# The form ---------------------------------------------------------------------------------------------------------

APPS = {
    "laravel": {
        "title": "Laravel API", "folder": "backend", "port": 8000, "runs": "container",
        "versions": ["8.4", "8.3", "8.2"], "version_label": "PHP",
        "about": "PHP with Composer and the usual extensions, served by `php artisan serve`. A queue worker and the "
                 "scheduler can run next to it.",
        "new": "composer create-project laravel/laravel",
    },
    "nextjs": {
        "title": "Next.js web", "folder": "web", "port": 3000, "runs": "container",
        "versions": ["22", "24", "20"], "version_label": "Node",
        "about": "Next.js dev server in a Node container.",
        "new": "create-next-app",
    },
    "node": {
        "title": "Node.js app", "folder": "api", "port": 4000, "runs": "container",
        "versions": ["22", "24", "20"], "version_label": "Node",
        "about": "Any Node app (Express, Nest, Fastify…) started with `npm run dev`.",
        "new": "a small starter server",
    },
    "expo": {
        "title": "React Native app (Expo)", "folder": "app", "port": 8081, "runs": "computer",
        "versions": [], "version_label": "",
        "about": "Runs on this computer: Metro serves it to an Android phone or emulator, or to the iOS Simulator on a "
                 "Mac. It reaches the API as localhost through the phone's tunnels.",
        "new": "create-expo-app",
    },
}

DATABASES = {
    "postgres": {"title": "PostgreSQL", "versions": ["17", "18", "16"], "port": 5432},
    "postgis": {"title": "PostgreSQL + PostGIS", "versions": ["17-3.5", "16-3.5"], "port": 5432},
    "mysql": {"title": "MySQL", "versions": ["8.4", "9.4"], "port": 3306},
    "mariadb": {"title": "MariaDB", "versions": ["11.8", "11.4"], "port": 3306},
}

EXTRAS = {
    "redis": {"title": "Redis", "about": "cache, queues and sessions", "port": 6379},
    "mailpit": {"title": "Mailpit", "about": "catches every e-mail the apps send, with a web inbox", "port": 8025},
    "minio": {"title": "MinIO", "about": "S3-compatible file storage", "port": 9000},
}

PHONES = {
    "android": "Android phone or emulator",
    "ios": "iOS Simulator (macOS with Xcode)",
    "none": "No phone yet",
}

SLUG = re.compile(r"^[a-z0-9][a-z0-9_-]{0,40}$")
FOLDER = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]{0,60}(/[A-Za-z0-9][A-Za-z0-9._-]{0,60}){0,3}$")
NPM_NAME = re.compile(r"^[a-z0-9][a-z0-9._-]*$")
APP_ID = re.compile(r"^[a-zA-Z][a-zA-Z0-9_]*(\.[a-zA-Z][a-zA-Z0-9_]*)+$")


class BlueprintError(ValueError):
    """A message for the page, written for the user."""


def catalog() -> dict:
    return {"apps": APPS, "databases": DATABASES, "extras": EXTRAS, "phones": PHONES, "mac": plat.MAC}


def slug(text: str) -> str:
    value = re.sub(r"[^a-z0-9_-]+", "-", (text or "").lower()).strip("-_")
    return value[:40] or "app"


def _has_files(folder: str) -> bool:
    try:
        return any(not name.startswith(".") for name in os.listdir(folder))
    except OSError:
        return False


def detect_app(folder: str) -> str | None:
    """Which kind of app a folder already holds, from its composer.json / package.json."""
    composer = detect.read_json(os.path.join(folder, "composer.json"))
    if "laravel/framework" in (composer.get("require") or {}):
        return "laravel"
    package = detect.read_json(os.path.join(folder, "package.json"))
    deps = {**(package.get("dependencies") or {}), **(package.get("devDependencies") or {})}
    if "expo" in deps or "react-native" in deps:
        return "expo"
    if "next" in deps:
        return "nextjs"
    if package:
        return "node"
    return None


def suggest(root: str) -> dict:
    """A first form for the folder: the apps already in its subfolders are found and kept as they are."""
    apps = []
    try:
        entries = sorted((e for e in os.scandir(root) if e.is_dir() and not e.name.startswith(".") and e.name not in detect.SKIP),
                         key=lambda e: e.name)
    except OSError:
        entries = []
    for entry in entries:
        kind = detect_app(entry.path)
        if kind:
            apps.append({"type": kind, "folder": entry.name, "mode": "existing", "version": (APPS[kind]["versions"] or [""])[0],
                         "port": APPS[kind]["port"]})
    if detect_app(root):
        kind = detect_app(root)
        apps.append({"type": kind, "folder": ".", "mode": "existing", "version": (APPS[kind]["versions"] or [""])[0], "port": APPS[kind]["port"]})
    used = {a["port"] for a in apps}
    for app in apps:  # two found apps of one kind get different ports
        if [a["port"] for a in apps].count(app["port"]) > 1:
            while app["port"] in used:
                app["port"] += 1
            used.add(app["port"])
    return {
        "name": slug(os.path.basename(os.path.normpath(root))),
        "infra": "infra",
        "apps": apps,
        "database": {"type": "postgres", "version": "17"} if any(a["type"] in ("laravel", "node") for a in apps) or not apps else {"type": "none"},
        "extras": {"redis": any(a["type"] == "laravel" for a in apps), "mailpit": any(a["type"] == "laravel" for a in apps), "minio": False},
        "phone": {"target": "android" if any(a["type"] == "expo" for a in apps) else "none", "app_id": ""},
        "queue": False,
        "scheduler": False,
    }


# Checking the form ------------------------------------------------------------------------------------------------

def _inside(root: str, folder: str) -> str:
    if folder in (".", ""):
        return os.path.normpath(root)
    if not FOLDER.match(folder) or ".." in folder.split("/"):
        raise BlueprintError(f"“{folder}” is not a folder name this setup can use: letters, digits, - _ . and / only.")
    return os.path.normpath(os.path.join(root, *folder.split("/")))


def validate(spec: dict, root: str) -> dict:
    """The form, checked and with defaults filled in; a BlueprintError says what to fix."""
    if not isinstance(spec, dict):
        raise BlueprintError("The setup form is empty.")
    name = str(spec.get("name") or "").strip().lower()
    if not SLUG.match(name):
        raise BlueprintError("The project name may have lowercase letters, digits, - and _ (it names the containers).")
    infra = str(spec.get("infra") or "infra").strip().strip("/")
    _inside(root, infra)
    if infra == ".":
        raise BlueprintError("Give the infra its own folder (e.g. infra), next to the apps.")

    apps, folders, ports = [], {}, {}
    for raw in spec.get("apps") or []:
        kind = raw.get("type")
        if kind not in APPS:
            raise BlueprintError(f"Unknown kind of app: {kind}.")
        meta = APPS[kind]
        folder = str(raw.get("folder") or meta["folder"]).strip().strip("/")
        path = _inside(root, folder)
        if folder == infra:
            raise BlueprintError(f"{meta['title']} and the infra can't share the folder {folder}.")
        if folder in folders:
            raise BlueprintError(f"Two apps in one folder: {folder}.")
        folders[folder] = kind
        mode = raw.get("mode") if raw.get("mode") in ("new", "existing") else ("existing" if _has_files(path) else "new")
        if mode == "new" and _has_files(path):
            found = detect_app(path)
            raise BlueprintError(f"{folder} already has files" + (f" (a {APPS[found]['title']})" if found else "")
                                 + ": choose “Use the code in the folder”, or another folder for a new app.")
        if mode == "existing" and not _has_files(path):
            raise BlueprintError(f"{folder} is empty: choose “New” to make a new {meta['title']} there.")
        if kind in ("nextjs", "node", "expo") and mode == "new" and not NPM_NAME.match(os.path.basename(path)):
            raise BlueprintError(f"For a new {meta['title']} the folder name must be lowercase, without spaces ({folder}).")
        version = str(raw.get("version") or (meta["versions"] or [""])[0])
        if meta["versions"] and version not in meta["versions"]:
            raise BlueprintError(f"{meta['version_label']} {version} is not offered for {meta['title']}.")
        # Metro always gets 8081: the Phone page starts it there and makes the phone's tunnel to it.
        port = 8081 if kind == "expo" else int(raw.get("port") or meta["port"])
        if not 1024 <= port <= 65535:
            raise BlueprintError(f"Port {port} for {folder}: use 1024–65535.")
        if port in ports:
            raise BlueprintError(f"Port {port} is used twice ({ports[port]} and {folder}).")
        ports[port] = folder
        apps.append({"type": kind, "folder": folder, "path": path, "mode": mode, "version": version, "port": port,
                     "service": slug(os.path.basename(path) if folder != "." else kind)})
    if not apps and (spec.get("database") or {}).get("type", "none") in (None, "none"):
        raise BlueprintError("Add at least one app or a database.")
    if sum(1 for a in apps if a["type"] == "expo") > 1:
        raise BlueprintError("One React Native app per setup, please.")
    services = [a["service"] for a in apps if APPS[a["type"]]["runs"] == "container"]
    if len(set(services)) != len(services):
        raise BlueprintError("Two apps would get the same container name: give their folders different names.")

    database = dict(spec.get("database") or {"type": "none"})
    if database.get("type", "none") != "none":
        if database["type"] not in DATABASES:
            raise BlueprintError(f"Unknown database {database['type']}.")
        versions = DATABASES[database["type"]]["versions"]
        database["version"] = str(database.get("version") or versions[0])
        if database["version"] not in versions:
            raise BlueprintError(f"{DATABASES[database['type']]['title']} {database['version']} is not offered.")
        database["port"] = int(database.get("port") or DATABASES[database["type"]]["port"])
    else:
        database = {"type": "none"}
    extras = {key: bool((spec.get("extras") or {}).get(key)) for key in EXTRAS}

    phone = dict(spec.get("phone") or {})
    phone["target"] = phone.get("target") if phone.get("target") in PHONES else "none"
    phone["app_id"] = str(phone.get("app_id") or "").strip()
    if phone["app_id"] and not APP_ID.match(phone["app_id"]):
        raise BlueprintError("The app id looks like com.example.shop (letters, digits and _, parts joined by dots).")
    if phone["target"] == "ios" and not plat.MAC:
        raise BlueprintError("The iOS Simulator runs only on a Mac with Xcode. Choose Android, or set this up on a Mac.")
    if phone["target"] != "none" and not any(a["type"] == "expo" for a in apps):
        phone["target"] = "none"

    for name_, port in ((database.get("type"), database.get("port")),):
        if port and port in ports:
            raise BlueprintError(f"Port {port} is used by {ports[port]} and the database.")
    return {"name": name, "infra": infra, "apps": apps, "database": database, "extras": extras, "phone": phone,
            "queue": bool(spec.get("queue")) and any(a["type"] == "laravel" for a in apps),
            "scheduler": bool(spec.get("scheduler")) and any(a["type"] == "laravel" for a in apps)}


# YAML (Compose files) without a YAML library ----------------------------------------------------------------------

_PLAIN = re.compile(r"^[A-Za-z_./-][A-Za-z0-9_./-]*$")
_SPECIAL = {"true", "false", "yes", "no", "on", "off", "null", "y", "n", "~"}


def _scalar(value) -> str:
    if isinstance(value, bool):
        return "true" if value else "false"
    if isinstance(value, (int, float)):
        return str(value)
    text = str(value)
    if _PLAIN.match(text) and text.lower() not in _SPECIAL:
        return text
    return json.dumps(text, ensure_ascii=False)  # a JSON string is a valid double-quoted YAML string


def to_yaml(value, indent: int = 0) -> str:
    """Block-style YAML for dicts, lists and scalars, the subset a Compose file needs. Strings that could be read as
    something else (ports like 80:80, ${VARIABLES}, yes/no) are quoted."""
    pad = "  " * indent
    lines = []
    if isinstance(value, dict):
        for key, item in value.items():
            if isinstance(item, dict) and item:
                lines.append(f"{pad}{_scalar(key)}:")
                lines.append(to_yaml(item, indent + 1))
            elif isinstance(item, list) and item:
                lines.append(f"{pad}{_scalar(key)}:")
                lines.append(to_yaml(item, indent + 1))
            elif isinstance(item, (dict, list)):
                lines.append(f"{pad}{_scalar(key)}: {'{}' if isinstance(item, dict) else '[]'}")
            elif isinstance(item, str) and "\n" in item:
                lines.append(f"{pad}{_scalar(key)}: |")
                lines.extend(f"{pad}  {line}" for line in item.rstrip("\n").split("\n"))
            else:
                lines.append(f"{pad}{_scalar(key)}: {_scalar(item)}")
    elif isinstance(value, list):
        for item in value:
            if isinstance(item, dict) and item:
                inner = to_yaml(item, indent + 1).split("\n")
                lines.append(f"{pad}- {inner[0].strip()}")
                lines.extend(inner[1:])
            else:
                lines.append(f"{pad}- {_scalar(item)}")
    else:
        lines.append(f"{pad}{_scalar(value)}")
    return "\n".join(line for line in lines if line != "")


# From the form to files and steps ---------------------------------------------------------------------------------

def port_in_use(port: int) -> bool:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as probe:
        probe.settimeout(0.3)
        return probe.connect_ex(("127.0.0.1", port)) == 0


def _password() -> str:
    return secrets.token_urlsafe(18).replace("-", "x").replace("_", "y")


def _rel(path: str, start: str) -> str:
    return os.path.relpath(path, start).replace("\\", "/")


NODE_STARTER = """// A starting point: replace it with Express, Fastify, Nest… `npm run dev` restarts it on every change.
// PORT, HOST and the DATABASE_URL / REDIS_URL of the stack come from infra/compose.yaml.
const http = require('node:http');

const port = Number(process.env.PORT) || 4000;
const host = process.env.HOST || '0.0.0.0';

http.createServer((request, response) => {
  response.writeHead(200, { 'Content-Type': 'application/json' });
  response.end(JSON.stringify({ ok: true, path: request.url, database: Boolean(process.env.DATABASE_URL) }));
}).listen(port, host, () => console.log(`Listening on http://localhost:${port}`));
"""

def _dockerfile_laravel(php: str) -> str:
    return f"""# PHP {php} for Laravel: Composer and the extensions Laravel's usual packages need.
# install-php-extensions is the standard installer used by the official PHP images' docs.
FROM php:{php}-cli
COPY --from=mlocati/php-extension-installer /usr/bin/install-php-extensions /usr/local/bin/
RUN install-php-extensions pdo_pgsql pdo_mysql redis pcntl intl zip bcmath gd exif opcache \\
 && apt-get update && apt-get install -y --no-install-recommends git unzip \\
 && rm -rf /var/lib/apt/lists/*
COPY --from=composer:2 /usr/bin/composer /usr/local/bin/composer
ENV COMPOSER_HOME=/tmp/composer
WORKDIR /app
"""


def build(spec: dict, root: str, existing_env: dict | None = None) -> dict:
    """The files and steps for a checked form. `existing_env` is the infra/.env already on disk: its passwords are
    kept, so running the setup again never changes them."""
    env_old = existing_env or {}
    infra_dir = _inside(root, spec["infra"])
    name = spec["name"]
    files: list[dict] = []
    steps: list[dict] = []
    warnings: list[str] = []
    env: dict[str, str] = {}
    services: dict[str, dict] = {}
    volumes: dict[str, dict] = {}
    posix = not plat.WINDOWS
    if posix:
        env["UID"] = env_old.get("UID") or str(os.getuid())
        env["GID"] = env_old.get("GID") or str(os.getgid())
    user = {"user": "${UID:-1000}:${GID:-1000}"} if posix else {}

    # The database ---------------------------------------------------------------------------------------------
    db = spec["database"]
    db_service, db_env, db_url = None, {}, ""
    if db["type"] in ("postgres", "postgis"):
        db_service = "postgres"
        env["POSTGRES_DB"] = env_old.get("POSTGRES_DB") or name.replace("-", "_")
        env["POSTGRES_USER"] = env_old.get("POSTGRES_USER") or name.replace("-", "_")
        env["POSTGRES_PASSWORD"] = env_old.get("POSTGRES_PASSWORD") or _password()
        image = f"postgres:{db['version']}" if db["type"] == "postgres" else f"postgis/postgis:{db['version']}"
        # Postgres 18 keeps its data one level up (/var/lib/postgresql/18/docker) and wants that folder mounted.
        data_dir = "/var/lib/postgresql" if int(db["version"].split("-")[0]) >= 18 else "/var/lib/postgresql/data"
        services["postgres"] = {
            "image": image,
            "restart": "unless-stopped",
            "environment": {"POSTGRES_DB": "${POSTGRES_DB}", "POSTGRES_USER": "${POSTGRES_USER}", "POSTGRES_PASSWORD": "${POSTGRES_PASSWORD}"},
            "ports": [f"127.0.0.1:{db['port']}:5432"],
            "volumes": [f"postgres_data:{data_dir}"],
            "healthcheck": {"test": ["CMD-SHELL", "pg_isready -U $${POSTGRES_USER} -d $${POSTGRES_DB}"], "interval": "5s",
                            "timeout": "5s", "retries": 20},
        }
        volumes["postgres_data"] = {}
        db_env = {"DB_CONNECTION": "pgsql", "DB_HOST": "postgres", "DB_PORT": "5432", "DB_DATABASE": "${POSTGRES_DB}",
                  "DB_USERNAME": "${POSTGRES_USER}", "DB_PASSWORD": "${POSTGRES_PASSWORD}"}
        db_url = "postgres://${POSTGRES_USER}:${POSTGRES_PASSWORD}@postgres:5432/${POSTGRES_DB}"
        if db["type"] == "postgis" and plat.MAC and platform.machine() == "arm64":
            warnings.append("The PostGIS images are built for Intel only: on this Mac they run emulated, which works but is slower.")
    elif db["type"] in ("mysql", "mariadb"):
        db_service = db["type"]
        env["DB_NAME"] = env_old.get("DB_NAME") or name.replace("-", "_")
        env["DB_USER"] = env_old.get("DB_USER") or name.replace("-", "_")
        env["DB_PASSWORD"] = env_old.get("DB_PASSWORD") or _password()
        env["DB_ROOT_PASSWORD"] = env_old.get("DB_ROOT_PASSWORD") or _password()
        health = (["CMD", "healthcheck.sh", "--connect", "--innodb_initialized"] if db["type"] == "mariadb"
                  else ["CMD-SHELL", "mysqladmin ping -h 127.0.0.1 -p$${MYSQL_ROOT_PASSWORD} --silent"])
        services[db_service] = {
            "image": f"{db['type']}:{db['version']}",
            "restart": "unless-stopped",
            "environment": {"MYSQL_DATABASE": "${DB_NAME}", "MYSQL_USER": "${DB_USER}", "MYSQL_PASSWORD": "${DB_PASSWORD}",
                            "MYSQL_ROOT_PASSWORD": "${DB_ROOT_PASSWORD}"},
            "ports": [f"127.0.0.1:{db['port']}:3306"],
            "volumes": [f"{db_service}_data:/var/lib/mysql"],
            "healthcheck": {"test": health, "interval": "5s", "timeout": "5s", "retries": 20},
        }
        volumes[f"{db_service}_data"] = {}
        db_env = {"DB_CONNECTION": "mariadb" if db["type"] == "mariadb" else "mysql", "DB_HOST": db_service, "DB_PORT": "3306",
                  "DB_DATABASE": "${DB_NAME}", "DB_USERNAME": "${DB_USER}", "DB_PASSWORD": "${DB_PASSWORD}"}
        db_url = f"mysql://${{DB_USER}}:${{DB_PASSWORD}}@{db_service}:3306/${{DB_NAME}}"

    extras = spec["extras"]
    if extras["redis"]:
        services["redis"] = {"image": "redis:8-alpine", "restart": "unless-stopped", "ports": [f"127.0.0.1:{EXTRAS['redis']['port']}:6379"],
                             "volumes": ["redis_data:/data"],
                             "healthcheck": {"test": ["CMD", "redis-cli", "ping"], "interval": "5s", "timeout": "5s", "retries": 20}}
        volumes["redis_data"] = {}
    if extras["mailpit"]:
        services["mailpit"] = {"image": "axllent/mailpit:latest", "restart": "unless-stopped",
                               "ports": ["127.0.0.1:8025:8025", "127.0.0.1:1025:1025"]}
    if extras["minio"]:
        env["MINIO_ROOT_USER"] = env_old.get("MINIO_ROOT_USER") or "minio"
        env["MINIO_ROOT_PASSWORD"] = env_old.get("MINIO_ROOT_PASSWORD") or _password()
        services["minio"] = {"image": "minio/minio:latest", "restart": "unless-stopped", "command": "server /data --console-address :9001",
                             "environment": {"MINIO_ROOT_USER": "${MINIO_ROOT_USER}", "MINIO_ROOT_PASSWORD": "${MINIO_ROOT_PASSWORD}"},
                             "ports": ["127.0.0.1:9000:9000", "127.0.0.1:9001:9001"], "volumes": ["minio_data:/data"]}
        volumes["minio_data"] = {}

    healthy = {s: {"condition": "service_healthy"} for s in (db_service, "redis" if extras["redis"] else None) if s}

    # The apps -------------------------------------------------------------------------------------------------
    api_port = next((a["port"] for a in spec["apps"] if a["type"] in ("laravel", "node")), None)
    api_service = next((a["service"] for a in spec["apps"] if a["type"] in ("laravel", "node")), None)
    for app in spec["apps"]:
        folder_from_infra = _rel(app["path"], infra_dir)
        service = app["service"]
        if app["type"] == "laravel":
            dockerfile = os.path.join(infra_dir, "docker", service, "Dockerfile")
            files.append({"path": dockerfile, "content": _dockerfile_laravel(app["version"])})
            app_env = {"HOME": "/tmp", "APP_URL": f"http://localhost:{app['port']}", "PHP_CLI_SERVER_WORKERS": "4", **db_env}
            if extras["redis"]:
                app_env.update({"REDIS_HOST": "redis", "REDIS_PORT": "6379", "CACHE_STORE": "redis", "QUEUE_CONNECTION": "redis"})
            if extras["mailpit"]:
                app_env.update({"MAIL_MAILER": "smtp", "MAIL_HOST": "mailpit", "MAIL_PORT": "1025"})
            if extras["minio"]:
                app_env.update({"AWS_ENDPOINT": "http://minio:9000", "AWS_USE_PATH_STYLE_ENDPOINT": "true",
                                "AWS_ACCESS_KEY_ID": "${MINIO_ROOT_USER}", "AWS_SECRET_ACCESS_KEY": "${MINIO_ROOT_PASSWORD}"})
            base = {"build": {"context": f"./docker/{service}"}, "image": f"{name}-{service}:dev", **user,
                    "working_dir": "/app", "volumes": [f"{folder_from_infra}:/app"], "environment": app_env}
            # PHP's own server with Laravel's router, which is what `artisan serve` runs; called directly because
            # `artisan serve` hides the settings above from it and the app would read only backend/.env.
            services[service] = {**base, "restart": "unless-stopped",
                                 "command": ["sh", "-c", f"cd public && exec php -S 0.0.0.0:{app['port']} "
                                             "../vendor/laravel/framework/src/Illuminate/Foundation/resources/server.php"],
                                 "ports": [f"127.0.0.1:{app['port']}:{app['port']}"], **({"depends_on": healthy} if healthy else {})}
            if spec["queue"]:
                services[f"{service}-queue"] = {**base, "restart": "unless-stopped", "command": "php artisan queue:work --tries=3",
                                                "depends_on": {service: {"condition": "service_started"}}}
            if spec["scheduler"]:
                services[f"{service}-scheduler"] = {**base, "restart": "unless-stopped", "command": "php artisan schedule:work",
                                                    "depends_on": {service: {"condition": "service_started"}}}
            if app["mode"] == "new":
                steps.append({"title": f"Build the PHP {app['version']} image for {app['folder']}", "compose": ["build", service]})
                steps.append({"title": f"New Laravel app in {app['folder']} (composer create-project)", "if_empty": app["path"],
                              "compose": ["run", "--rm", "--no-deps", service, "composer", "create-project", "--prefer-dist", "laravel/laravel", "."]})
            elif not os.path.isdir(os.path.join(app["path"], "vendor")):
                steps.append({"title": f"Build the PHP {app['version']} image for {app['folder']}", "compose": ["build", service]})
                steps.append({"title": f"composer install in {app['folder']}", "compose": ["run", "--rm", "--no-deps", service, "composer", "install"]})
        elif app["type"] in ("nextjs", "node"):
            app_env = {"HOME": "/tmp", "PORT": str(app["port"])}
            if app["type"] == "nextjs":
                app_env.update({"WATCHPACK_POLLING": "true"})
                if api_port:
                    app_env.update({"NEXT_PUBLIC_API_URL": f"http://localhost:{api_port}", "API_INTERNAL_URL": f"http://{api_service}:{api_port}"})
                command = f"npm run dev -- --hostname 0.0.0.0 --port {app['port']}"
            else:
                app_env["HOST"] = "0.0.0.0"
                if db_url:
                    app_env["DATABASE_URL"] = db_url
                if extras["redis"]:
                    app_env["REDIS_URL"] = "redis://redis:6379"
                command = "npm run dev"
            services[service] = {"image": f"node:{app['version']}", "restart": "unless-stopped", **user, "working_dir": "/app",
                                 "command": command, "volumes": [f"{folder_from_infra}:/app"], "environment": app_env,
                                 "ports": [f"127.0.0.1:{app['port']}:{app['port']}"],
                                 **({"depends_on": healthy} if healthy and app["type"] == "node" else {})}
            if app["mode"] == "new" and app["type"] == "nextjs":
                # create-next-app also wants to write next to the app's folder, which in the container is / (root
                # only): it works in /tmp/app, the same folder mounted a second time.
                steps.append({"title": f"New Next.js app in {app['folder']} (create-next-app)", "if_empty": app["path"],
                              "compose": ["run", "--rm", "--no-deps", "-v", f"{app['path']}:/tmp/app", "-w", "/tmp/app", service,
                                          "npx", "--yes", "create-next-app@latest", ".", "--yes"]})
            elif app["mode"] == "new":
                # `npm init` alone leaves nothing to run: a small server answers, to be replaced by the real app.
                files.append({"path": os.path.join(app["path"], "package.json"), "content": json.dumps(
                    {"name": os.path.basename(app["path"]), "version": "0.1.0", "private": True,
                     "scripts": {"dev": "node --watch index.js", "start": "node index.js"}}, indent=2) + "\n"})
                files.append({"path": os.path.join(app["path"], "index.js"), "content": NODE_STARTER})
            elif not os.path.isdir(os.path.join(app["path"], "node_modules")):
                steps.append({"title": f"npm install in {app['folder']}", "compose": ["run", "--rm", "--no-deps", service, "npm", "install"]})
        elif app["type"] == "expo":
            npx = plat.which("npx")
            if not npx:
                warnings.append("Node.js is needed on this computer for the React Native app (Metro runs here and serves "
                                "the phone): install it, then press Preview again.")
            if app["mode"] == "new":
                steps.append({"title": f"New React Native app in {app['folder']} (create-expo-app)", "if_empty": app["path"],
                              "argv": [npx or "npx", "--yes", "create-expo-app@latest", app["folder"], "--yes"], "cwd": root})
            elif not os.path.isdir(os.path.join(app["path"], "node_modules")):
                manager = detect.package_manager(app["path"], root, detect.read_json(os.path.join(app["path"], "package.json")))
                steps.append({"title": f"{manager} install in {app['folder']}", "argv": [plat.which(manager) or manager, "install"], "cwd": app["path"]})
            if api_port:
                steps.append({"title": f"API address for the app ({app['folder']}/.env)", "env_key": {
                    "path": os.path.join(app["path"], ".env"), "key": "EXPO_PUBLIC_API_URL", "value": f"http://localhost:{api_port}"}})
            if spec["phone"]["app_id"]:
                steps.append({"title": f"App id {spec['phone']['app_id']} in {app['folder']}/app.json", "app_id": {
                    "path": os.path.join(app["path"], "app.json"), "value": spec["phone"]["app_id"]}})

    # The stack's own files ------------------------------------------------------------------------------------
    if services:
        stack = {"name": name, "services": services}
        if volumes:
            stack["volumes"] = volumes
        header = (f"# {name}: the local stack, made by Ervin Dev Tools' project setup. It is a plain Docker Compose file:\n"
                  f"#   docker compose up -d      start (from this folder)\n"
                  f"#   docker compose stop       stop; the data in the volumes is kept\n"
                  f"# The settings under environment: win over the apps' own .env files.\n"
                  f"# Passwords are in .env next to this file (not committed: see .gitignore).\n")
        files.append({"path": os.path.join(infra_dir, "compose.yaml"), "content": header + to_yaml(stack) + "\n"})
        env_text = "# Local passwords and settings for compose.yaml. Keep this file out of git.\n" + \
                   "".join(f"{key}={value}\n" for key, value in env.items())
        files.append({"path": os.path.join(infra_dir, ".env"), "content": env_text, "secret": True})
        example = "".join(f"{key}=\n" if "PASSWORD" in key else f"{key}={value}\n" for key, value in env.items())
        files.append({"path": os.path.join(infra_dir, ".env.example"), "content": "# Copy to .env and fill in the passwords.\n" + example})
        files.append({"path": os.path.join(infra_dir, ".gitignore"), "content": ".env\n"})
        steps.append({"title": "Start the stack (docker compose up)", "compose": ["up", "-d", "--build", "--wait"]})
        for app in spec["apps"]:
            if app["type"] == "laravel" and app["mode"] == "new" and db_service:
                steps.append({"title": f"Laravel's tables in the {DATABASES[db['type']]['title']} database (artisan migrate)",
                              "compose": ["exec", "-T", app["service"], "php", "artisan", "migrate", "--force"]})

    # The project's own settings for this tool -----------------------------------------------------------------
    tunnels = sorted({a["port"] for a in spec["apps"] if a["type"] in ("laravel", "node", "nextjs")}
                     | ({8081} if any(a["type"] == "expo" for a in spec["apps"]) else set())
                     | ({8025} if extras["mailpit"] else set()))
    edt: dict = {"name": name, "containers": {"compose_dirs": [spec["infra"]]}}
    if any(a["type"] == "expo" for a in spec["apps"]):
        edt["mobile"] = {"tunnels": tunnels, **({"app_id": spec["phone"]["app_id"]} if spec["phone"]["app_id"] else {})}
        if api_service:
            edt["mobile"]["needs_service"] = api_service
    links = [{"label": f"{APPS[a['type']]['title']} ({a['folder']})", "url": f"http://localhost:{a['port']}"}
             for a in spec["apps"] if a["type"] in ("laravel", "node", "nextjs")]
    if extras["mailpit"]:
        links.append({"label": "Mailpit: every e-mail the apps send", "url": "http://localhost:8025"})
    if extras["minio"]:
        links.append({"label": "MinIO console", "url": "http://localhost:9001"})
    if links:
        edt["links"] = links
    files.append({"path": os.path.join(root, ".edt.json"), "content": json.dumps(edt, indent=2) + "\n"})

    # What is already there --------------------------------------------------------------------------------------
    for item in files:
        item["exists"] = os.path.exists(item["path"])
        item["rel"] = _rel(item["path"], root)
    for item in files:
        if item["exists"] and item["rel"] in (_rel(os.path.join(infra_dir, "compose.yaml"), root),):
            warnings.append(f"{item['rel']} already exists and is kept as it is: the stack in it is used, not the one above.")
    for other in detect.COMPOSE_NAMES:
        if other != "compose.yaml" and os.path.exists(os.path.join(infra_dir, other)):
            warnings.append(f"{_rel(os.path.join(infra_dir, other), root)} is already there; Compose would read it instead of "
                            "compose.yaml. Rename or merge one of them.")
    taken = []
    own_running = set()
    if os.path.exists(os.path.join(infra_dir, "compose.yaml")) and compose.engine()["ok"]:
        states, _error = compose.ps(infra_dir)
        if states and any(s["state"] == "running" for s in states.values()):
            data, _error = compose.config(infra_dir)
            own_running = {p["published"] for s in compose.services(data) for p in s["ports"]}
    for service in services.values():
        for port in service.get("ports", []):
            number = int(str(port).split(":")[-2])
            if number not in own_running and port_in_use(number):
                taken.append(number)
    if taken:
        warnings.append("Already in use on this computer: port " + ", ".join(map(str, sorted(set(taken))))
                        + ". If it is another project's container, stop that one first; or change the port here.")
    if steps and not compose.engine()["ok"] and any("compose" in s for s in steps):
        warnings.append("No container engine answers: " + compose.engine()["detail"])

    return {"spec": spec, "root": root, "infra_dir": infra_dir, "files": files, "steps": steps, "warnings": warnings,
            "phone": spec["phone"]}


def plan(raw_spec: dict, root: str) -> dict:
    spec = validate(raw_spec, root)
    infra_dir = _inside(root, spec["infra"])
    existing = detect.parse_env(detect.read_text(os.path.join(infra_dir, ".env")))
    return build(spec, root, existing)


def public(result: dict) -> dict:
    """What the page sees: the files with their text (but never the .env with the passwords) and the steps."""
    files = []
    for item in result["files"]:
        content = item["content"]
        if item.get("secret"):
            content = re.sub(r"(?m)^([A-Z_]*PASSWORD[A-Z_]*)=.*$", r"\1=••••••••", content)
        files.append({"path": item["rel"], "content": content, "exists": item["exists"]})
    steps = []
    for step in result["steps"]:
        if "compose" in step:
            command = "docker compose " + " ".join(step["compose"])
            where = _rel(result["infra_dir"], result["root"])
        elif "argv" in step:
            command = " ".join([os.path.basename(step["argv"][0])] + step["argv"][1:])
            where = _rel(step["cwd"], result["root"])
        elif "env_key" in step:
            command = f"{step['env_key']['key']}={step['env_key']['value']} (added only when the key is missing)"
            where = _rel(os.path.dirname(step["env_key"]["path"]), result["root"])
        else:
            command = f"expo.android.package and expo.ios.bundleIdentifier = {step['app_id']['value']} (only when not set)"
            where = _rel(os.path.dirname(step["app_id"]["path"]), result["root"])
        steps.append({"title": step["title"], "command": command, "where": where})
    return {"files": files, "steps": steps, "warnings": result["warnings"], "phone": result["phone"],
            "can_create": not any(w.startswith("No container engine") or w.startswith("Node.js is needed") for w in result["warnings"])}


# Running a plan (as a job) ----------------------------------------------------------------------------------------

def _say(text: str) -> None:
    try:
        print(text, flush=True)
    except UnicodeEncodeError:  # a console in an old code page (Windows): ─ and ✓ become ?
        encoding = getattr(sys.stdout, "encoding", None) or "ascii"
        print(text.encode(encoding, "replace").decode(encoding), flush=True)


def _write_files(result: dict) -> None:
    for item in result["files"]:
        if os.path.exists(item["path"]):
            _say(f"  = {item['rel']} (already there, kept)")
            continue
        os.makedirs(os.path.dirname(item["path"]), exist_ok=True)
        mode = 0o600 if item.get("secret") else 0o644  # the passwords: this user only
        with os.fdopen(os.open(item["path"], os.O_WRONLY | os.O_CREAT | os.O_EXCL, mode), "w", encoding="utf-8", newline="\n") as file:
            file.write(item["content"])
        _say(f"  + {item['rel']}")
    for app in result["spec"]["apps"]:
        if APPS[app["type"]]["runs"] == "container":
            os.makedirs(app["path"], exist_ok=True)  # the container mounts it; the installer fills it


def set_env_key(path: str, key: str, value: str) -> bool:
    text = detect.read_text(path) if os.path.exists(path) else ""
    if re.search(rf"(?m)^\s*{re.escape(key)}\s*=", text):
        return False
    with open(path, "a", encoding="utf-8", newline="\n") as file:
        file.write(("" if not text or text.endswith("\n") else "\n") + f"{key}={value}\n")
    return True


def set_app_id(path: str, app_id: str) -> bool:
    data = detect.read_json(path)
    expo = data.get("expo") if isinstance(data.get("expo"), dict) else None
    if expo is None:
        return False
    changed = False
    if not (expo.get("android") or {}).get("package"):
        expo.setdefault("android", {})["package"] = app_id
        changed = True
    if not (expo.get("ios") or {}).get("bundleIdentifier"):
        expo.setdefault("ios", {})["bundleIdentifier"] = app_id
        changed = True
    if changed:
        with open(path, "w", encoding="utf-8", newline="\n") as file:
            json.dump(data, file, indent=2)
            file.write("\n")
    return changed


def run(result: dict) -> int:
    total = len(result["steps"]) + 1
    _say(f"── 1/{total} Files")
    _write_files(result)
    for number, step in enumerate(result["steps"], start=2):
        _say(f"\n── {number}/{total} {step['title']}")
        if step.get("if_empty") and _has_files(step["if_empty"]):
            _say("  skipped: the folder already has files (made by an earlier run?)")
            continue
        if "env_key" in step:
            done = set_env_key(step["env_key"]["path"], step["env_key"]["key"], step["env_key"]["value"])
            _say("  added" if done else "  already set, kept")
            continue
        if "app_id" in step:
            done = set_app_id(step["app_id"]["path"], step["app_id"]["value"])
            _say("  set" if done else "  already set (or no app.json), kept")
            continue
        if "compose" in step:
            argv, cwd = compose.compose_argv(*step["compose"]), result["infra_dir"]
        else:
            argv, cwd = step["argv"], step["cwd"]
        _say("$ " + " ".join(argv))
        try:
            code = subprocess.call(argv, cwd=cwd, stdin=subprocess.DEVNULL, creationflags=plat.NO_WINDOW)
        except OSError as error:
            _say(f"✗ could not start {argv[0]}: {error}")
            return 1
        if code != 0:
            _say(f"\n✗ This step failed (exit code {code}). The files written so far are kept: fix what the lines above "
                 "say, then press Create again; finished steps are skipped or harmless to repeat.")
            return code
    _say("\n✓ Done.")
    if result["phone"]["target"] == "android":
        _say("Next: Phone & emulator → Connect phone (or start an emulator there). The app reaches the API as localhost.")
    elif result["phone"]["target"] == "ios":
        _say("Next: Phone & emulator → boot a Simulator, then run the app there.")
    return 0


def main(argv: list[str]) -> int:
    if len(argv) != 2 or argv[0] != "run":
        print("usage: python -m ervin_dev_tools.core.blueprint run <plan.json>", file=sys.stderr)
        return 2
    if hasattr(sys.stdout, "reconfigure"):
        sys.stdout.reconfigure(encoding="utf-8", errors="replace")  # the log is UTF-8, also on Windows
    with open(argv[1], encoding="utf-8") as file:
        result = json.load(file)  # exactly what the page previewed, passwords included
    plat.prepare_environment()
    try:
        return run(result)
    finally:
        try:
            os.remove(argv[1])  # it holds the new passwords; they are in infra/.env now
        except OSError:
            pass


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
