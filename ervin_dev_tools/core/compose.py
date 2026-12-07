"""Docker Compose without Docker Desktop: any engine that speaks the Docker CLI works.

- Linux: Docker Engine (docker-ce) or Podman.
- macOS: Colima, OrbStack, Rancher Desktop or Podman (Colima is the free, light one: `brew install colima docker docker-compose`).
- Windows: Docker Engine inside WSL 2 (called as `wsl docker …`, no Docker Desktop), Rancher Desktop or Podman.

The panel asks `docker compose config` for the resolved stack (with the project's .env), so ports, images and the
database settings come from the same place Compose itself reads them.
"""

from __future__ import annotations

import json
import os
import threading
import time

from . import plat

DB_IMAGES = (
    ("postgres", ("postgres", "postgis", "timescale", "pgvector", "supabase/postgres", "bitnami/postgresql")),
    ("mysql", ("mysql", "mariadb", "percona", "bitnami/mysql", "bitnami/mariadb")),
    ("redis", ("redis", "valkey", "keydb", "dragonfly")),
    ("mongo", ("mongo",)),
    ("sqlserver", ("mssql",)),
)
DB_PORTS = {5432, 3306, 6379, 27017, 1433, 5433, 3307}
_engine: dict | None = None
_engine_lock = threading.Lock()
_config_cache: dict[str, tuple[float, dict | None, str]] = {}


def engine(refresh: bool = False) -> dict:
    """Which container engine answers, and how to call it: {"argv": [...], "name": ..., "ok": bool, "detail": ...}."""
    global _engine
    with _engine_lock:
        if _engine is not None and not refresh:
            return _engine
        candidates = []
        if plat.which("docker"):
            candidates.append((["docker"], "Docker"))
        if plat.which("podman"):
            candidates.append((["podman"], "Podman"))
        if plat.WINDOWS and plat.which("wsl"):
            candidates.append((["wsl", "-e", "docker"], "Docker in WSL"))
        found = {"argv": None, "name": None, "ok": False, "compose": False, "compose_argv": None,
                 "detail": "No container engine found. " + install_hint()}
        for argv, name in candidates:
            version = plat.run(argv + ["version", "--format", "{{.Server.Version}}"], timeout=8)
            if version.ok and version.out.strip():
                compose_argv, compose_version = find_compose(argv)
                found = {"argv": argv, "name": name, "ok": True, "compose": bool(compose_argv), "compose_argv": compose_argv,
                         "server": version.out.strip(),
                         "detail": f"{name} {version.out.strip()}" + (f", Compose {compose_version}" if compose_argv else
                                                                      ", no Compose: " + compose_hint())}
                break
            if found["argv"] is None:
                text = version.text.lower()
                hint = ("the engine is not running" if "daemon" in text or "connect" in text or "socket" in text else version.text[:200])
                if "permission denied" in text:
                    hint = "permission denied: add yourself to the docker group (sudo usermod -aG docker $USER) and sign in again"
                found = {"argv": argv, "name": name, "ok": False, "compose": False, "detail": f"{name}: {hint}"}
        _engine = found
        return found


def find_compose(engine_argv: list[str]) -> tuple[list[str] | None, str]:
    """How to call Compose: the `compose` plugin of the engine's CLI, or the standalone `docker-compose` (v2), which
    is what Homebrew installs: on Apple silicon the docker CLI doesn't find it as a plugin unless the user edits
    ~/.docker/config.json. Podman: its own `podman compose`, or podman-compose."""
    plugin = plat.run(engine_argv + ["compose", "version", "--short"], timeout=8)
    if plugin.ok and plugin.out.strip():
        return engine_argv + ["compose"], plugin.out.strip()
    if engine_argv[:1] == ["wsl"]:
        standalone = engine_argv[:-1] + ["docker-compose"]
    else:
        names = ["podman-compose"] if engine_argv[0].endswith("podman") else ["docker-compose"]
        found = next((plat.which(name) for name in names if plat.which(name)), None)
        standalone = [found] if found else None
    if standalone:
        result = plat.run(standalone + ["version", "--short"], timeout=8)
        text = result.out.strip().lstrip("v")
        # Compose v1 (the old Python one) has no `ps --format json` or `config --format json`: not used.
        if result.ok and text and not text.startswith("1."):
            return standalone, text
    return None, ""


def compose_hint() -> str:
    if plat.MAC:
        return "brew install docker-compose (Ervin Dev Tools finds it without any Docker config change)."
    if plat.WINDOWS:
        return "inside WSL: sudo apt install docker-compose-v2."
    return "sudo apt install docker-compose-v2 (or the docker-compose-plugin package from docker.com)."


def install_hint() -> str:
    if plat.MAC:
        return "Free and light: brew install colima docker docker-compose, then colima start (no Docker Desktop needed)."
    if plat.WINDOWS:
        return "Without Docker Desktop: install Docker Engine inside WSL 2 (Ubuntu: sudo apt install docker.io docker-compose-v2), or Rancher Desktop."
    return "Install Docker Engine (sudo apt install docker.io docker-compose-v2, or docker-ce from docker.com) and add yourself to the docker group."


def cli() -> list[str]:
    return list(engine()["argv"] or ["docker"])


def compose_argv(*args: str) -> list[str]:
    return list(engine().get("compose_argv") or cli() + ["compose"]) + list(args)


def run(compose_dir: str, *args: str, timeout: int = 20, input_text: str | None = None) -> plat.Result:
    return plat.run(compose_argv(*args), cwd=compose_dir, timeout=timeout, input_text=input_text)


