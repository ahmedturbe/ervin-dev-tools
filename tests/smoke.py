"""Smoke test: starts the real server the way a launcher does, adds a small sample project and opens every page's
API and the page's own files. Nothing may answer 500 or hang. It needs no Docker, phone or browser; missing tools
must show as messages, not crashes. CI runs it on Linux, macOS and Windows.

    python tests/smoke.py

Settings, logs and the sample project live in a temporary folder, so the user's own settings are never touched.
"""

from __future__ import annotations

import json
import os
import sqlite3
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
ENTRY = os.path.join(ROOT, "ervin-dev-tools.py")
PORT = 47990


def sample_project(folder: str) -> str:
    project = os.path.join(folder, "shop")
    os.makedirs(os.path.join(project, "infra"))
    os.makedirs(os.path.join(project, "api", "database"))
    os.makedirs(os.path.join(project, "app"))
    with open(os.path.join(project, "infra", "compose.yaml"), "w", encoding="utf-8") as file:
        file.write("name: shop\nservices:\n  db:\n    image: postgres:17\n    ports: ['127.0.0.1:55432:5432']\n"
                   "    environment: {POSTGRES_PASSWORD: secret}\n")
    with open(os.path.join(project, "api", "composer.json"), "w", encoding="utf-8") as file:
        json.dump({"name": "shop/api", "scripts": {"test": "phpunit"}}, file)
    with open(os.path.join(project, "api", ".env"), "w", encoding="utf-8") as file:
        file.write("DB_CONNECTION=sqlite\nDB_DATABASE=database/app.sqlite\n")
    connection = sqlite3.connect(os.path.join(project, "api", "database", "app.sqlite"))
    connection.execute("create table users (id integer primary key, name text)")
    connection.execute("insert into users (name) values ('Ana')")
    connection.commit()
    connection.close()
    with open(os.path.join(project, "app", "package.json"), "w", encoding="utf-8") as file:
        json.dump({"name": "shop-app", "scripts": {"start": "expo start"}, "dependencies": {"expo": "54", "react-native": "0.81"}}, file)
    with open(os.path.join(project, "app", "app.json"), "w", encoding="utf-8") as file:
        json.dump({"expo": {"name": "Shop", "android": {"package": "com.example.shop"}}}, file)
    return project


class Client:
    def __init__(self, port: int, token: str):
        self.base, self.token = f"http://127.0.0.1:{port}", token

    def call(self, method: str, path: str, body: dict | None = None, timeout: int = 60) -> tuple[int, object, str]:
        data = json.dumps(body).encode() if body is not None else None
        headers = {"X-EDT-Token": self.token}
        if data is not None:
            headers["Content-Type"] = "application/json"
        request = urllib.request.Request(self.base + path, data=data, method=method, headers=headers)
        try:
            with urllib.request.urlopen(request, timeout=timeout) as response:
                raw, status, kind = response.read(), response.status, response.headers.get("Content-Type", "")
        except urllib.error.HTTPError as error:
            raw, status, kind = error.read(), error.code, error.headers.get("Content-Type", "")
        if kind.startswith("application/json"):
            return status, json.loads(raw or b"null"), kind
        return status, raw, kind


def main() -> int:
    temp = tempfile.mkdtemp(prefix="edt-smoke-")
    env = dict(os.environ)
    for name in ("XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "APPDATA", "LOCALAPPDATA"):
        env[name] = os.path.join(temp, name.lower())
    project_path = sample_project(temp)

    # EDT_BINARY: the Go build of the app (the same checks, the same answers).
    command = [os.environ["EDT_BINARY"]] if os.environ.get("EDT_BINARY") else [sys.executable, ENTRY]
    server = subprocess.Popen(command + ["--server", "--port", str(PORT)], env=env, cwd=temp,
                              stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, encoding="utf-8", errors="replace")
    failures: list[str] = []
    try:
        line = server.stdout.readline().strip()
        print("server:", line.split("?")[0])
        if "http://127.0.0.1:" not in line or "?t=" not in line:
            print(line + server.stdout.read())
            return 1
        port = int(line.split("http://127.0.0.1:")[1].split("/")[0])
        client = Client(port, line.split("?t=")[1])

        def check(method: str, path: str, body: dict | None = None, want_json: bool = True):
            started = time.time()
            status, data, kind = client.call(method, path, body)
            took = time.time() - started
            note = data.get("error", "") if isinstance(data, dict) else ""
            print(f"{status} {took:5.1f}s {method} {path}" + (f"  ({note[:90]})" if note else ""))
            if status >= 500 or (want_json and not kind.startswith("application/json")):
                failures.append(f"{method} {path} -> {status} {note or data!r:.300}")
            return data

        # The page itself, as the browser loads it.
        for path, kind in (("/index.html", "text/html"), ("/app.js", "application/javascript"), ("/app.css", "text/css"),
                           ("/icon.svg", "image/svg+xml"), ("application/javascript")):
            status, _data, got = client.call("GET", path)
            print(f"{status}        GET {path} [{got}]")
            if status != 200 or not got.startswith(kind):
                failures.append(f"GET {path} -> {status} {got}")
        status, _data, _kind = Client(port, "wrong-key").call("GET", "/api/ping")
        if status != 401:
            failures.append(f"a wrong key got {status}, not 401")

        check("GET", "/api/ping")
        check("GET", "/api/workspaces")
        added = check("POST", "/api/workspaces/add", {"path": project_path})
        project = (added or {}).get("project", {}).get("id") if isinstance(added, dict) else None
        if not project:
            failures.append("adding the sample project gave no id")
            return 1
        query = f"project={project}"
        for path in ("/api/system", "/api/settings", "/api/tools", "/api/fs/list", f"/api/project?{query}",
                     f"/api/overview?{query}", f"/api/containers?{query}", f"/api/db/sources?{query}", f"/api/tasks?{query}",
                     f"/api/git?{query}", f"/api/ports?{query}", f"/api/mobile?{query}", f"/api/mobile/tools?{query}",
                     f"/api/jobs?{query}", f"/api/docker/engine?{query}", f"/api/docker/containers?{query}",
                     f"/api/docker/images?{query}", f"/api/docker/volumes?{query}", f"/api/docker/networks?{query}",
                     f"/api/docker/backups?{query}"):
            check("GET", path)

        # Project setup: the page's suggestion previews cleanly, and a preview writes nothing.
        wizard = check("GET", f"/api/wizard?{query}")
        if isinstance(wizard, dict) and wizard.get("suggestion"):
            def files():
                return sorted(os.path.relpath(os.path.join(d, f), project_path) for d, _, names in os.walk(project_path) for f in names)
            before = files()
            preview = check("POST", "/api/wizard/preview", {"project": project, "spec": wizard["suggestion"]})
            if not isinstance(preview, dict) or not preview.get("files"):
                failures.append(f"the setup preview listed no files: {preview}")
            if files() != before:
                failures.append("the setup preview wrote files")
        else:
            failures.append("the setup page gave no suggestion")

        sources = check("GET", f"/api/db/sources?{query}")
        sqlite_source = next((s for s in (sources or {}).get("sources", []) if s.get("engine") == "sqlite"), None) \
            if isinstance(sources, dict) else None
        if not sqlite_source:
            failures.append("the sample SQLite database was not found")
        else:
            source = f"{query}&source={sqlite_source['id']}"
            tables = check("GET", f"/api/db/tables?{source}&database=main")
            names = [t.get("name") for t in (tables or {}).get("tables", [])] if isinstance(tables, dict) else []
            if "users" not in names:
                failures.append(f"table users not listed: {names}")
            rows = check("GET", f"/api/db/rows?{source}&database=main&table=users")
            if "Ana" not in json.dumps(rows):
                failures.append("the row in users was not read")
            status, refused, _kind = client.call("POST", "/api/db/query", {"project": project, "source": sqlite_source["id"],
                                                                         "database": "main", "sql": "delete from users"})
            print(f"{status}        POST /api/db/query (a DELETE must be refused)")
            if status == 200 and "error" not in json.dumps(refused).lower():
                failures.append("a DELETE in the SQL box was not refused")
        check("POST", "/api/quit", {})
        server.wait(timeout=20)
    except Exception as error:  # noqa: BLE001 - the report must still be printed
        failures.append(f"{type(error).__name__}: {error}")
    finally:
        if server.poll() is None:
            server.kill()
        rest = server.stdout.read() if server.stdout else ""
        if rest.strip():
            print("server output:\n" + rest[-4000:])
    if failures:
        print("\nFAILED:\n- " + "\n- ".join(failures))
        return 1
    print("\nsmoke test passed")
    return 0


if __name__ == "__main__":
    sys.exit(main())