def _stamp(compose_dir: str) -> float:
    names = ["compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml", "docker-compose.override.yml",
             "docker-compose.override.yaml", "compose.override.yml", "compose.override.yaml", ".env"]
    stamp = 0.0
    for name in names:
        try:
            stamp = max(stamp, os.path.getmtime(os.path.join(compose_dir, name)))
        except OSError:
            pass
    return stamp


def config(compose_dir: str) -> tuple[dict | None, str]:
    """The resolved Compose file (services of every profile included) and an error text. Cached until a compose file
    or .env changes."""
    stamp = _stamp(compose_dir)
    cached = _config_cache.get(compose_dir)
    if cached and cached[0] == stamp:
        return cached[1], cached[2]
    result = run(compose_dir, "--profile", "*", "config", "--format", "json", timeout=25)
    if not result.ok:
        # Older Compose has no "*" profile.
        result = run(compose_dir, "config", "--format", "json", timeout=25)
    data, error = None, ""
    if result.ok:
        try:
            data = json.loads(result.out)
        except ValueError as exc:
            error = f"Compose config is not JSON: {exc}"
    else:
        error = result.text[:600] or "docker compose config failed"
    _config_cache[compose_dir] = (stamp, data, error)
    return data, error


def kind_of(image: str) -> str | None:
    image = (image or "").lower().split("@")[0]
    name = image.rsplit(":", 1)[0] if ":" in image.rsplit("/", 1)[-1] else image
    for kind, needles in DB_IMAGES:
        if any(needle in name for needle in needles):
            return kind
    if "mailpit" in name or "mailhog" in name or "mailcatcher" in name:
        return "mail"
    return None


def services(data: dict | None) -> list[dict]:
    """Every service with its image, published ports, profiles and what kind it is (a database, a mail catcher…)."""
    found = []
    for name, service in sorted(((data or {}).get("services") or {}).items()):
        ports = []
        for port in service.get("ports") or []:
            if isinstance(port, dict) and port.get("published"):
                ports.append({"host_ip": port.get("host_ip") or "", "published": int(str(port["published"]).split("-")[0]),
                              "target": port.get("target"), "protocol": port.get("protocol", "tcp")})
        environment = service.get("environment") or {}
        if isinstance(environment, list):
            environment = dict(item.split("=", 1) if "=" in item else (item, "") for item in environment)
        found.append({"name": name, "image": service.get("image") or ("(built here)" if service.get("build") else ""),
                      "build": bool(service.get("build")), "ports": ports, "profiles": service.get("profiles") or [],
                      "kind": kind_of(service.get("image", "")), "environment": environment,
                      "container_name": service.get("container_name")})
    return found


def public_services(items: list[dict]) -> list[dict]:
    """Services without their environment: passwords stay in the panel's server."""
    return [{k: v for k, v in item.items() if k != "environment"} for item in items]


def ps(compose_dir: str) -> tuple[dict | None, str]:
    """{service: {"state", "health", "status", "id"}}; None when the engine doesn't answer."""
    result = run(compose_dir, "ps", "--all", "--format", "json", timeout=15)
    if not result.ok:
        return None, result.text[:400]
    text = result.out.strip()
    try:
        rows = json.loads(text) if text.startswith("[") else [json.loads(line) for line in text.splitlines() if line.strip()]
    except ValueError:
        rows = []
    states = {}
    for row in rows:
        service = row.get("Service") or row.get("Name", "")
        states[service] = {"state": (row.get("State") or "").lower(), "health": (row.get("Health") or "").lower(),
                           "status": row.get("Status", ""), "id": row.get("ID", ""), "name": row.get("Name", "")}
    return states, ""


_stats_cache: dict[str, tuple[float, dict]] = {}


def stats(project_name: str, max_age: float = 8.0) -> dict:
    """CPU and memory per service of a running Compose project. `docker stats` takes about two seconds, so the
    answer is kept for a few seconds."""
    cached = _stats_cache.get(project_name)
    if cached and time.time() - cached[0] < max_age:
        return cached[1]
    listing = plat.run(cli() + ["ps", "--filter", f"label=com.docker.compose.project={project_name}",
                                "--format", "{{.ID}} {{.Label \"com.docker.compose.service\"}}"], timeout=8)
    ids = dict(line.split(" ", 1) for line in listing.out.splitlines() if " " in line)
    found = {}
    if ids:
        result = plat.run(cli() + ["stats", "--no-stream", "--format", "{{.ID}}\t{{.CPUPerc}}\t{{.MemUsage}}"] + list(ids), timeout=15)
        for line in result.out.splitlines():
            parts = line.split("\t")
            if len(parts) == 3:
                service = next((s for i, s in ids.items() if i.startswith(parts[0][:12]) or parts[0].startswith(i[:12])), None)
                if service:
                    found[service] = {"cpu": parts[1], "memory": parts[2].split("/")[0].strip()}
    _stats_cache[project_name] = (time.time(), found)
    return found


def published_ports(compose_dirs: list[str], include_databases: bool = False) -> list[dict]:
    """Ports the stacks publish on the laptop, for the phone's tunnels and the links."""
    ports = []
    for compose_dir in compose_dirs:
        data, _ = config(compose_dir)
        for service in services(data):
            if service["profiles"]:
                continue
            for port in service["ports"]:
                if port["protocol"] != "tcp" or (not include_databases and (service["kind"] in ("postgres", "mysql", "redis", "mongo", "sqlserver") or port["published"] in DB_PORTS)):
                    continue
                ports.append({"port": port["published"], "service": service["name"], "kind": service["kind"], "dir": compose_dir})
    return ports
