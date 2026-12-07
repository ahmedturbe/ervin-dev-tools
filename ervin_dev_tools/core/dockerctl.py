"""Docker for the whole computer: the engine itself, every container, image, volume and network.

Everything goes through the engine's own CLI (`compose.cli()`: docker, podman or `wsl -e docker`). Docker prints one
JSON object per line for `--format '{{json .}}'`; Podman prints one JSON array for `--format json`, with other key
spellings (Id / ID, name / Name), lists where Docker prints "a,b" and numbers where Docker prints "1.2GB". Both are
read here, so the page sees one shape.

Safety: nothing here removes a volume, an image or a network that a container (running or stopped) still uses, a
running container, or a default network. No command gets -f or -v. The page never receives the values of environment
variables whose name looks secret.
"""

from __future__ import annotations

import datetime
import json
import os
import re
import threading
import time

from . import compose, plat

PROJECT_LABEL = "com.docker.compose.project"
SERVICE_LABEL = "com.docker.compose.service"
WORKDIR_LABEL = "com.docker.compose.project.working_dir"
ANONYMOUS_LABEL = "com.docker.volume.anonymous"
OTHER = "Other containers"
# Made by the engine itself; removing them breaks it.
DEFAULT_NETWORKS = ("bridge", "host", "none", "podman", "ingress", "docker_gwbridge")
SECRET_WORDS = ("PASS", "SECRET", "TOKEN", "KEY", "PWD")
HIDDEN = "•••••• (hidden)"
# Container, volume and network names and IDs; never starting with "-", so a name can't pass as an option.
NAME = re.compile(r"^[A-Za-z0-9][A-Za-z0-9_.-]{0,254}$")
IMAGE_REF = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._/:@+-]{0,254}$")
BACKUP_IMAGE = "alpine"
# Podman can't ask which registry a short name means without a terminal, so it gets the full one.
BACKUP_IMAGE_PODMAN = "docker.io/library/alpine"
BACKUP_SUFFIXES = (".tar.gz", ".tgz")
ACTIVE_STATES = ("running", "restarting", "paused", "removing")
COLIMA_DEFAULTS = {"cpu": 2, "memory": 4, "disk": 60}


class DockerError(Exception):
    """What the engine or a safety check refused, in words for the page."""


# Cache ------------------------------------------------------------------------------------------------------------

_cache: dict[str, tuple[float, object]] = {}
_cache_lock = threading.Lock()


def cached(key: str, max_age: float, compute):
    with _cache_lock:
        hit = _cache.get(key)
    if hit and time.time() - hit[0] < max_age:
        return hit[1]
    value = compute()
    with _cache_lock:
        _cache[key] = (time.time(), value)
    return value


def forget(*keys: str) -> None:
    """Drop cached answers (all of them when no key is given), after an action changed something."""
    with _cache_lock:
        if not keys:
            _cache.clear()
        for key in keys:
            _cache.pop(key, None)


# Calling the engine -----------------------------------------------------------------------------------------------

def cli() -> list[str]:
    return compose.cli()


def is_podman() -> bool:
    return os.path.basename(cli()[0]).lower().startswith("podman")


def in_wsl() -> bool:
    return cli()[:1] == ["wsl"]


def json_format() -> list[str]:
    return ["--format", "json"] if is_podman() else ["--format", "{{json .}}"]


def _run(*args: str, timeout: int = 20) -> plat.Result:
    return plat.run(cli() + list(args), timeout=timeout)


def _error(result: plat.Result, what: str) -> str:
    text = result.text.strip()
    if result.code == 127:
        return f"{what} failed: the engine's command could not start ({text[:200]})."
    return (text[:600] if text else f"{what} failed (exit code {result.code}).")


# Parsing ----------------------------------------------------------------------------------------------------------

def json_rows(text: str) -> list[dict]:
    """Docker's JSON lines, Podman's JSON array, or a single object (system df -v): always a list of dicts."""
    text = (text or "").strip()
    if not text:
        return []
    if text.startswith("["):
        try:
            data = json.loads(text)
        except ValueError:
            data = None
        if isinstance(data, list):
            return [row for row in data if isinstance(row, dict)]
    rows = []
    for line in text.splitlines():
        line = line.strip()
        if not line:
            continue
        try:
            value = json.loads(line)
        except ValueError:
            continue
        if isinstance(value, dict):
            rows.append(value)
        elif isinstance(value, list):
            rows.extend(row for row in value if isinstance(row, dict))
    return rows


def field(row: dict, *names: str, default=None):
    """The first of `names` the row has, in any letter case (Docker's ID is Podman's Id, Name is name)."""
    for name in names:
        if row.get(name) is not None:
            return row[name]
    lower = {str(key).lower(): value for key, value in row.items()}
    for name in names:
        value = lower.get(name.lower())
        if value is not None:
            return value
    return default


def as_list(value) -> list[str]:
    """Docker's "a,b" or Podman's ["a", "b"]."""
    if value is None or value == "":
        return []
    if isinstance(value, dict):
        return [str(key) for key in value]
    if isinstance(value, (list, tuple)):
        return [str(item) for item in value if item not in (None, "")]
    return [part.strip() for part in str(value).split(",") if part.strip()]


def labels(value) -> dict[str, str]:
    """Docker's "a=1,b=2" (a value may hold a comma: the piece without "=" belongs to it) or Podman's dict."""
    if isinstance(value, dict):
        return {str(key): "" if item is None else str(item) for key, item in value.items()}
    found: dict[str, str] = {}
    last = None
    for part in str(value or "").split(","):
        if "=" in part:
            key, _, item = part.partition("=")
            last = key.strip()
            found[last] = item
        elif last is not None and part:
            found[last] += "," + part
    return found


def norm_id(value) -> str:
    text = str(value or "").strip()
    return text.split(":", 1)[1] if text.startswith("sha256:") else text


UNITS = {"b": 1, "kb": 10 ** 3, "mb": 10 ** 6, "gb": 10 ** 9, "tb": 10 ** 12, "pb": 10 ** 15,
         "kib": 2 ** 10, "mib": 2 ** 20, "gib": 2 ** 30, "tib": 2 ** 40}


def parse_size(value) -> int | None:
    """Bytes from Podman's number or Docker's "1.19GB" / "25.9kB" / "4.1kB (virtual 49.2kB)"; None for "N/A"."""
    if isinstance(value, bool) or value is None:
        return None
    if isinstance(value, (int, float)):
        return int(value)
    match = re.match(r"^\s*(\d+(?:\.\d+)?)\s*([A-Za-z]*)", str(value))
    if not match:
        return None
    unit = (match.group(2) or "B").lower()
    if unit not in UNITS:
        return None
    return int(float(match.group(1)) * UNITS[unit])


def human_size(size) -> str:
    """Bytes the way Docker writes them (1000 based, three digits): 1.19GB, 939MB, 25.9kB."""
    if size is None:
        return ""
    value, units = float(size), ("B", "kB", "MB", "GB", "TB", "PB")
    index = 0
    while value >= 999.5 and index < len(units) - 1:
        value /= 1000
        index += 1
    return f"{value:.3g}{units[index]}"


def size_text(value) -> str:
    """What to show for a size: Docker's own text when it gave one, else the bytes written like Docker does."""
    if isinstance(value, str) and value.strip() and value.strip().upper() != "N/A":
        # Docker prints -1B for a volume it could not measure (one being made or removed).
        return "" if value.strip().startswith("-") else value.split("(")[0].strip()
    return human_size(parse_size(value))


STAMP = re.compile(r"(\d{4}-\d\d-\d\d)[T ](\d\d:\d\d:\d\d)(?:\.\d+)?\s*(Z|[+-]\d\d:?\d\d)?")


def parse_time(value) -> float | None:
    """Seconds since 1970 from "2026-11-28 21:04:21 +0100 CET", "2026-11-28T20:04:21.61Z" or Podman's number."""
    if isinstance(value, bool) or value is None:
        return None
    if isinstance(value, (int, float)):
        return float(value) if value > 0 else None
    text = str(value).strip()
    if text.isdigit():
        return float(text) or None
    match = STAMP.search(text)
    if not match:
        return None
    zone = (match.group(3) or "Z").replace(":", "")
    zone = "+0000" if zone == "Z" else zone
    try:
        return datetime.datetime.strptime(f"{match.group(1)} {match.group(2)} {zone}", "%Y-%m-%d %H:%M:%S %z").timestamp()
    except ValueError:
        return None


def first_time(row: dict, *names: str) -> float | None:
    for name in names:
        found = parse_time(field(row, name))
        if found:
            return found
    return None


PORT = re.compile(r"^(?:(?P<ip>\[[^\]]*\]|[^\[\]]*?):(?P<host>\d+)(?:-\d+)?->)?(?P<target>\d+)(?:-\d+)?/(?P<proto>[a-z]+)$")


def parse_ports(value) -> list[dict]:
    """Docker's "0.0.0.0:8080->80/tcp, [::]:8080->80/tcp, 5432/tcp" or Podman's list of dicts. The same port on IPv4
    and IPv6 shows once."""
    found, seen = [], set()

    def add(ip, host, target, protocol):
        try:
            published = int(host) if host not in (None, "", 0, "0") else None
            target = int(target)
        except (TypeError, ValueError):
            return
        key = (published, target, protocol)
        if key not in seen:
            seen.add(key)
            found.append({"host_ip": (ip or "").strip("[]"), "published": published, "target": target, "protocol": protocol})

    if isinstance(value, list):
        for port in value:
            if isinstance(port, dict):
                add(field(port, "host_ip", "IP", default=""), field(port, "host_port", "PublicPort", "HostPort"),
                    field(port, "container_port", "PrivatePort", "ContainerPort"), str(field(port, "protocol", "Type", default="tcp")).lower())
    else:
        for part in str(value or "").split(","):
            match = PORT.match(part.strip())
            if match:
                add(match.group("ip"), match.group("host"), match.group("target"), match.group("proto"))
    found.sort(key=lambda p: (p["published"] is None, p["published"] or 0, p["target"]))
    return found


HEALTH = re.compile(r"\((healthy|unhealthy|health: starting)\)")


def container_row(row: dict) -> dict:
    """One line of `ps -a` (Docker or Podman) in the page's shape."""
    names = as_list(field(row, "Names", "Name"))
    cid = norm_id(field(row, "ID", "Id", default=""))
    name = names[0].lstrip("/") if names else cid[:12]
    state = str(field(row, "State", default="") or "").lower()
    status = str(field(row, "Status", default="") or "")
    health = str(field(row, "HealthStatus", "Health", default="") or "").lower()
    if not health or health == "none":
        match = HEALTH.search(status)
        health = match.group(1).replace("health: ", "") if match else ""
    return {"id": cid, "short": cid[:12], "name": name, "image": str(field(row, "Image", default="") or ""),
            "image_id": norm_id(field(row, "ImageID", default="")), "state": state, "status": status or state,
            "health": health, "ports": parse_ports(field(row, "Ports")), "created": first_time(row, "CreatedAt", "Created"),
            "labels": labels(field(row, "Labels")), "networks": as_list(field(row, "Networks")), "volumes": []}


def inspect_details(items: list[dict]) -> dict[str, dict]:
    """From `container inspect` (the same shape on Docker and Podman): per container ID, the volumes it mounts,
    its networks, its image ID and labels."""
    found = {}
    for item in items:
        cid = norm_id(field(item, "Id", "ID", default=""))
        if not cid:
            continue
        config = item.get("Config") or {}
        volumes = [str(m.get("Name")) for m in item.get("Mounts") or []
                   if isinstance(m, dict) and str(m.get("Type", "")).lower() == "volume" and m.get("Name")]
        networks = list(((item.get("NetworkSettings") or {}).get("Networks") or {}).keys())
        state = item.get("State")
        found[cid] = {"name": str(item.get("Name", "")).lstrip("/"), "image_id": norm_id(item.get("Image")),
                      "labels": labels(config.get("Labels")), "volumes": volumes, "networks": networks,
                      "state": str(state.get("Status", "") if isinstance(state, dict) else state or "").lower()}
    return found


def merge_details(rows: list[dict], details: dict[str, dict]) -> list[dict]:
    """ps rows completed with what only inspect knows; the labels become project / service / folder."""
    merged = []
    for row in rows:
        row = dict(row)
        extra = details.get(row["id"])
        if extra:
            row["volumes"] = extra["volumes"]
            row["networks"] = extra["networks"] or row["networks"]
            row["image_id"] = extra["image_id"] or row["image_id"]
            if extra["labels"]:
                row["labels"] = extra["labels"]
        tags = row.pop("labels", {}) or {}
        row["project"] = tags.get(PROJECT_LABEL, "")
        row["service"] = tags.get(SERVICE_LABEL, "")
        row["project_dir"] = tags.get(WORKDIR_LABEL, "")
        merged.append(row)
    merged.sort(key=lambda r: r["name"].lower())
    return merged


def group_by_project(rows: list[dict]) -> list[dict]:
    """Containers per Compose project (by its label), in name order; the rest last, under "Other containers"."""
    groups: dict[str, list[dict]] = {}
    for row in rows:
        groups.setdefault(row.get("project") or "", []).append(row)
    order = sorted((name for name in groups if name), key=str.lower) + ([""] if "" in groups else [])
    return [{"project": name, "title": name or OTHER, "compose": bool(name),
             "dir": next((r.get("project_dir") for r in groups[name] if r.get("project_dir")), ""),
             "running": sum(1 for r in groups[name] if r["state"] == "running"), "containers": groups[name]}
            for name in order]


def split_ref(ref: str) -> tuple[str, str]:
    """"docker.io/library/alpine:3.20" → ("docker.io/library/alpine", "3.20"); a registry port is not a tag."""
    ref = ref.split("@", 1)[0]
    if ":" in ref.rsplit("/", 1)[-1]:
        repository, tag = ref.rsplit(":", 1)
        return repository, tag
    return ref, "latest" if ref and ref != "<none>" else "<none>"


def image_rows(items: list[dict]) -> list[dict]:
    """Docker prints a row per repository:tag; Podman a row per image with its RepoTags. One row per name here."""
    rows = []
    for item in items:
        iid = norm_id(field(item, "ID", "Id", default=""))
        raw_size = field(item, "Size")
        size = parse_size(raw_size)
        created = first_time(item, "CreatedAt", "Created")
        repository = field(item, "Repository")
        if repository is not None:
            names = [(str(repository), str(field(item, "Tag", default="") or "<none>"))]
        else:
            names = [split_ref(tag) for tag in as_list(field(item, "RepoTags")) if tag != "<none>:<none>"]
            names = names or [("<none>", "<none>")]
        for repository, tag in names:
            dangling = repository == "<none>"
            name = "" if dangling else (repository if tag == "<none>" else f"{repository}:{tag}")
            rows.append({"key": f"{iid}|{name}", "id": iid, "short": iid[:12], "repository": repository, "tag": tag,
                         "name": name, "size": size, "size_text": size_text(raw_size), "created": created, "dangling": dangling})
    return rows


def uses_image(container: dict, image: dict) -> bool:
    if container.get("image_id") and image["id"]:
        return container["image_id"] == image["id"]
    return container.get("image") in {image["name"], image["short"], image["id"]} - {""}


def volume_rows(items: list[dict]) -> list[dict]:
    rows = []
    for item in items:
        name = str(field(item, "Name", default="") or "")
        if not name:
            continue
        tags = labels(field(item, "Labels"))
        rows.append({"name": name, "driver": str(field(item, "Driver", default="") or ""),
                     "project": tags.get(PROJECT_LABEL, ""), "anonymous": ANONYMOUS_LABEL in tags,
                     "created": first_time(item, "CreatedAt"), "size": None, "size_text": ""})
    rows.sort(key=lambda r: (r["anonymous"], r["name"].lower()))
    return rows


def volume_sizes(blocks: list[dict]) -> dict[str, tuple[int | None, str]]:
    """Per volume name, its size from `system df -v` (Docker: one object with a Volumes list)."""
    sizes = {}
    for block in blocks:
        for volume in field(block, "Volumes", default=[]) or []:
            if isinstance(volume, dict):
                name = field(volume, "Name", "VolumeName")
                if name:
                    raw = field(volume, "Size")
                    sizes[str(name)] = (parse_size(raw), size_text(raw))
    return sizes


def network_rows(items: list[dict]) -> list[dict]:
    rows = []
    for item in items:
        name = str(field(item, "Name", default="") or "")
        if not name:
            continue
        tags = labels(field(item, "Labels"))
        rows.append({"id": norm_id(field(item, "ID", "Id", default="")), "name": name,
                     "driver": str(field(item, "Driver", default="") or ""), "scope": str(field(item, "Scope", default="local") or "local"),
                     "internal": str(field(item, "Internal", default="false")).lower() == "true",
                     "project": tags.get(PROJECT_LABEL, ""), "default": name in DEFAULT_NETWORKS,
                     "created": first_time(item, "CreatedAt", "Created")})
    rows.sort(key=lambda r: (not r["default"], r["name"].lower()))
    return rows


def disk_rows(items: list[dict]) -> list[dict]:
    """`system df`: Images / Containers / Local Volumes / Build Cache with count, active, size, reclaimable."""
    rows = []
    for item in items:
        kind = str(field(item, "Type", default="") or "")
        if not kind:
            continue
        reclaimable = field(item, "Reclaimable", default="")
        rows.append({"type": kind, "total": str(field(item, "TotalCount", "Total", default="")),
                     "active": str(field(item, "Active", default="")), "size": size_text(field(item, "Size")),
                     "reclaimable": reclaimable if isinstance(reclaimable, str) else human_size(parse_size(reclaimable))})
    return rows


# Secrets ----------------------------------------------------------------------------------------------------------

ASSIGNMENT = re.compile(r"^([A-Za-z_][A-Za-z0-9_.-]*)=(.*)$", re.S)
URL_CREDENTIALS = re.compile(r"([A-Za-z][A-Za-z0-9+.-]*://[^:/@\s]*):([^@/\s]+)@")


def secret_name(name) -> bool:
    upper = str(name).upper()
    return any(word in upper for word in SECRET_WORDS)


def _mask_text(text: str) -> str:
    match = ASSIGNMENT.match(text)
    if match and secret_name(match.group(1)) and match.group(2):
        return f"{match.group(1)}={HIDDEN}"
    if text.startswith("-") and "=" in text:
        flag, _, value = text.partition("=")
        if secret_name(flag) and value:
            return f"{flag}={HIDDEN}"
    return URL_CREDENTIALS.sub(lambda m: f"{m.group(1)}:{HIDDEN}@", text)


def mask(value):
    """A copy of inspect's JSON without secret values: NAME=value items (the environment, Podman's CreateCommand)
    and dict entries whose name contains PASS, SECRET, TOKEN, KEY or PWD, the value after a flag such as
    --requirepass, and the password in a URL (postgres://user:password@host)."""
    if isinstance(value, dict):
        return {key: (HIDDEN if isinstance(item, str) and item and secret_name(key) else mask(item)) for key, item in value.items()}
    if isinstance(value, list):
        masked, hide_next = [], False
        for item in value:
            if hide_next and isinstance(item, str) and not item.startswith("-"):
                masked.append(HIDDEN)
                hide_next = False
                continue
            hide_next = isinstance(item, str) and item.startswith("-") and "=" not in item and secret_name(item)
            masked.append(mask(item))
        return masked
    if isinstance(value, str):
        return _mask_text(value)
    return value


# Paths ------------------------------------------------------------------------------------------------------------

def wsl_path(path: str) -> str:
    """A Windows path as Linux inside WSL sees it: C:\\Users\\x → /mnt/c/Users/x, \\\\wsl$\\Ubuntu\\home\\x → /home/x."""
    text = path.replace("\\", "/")
    match = re.match(r"^//(?:wsl\$|wsl\.localhost)/[^/]+(/.*)?$", text, re.IGNORECASE)
    if match:
        return match.group(1) or "/"
    match = re.match(r"^([A-Za-z]):(/.*)?$", text)
    if match:
        rest = (match.group(2) or "/").rstrip("/") or ""
        return f"/mnt/{match.group(1).lower()}{rest}" if rest else f"/mnt/{match.group(1).lower()}"
    return text


def engine_path(path: str) -> str:
    """A folder of this computer as the engine must be told it in a bind mount."""
    return wsl_path(path) if in_wsl() else path


def backup_image() -> str:
    return BACKUP_IMAGE_PODMAN if is_podman() else BACKUP_IMAGE


def default_backup_folder() -> str:
    return os.path.join(plat.HOME, "ervin-dev-tools-backups")


def backup_folder(folder: str | None) -> str:
    """The folder for backups as an absolute path. On macOS the engine runs in a VM (Colima, Podman) that sees only
    the home folder: a backup written elsewhere would land inside the VM and never reach this computer."""
    path = os.path.abspath(os.path.expanduser(str(folder or "").strip() or default_backup_folder()))
    if plat.MAC and not plat.inside(path, plat.HOME):
        raise DockerError("On macOS the container engine only sees your home folder. Pick a folder inside it.")
    return path


# Engine -----------------------------------------------------------------------------------------------------------

def colima_settings() -> dict:
    """Colima's last CPU / memory (GB) / disk (GB) from its config, else the light defaults."""
    found = dict(COLIMA_DEFAULTS)
    home = os.environ.get("COLIMA_HOME") or os.path.join(plat.HOME, ".colima")
    try:
        with open(os.path.join(home, "default", "colima.yaml"), encoding="utf-8") as file:
            for line in file:
                match = re.match(r"^(cpu|memory|disk):\s*(\d+)\s*$", line)
                if match:
                    found[match.group(1)] = int(match.group(2))
    except OSError:
        pass
    return found


def podman_machines() -> list[dict]:
    result = plat.run(["podman", "machine", "list", "--format", "json"], timeout=15)
    machines = []
    for row in json_rows(result.out) if result.ok else []:
        machines.append({"name": str(field(row, "Name", default="")).rstrip("*"),
                         "running": bool(field(row, "Running", default=False)) or str(field(row, "LastUp", default="")).lower() == "currently running"})
    return machines


def control(engine: dict) -> dict:
    """How the engine starts and stops on this computer: kind is colima, podman-machine, systemd (a terminal with
    sudo), systemd-user (rootless Docker, no password), wsl (a terminal) or "" (nothing the panel can do)."""
    argv = engine.get("argv") or []
    if plat.MAC and plat.which("colima"):
        status = plat.run(["colima", "status"], timeout=15)
        return {"kind": "colima", "running": status.ok, "settings": colima_settings(), "cpus": plat.cpu_count()}
    if not plat.LINUX and plat.which("podman") and (engine.get("name") == "Podman" or not engine.get("ok")):
        machines = podman_machines()
        return {"kind": "podman-machine", "running": any(m["running"] for m in machines), "machines": machines}
    if engine.get("ok"):
        return {"kind": "", "running": True}
    if plat.LINUX and engine.get("name") == "Docker":
        if os.path.exists(os.path.join(plat.HOME, ".config", "systemd", "user", "docker.service")):
            return {"kind": "systemd-user", "running": False, "command": "systemctl --user start docker"}
        return {"kind": "systemd", "running": False, "command": "sudo systemctl start docker"}
    if plat.WINDOWS and argv[:1] == ["wsl"]:
        return {"kind": "wsl", "running": False, "command": "wsl -e sudo service docker start"}
    return {"kind": "", "running": False}


def engine_plan(action: str, kind: str, cpu=None, memory=None, disk=None) -> dict:
    """The command that starts or stops the engine. terminal=True: it asks for a password, so it runs in a terminal
    window where the user types it; the panel never runs sudo itself."""
    def number(value, name, low, high):
        try:
            value = int(value)
        except (TypeError, ValueError):
            raise DockerError(f"{name} must be a whole number.") from None
        if not low <= value <= high:
            raise DockerError(f"{name} must be between {low} and {high}.")
        return value

    if action not in ("start", "stop"):
        raise DockerError(f"Unknown engine action {action}.")
    if kind == "colima":
        if action == "stop":
            return {"argv": ["colima", "stop"], "title": "Stopping Colima", "terminal": False}
        settings = colima_settings()
        cpu = number(cpu if cpu not in (None, "") else settings["cpu"], "CPUs", 1, max(1, plat.cpu_count()))
        memory = number(memory if memory not in (None, "") else settings["memory"], "Memory (GB)", 1, 512)
        disk = number(disk if disk not in (None, "") else settings["disk"], "Disk (GB)", 10, 4000)
        return {"argv": ["colima", "start", "--cpu", str(cpu), "--memory", str(memory), "--disk", str(disk)],
                "title": "Starting Colima", "terminal": False}
    if kind == "podman-machine":
        return {"argv": ["podman", "machine", action], "title": f"{'Starting' if action == 'start' else 'Stopping'} the Podman machine", "terminal": False}
    if action == "start" and kind == "systemd-user":
        return {"argv": ["systemctl", "--user", "start", "docker"], "title": "Starting Docker", "terminal": False}
    if action == "start" and kind == "systemd":
        return {"argv": ["sudo", "systemctl", "start", "docker"], "title": "Start Docker", "terminal": True}
    if action == "start" and kind == "wsl":
        return {"argv": ["wsl", "-e", "sudo", "service", "docker", "start"], "title": "Start Docker in WSL", "terminal": True}
    raise DockerError("The panel can't do that with this engine. " + compose.install_hint())


def disk_summary() -> list[dict]:
    result = _run("system", "df", *json_format(), timeout=30)
    return disk_rows(json_rows(result.out)) if result.ok else []


def engine_status(refresh: bool = False) -> dict:
    """The engine card: which engine, versions, context, disk use and how to start or stop it. Kept for 10 s."""
    def compute():
        engine = compose.engine(refresh=True)
        status = {"name": engine.get("name") or "", "ok": bool(engine.get("ok")), "server": engine.get("server", ""),
                  "detail": engine.get("detail", ""), "compose": "", "context": "", "disk": [], "hint": "",
                  "control": control(engine), "backup_folder": default_backup_folder()}
        if status["ok"]:
            if engine.get("compose_argv"):
                version = plat.run(list(engine["compose_argv"]) + ["version", "--short"], timeout=10)
                status["compose"] = version.out.strip().lstrip("v") if version.ok else ""
            if not is_podman():
                context = _run("context", "show", timeout=8)
                status["context"] = context.out.strip() if context.ok else ""
            status["disk"] = disk_summary()
        else:
            status["hint"] = compose.install_hint()
        return status

    if refresh:
        forget("engine")
    return cached("engine", 10.0, compute)


def rootless() -> bool:
    """Rootless Docker: root in a container is the user on the computer, so files it writes are the user's already."""
    def compute():
        result = _run("info", "--format", "{{json .SecurityOptions}}", timeout=15)
        return result.ok and "rootless" in result.out
    return bool(cached("rootless", 300.0, compute))


# Containers -------------------------------------------------------------------------------------------------------

def containers(fresh: bool = False) -> tuple[list[dict], str]:
    """Every container, running or stopped, with its volumes and networks. (rows, error text)."""
    def compute():
        result = _run("ps", "-a", "--no-trunc", *json_format(), timeout=20)
        if not result.ok:
            return [], _error(result, "Listing the containers")
        rows = [row for row in (container_row(item) for item in json_rows(result.out)) if row["id"]]
        details = {}
        if rows:
            # A container removed between the two calls makes inspect exit 1; the others are still printed.
            details = inspect_details(json_rows(_run("container", "inspect", *[r["id"] for r in rows], timeout=30).out))
        return merge_details(rows, details), ""

    if fresh:
        forget("containers")
    return cached("containers", 2.0, compute)


def _users(fresh: bool = True) -> list[dict]:
    """Every container for a safety check: an error means nothing can be removed now."""
    rows, error = containers(fresh=fresh)
    if error:
        raise DockerError("Could not check which containers use it, so nothing was removed. " + error)
    return rows


def find_container(ident: str) -> dict:
    ident = str(ident or "").strip()
    if not NAME.match(ident):
        raise DockerError("That is not a container name or ID.")
    for row in _users():
        if ident in (row["id"], row["name"]) or (len(ident) >= 12 and row["id"].startswith(ident)):
            return row
    raise DockerError("That container is not there any more (removed meanwhile?).")


CONTAINER_ACTIONS = {"start": ("Started", 60), "stop": ("Stopped", 120), "restart": ("Restarted", 150)}


def container_action(ident: str, action: str) -> str:
    if action not in CONTAINER_ACTIONS:
        raise DockerError(f"Unknown action {action}.")
    row = find_container(ident)
    verb, timeout = CONTAINER_ACTIONS[action]
    result = _run(action, row["id"], timeout=timeout)
    forget()
    if not result.ok:
        raise DockerError(_error(result, f"{action.capitalize()} {row['name']}"))
    return f"{verb} {row['name']}."


def remove_container(ident: str) -> str:
    """Only a stopped container, and without -v: its volumes stay."""
    row = find_container(ident)
    if row["state"] in ACTIVE_STATES:
        raise DockerError(f"{row['name']} is {row['state']}. Stop it first: only stopped containers are removed here.")
    result = _run("rm", row["id"], timeout=60)
    forget()
    if not result.ok:
        raise DockerError(_error(result, f"Removing {row['name']}"))
    return f"Removed {row['name']}. Its volumes are kept."


def inspect_container(ident: str) -> dict:
    row = find_container(ident)
    result = _run("container", "inspect", row["id"], timeout=15)
    items = json_rows(result.out)
    if not items:
        raise DockerError(_error(result, f"Inspecting {row['name']}"))
    return {"name": row["name"], "data": mask(items[0])}


def logs_argv(row: dict) -> list[str]:
    return cli() + ["logs", "--follow", "--tail", "300", "--timestamps", row["id"]]


def shell_argv(row: dict) -> list[str]:
    inner = "if command -v bash >/dev/null 2>&1; then exec bash; else exec sh; fi"
    return cli() + ["exec", "-it", row["id"], "sh", "-c", inner]


# Images -----------------------------------------------------------------------------------------------------------

def images(fresh: bool = False) -> tuple[list[dict], str]:
    """Every image (one row per name) with the containers that use it. (rows, error text)."""
    def compute():
        result = _run("images", "--no-trunc", *json_format(), timeout=30)
        if not result.ok:
            return [], _error(result, "Listing the images")
        return image_rows(json_rows(result.out)), ""

    if fresh:
        forget("images")
    rows, error = cached("images", 2.0, compute)
    users, _ = containers(fresh=fresh)
    found = []
    for row in rows:
        used = [c["name"] for c in users if uses_image(c, row)]
        found.append({**row, "used_by": used, "containers": len(used)})
    found.sort(key=lambda r: (r["dangling"], r["repository"].lower(), r["tag"]))
    return found, error


def dangling() -> dict:
    """What `image prune` (dangling only) would remove: images without a name that no container uses."""
    rows, error = images(fresh=True)
    if error:
        raise DockerError(error)
    unused = {r["id"]: r for r in rows if r["dangling"] and not r["used_by"]}
    total = sum(r["size"] or 0 for r in unused.values())
    return {"count": len(unused), "size": total, "size_text": human_size(total)}


def prune_dangling() -> str:
    """`image prune -f`: dangling images only (never -a), the ones no container uses."""
    result = _run("image", "prune", "-f", timeout=600)
    forget()
    if not result.ok:
        raise DockerError(_error(result, "Removing dangling images"))
    lines = [line.strip() for line in result.out.splitlines() if line.strip()]
    # Docker: "deleted: sha256:…" lines and "Total reclaimed space: 1.2GB"; Podman: the removed IDs.
    removed = any(line.lower().startswith("deleted:") or re.match(r"^[0-9a-f]{12,64}$", line) for line in lines)
    reclaimed = next((line.rstrip(".") for line in reversed(lines) if "reclaimed" in line.lower()), "")
    if not removed:
        return "There were no unused dangling images."
    return "Removed the unused dangling images." + (f" {reclaimed}." if reclaimed else "")


def remove_image(image_id: str, name: str = "") -> str:
    """Refused while any container, running or stopped, uses the image. Never -f."""
    image_id = norm_id(image_id)
    if not re.match(r"^[0-9a-fA-F]{12,64}$", image_id):
        raise DockerError("That is not an image ID.")
    rows, error = images(fresh=True)
    if error:
        raise DockerError(error)
    row = next((r for r in rows if r["id"] == image_id and (not name or r["name"] == name)), None)
    if not row:
        raise DockerError("That image is not there any more.")
    used = [c["name"] for c in _users() if uses_image(c, row)]
    if used:
        raise DockerError(f"{row['name'] or row['short']} is used by {', '.join(used)}. Remove those containers first "
                          "(stopped ones count too).")
    target = row["name"] if row["name"] and row["tag"] != "<none>" else row["id"]
    result = _run("rmi", target, timeout=120)
    forget()
    if not result.ok:
        raise DockerError(_error(result, f"Removing {row['name'] or row['short']}"))
    return f"Removed {row['name'] or row['short']}."


def pull_argv(name: str) -> list[str]:
    name = str(name or "").strip()
    if not IMAGE_REF.match(name):
        raise DockerError("Write an image name such as alpine, postgres:17 or ghcr.io/owner/image:tag.")
    return cli() + ["pull", name]


# Volumes ----------------------------------------------------------------------------------------------------------

def volume_names() -> set[str]:
    result = _run("volume", "ls", *json_format(), timeout=20)
    if not result.ok:
        raise DockerError(_error(result, "Listing the volumes"))
    return {row["name"] for row in volume_rows(json_rows(result.out))}


def disk_verbose() -> dict[str, tuple[int | None, str]]:
    """Volume sizes from `system df -v`, which takes a while on a busy engine: kept for 10 s."""
    def compute():
        result = _run("system", "df", "-v", *json_format(), timeout=90)
        return volume_sizes(json_rows(result.out)) if result.ok else {}
    return cached("df-v", 10.0, compute)


def volumes(fresh: bool = False) -> tuple[list[dict], str]:
    """Every volume with its size, Compose project and the containers that use it. (rows, error text)."""
    result = _run("volume", "ls", *json_format(), timeout=20)
    if not result.ok:
        return [], _error(result, "Listing the volumes")
    rows = volume_rows(json_rows(result.out))
    sizes = disk_verbose()
    users, _ = containers(fresh=fresh)
    for row in rows:
        row["size"], row["size_text"] = sizes.get(row["name"], (None, ""))
        row["used_by"] = [c["name"] for c in users if row["name"] in c["volumes"]]
    return rows, ""


def _volume_users(name: str) -> list[str]:
    return [c["name"] for c in _users() if name in c["volumes"]]


def remove_volume(name: str, typed: str) -> str:
    """Only with the name typed by the user, only when no container (running or stopped) uses it. Never -f."""
    name = str(name or "")
    if not NAME.match(name):
        raise DockerError("That is not a volume name.")
    if str(typed or "") != name:
        raise DockerError("Type the volume's name exactly to remove it.")
    if name not in volume_names():
        raise DockerError(f"There is no volume {name} any more.")
    used = _volume_users(name)
    if used:
        raise DockerError(f"{name} is used by {', '.join(used)}. Remove those containers first (stopped ones count too).")
    result = _run("volume", "rm", name, timeout=60)
    forget()
    if not result.ok:
        raise DockerError(_error(result, f"Removing {name}"))
    return f"Removed volume {name}."


def backup_plan(volume: str, folder: str | None) -> dict:
    """A throwaway alpine container with the volume mounted read-only packs it into a .tar.gz in `folder`."""
    if not NAME.match(str(volume or "")):
        raise DockerError("That is not a volume name.")
    if volume not in volume_names():
        raise DockerError(f"There is no volume {volume}.")
    folder = backup_folder(folder)
    try:
        os.makedirs(folder, exist_ok=True)
    except OSError as error:
        raise DockerError(f"Could not make the folder {folder}: {error.strerror or error}") from error
    filename = f"{volume}-{time.strftime('%Y%m%d-%H%M%S')}.tar.gz"
    argv = cli() + ["run", "--rm", "-v", f"{volume}:/from:ro", "-v", f"{engine_path(folder)}:/to", backup_image()]
    owner = backup_owner()
    if owner:
        # Docker Engine on Linux runs the container as root: the file is handed to the user, who can then delete it.
        # Where the folder doesn't allow it (a share, Docker Desktop's VM) the backup still counts.
        argv += ["sh", "-c", 'tar czf "/to/$1" -C /from . && { chown "$2" "/to/$1" 2>/dev/null || true; }', "sh", filename, owner]
    else:
        argv += ["tar", "czf", "/to/" + filename, "-C", "/from", "."]
    return {"argv": argv, "folder": folder, "file": os.path.join(folder, filename)}


def backup_owner() -> str | None:
    if not plat.LINUX or is_podman() or in_wsl() or not hasattr(os, "getuid") or rootless():
        return None
    return f"{os.getuid()}:{os.getgid()}"


def restore_plan(path: str, new_name: str) -> dict:
    """A backup unpacked into a NEW volume: an existing name is refused, so nothing is ever overwritten."""
    new_name = str(new_name or "").strip()
    if not NAME.match(new_name):
        raise DockerError("Give the new volume a name: letters, digits, _ . - (not starting with them).")
    path = os.path.abspath(os.path.expanduser(str(path or "").strip()))
    if not os.path.isfile(path):
        raise DockerError(f"There is no backup file at {path}.")
    if not path.lower().endswith(BACKUP_SUFFIXES):
        raise DockerError("A backup is a .tar.gz file.")
    if new_name in volume_names():
        raise DockerError(f"A volume named {new_name} exists already. Restore into a new name: nothing is overwritten.")
    folder = backup_folder(os.path.dirname(path))
    argv = cli() + ["run", "--rm", "-v", f"{new_name}:/to", "-v", f"{engine_path(folder)}:/from:ro", backup_image(),
                    "tar", "xzf", "/from/" + os.path.basename(path), "-C", "/to"]
    return {"argv": argv, "folder": folder, "volume": new_name}


def backups(folder: str | None) -> dict:
    """The .tar.gz files in the backup folder, newest first."""
    folder = os.path.abspath(os.path.expanduser(str(folder or "").strip() or default_backup_folder()))
    files = []
    try:
        names = os.listdir(folder)
    except OSError:
        names = []
    for name in names:
        path = os.path.join(folder, name)
        if name.lower().endswith(BACKUP_SUFFIXES) and os.path.isfile(path):
            info = os.stat(path)
            files.append({"name": name, "path": path, "size": info.st_size, "size_text": human_size(info.st_size), "modified": info.st_mtime})
    files.sort(key=lambda f: -f["modified"])
    return {"folder": folder, "exists": os.path.isdir(folder), "files": files}


# Networks ---------------------------------------------------------------------------------------------------------

def networks(fresh: bool = False) -> tuple[list[dict], str]:
    result = _run("network", "ls", "--no-trunc", *json_format(), timeout=20)
    if not result.ok:
        return [], _error(result, "Listing the networks")
    rows = network_rows(json_rows(result.out))
    users, _ = containers(fresh=fresh)
    for row in rows:
        row["containers"] = [c["name"] for c in users if row["name"] in c["networks"]]
    return rows, ""


def remove_network(name: str) -> str:
    """Only a network someone made (never bridge, host, none…) that no container, running or stopped, is on."""
    name = str(name or "")
    if not NAME.match(name):
        raise DockerError("That is not a network name.")
    if name in DEFAULT_NETWORKS:
        raise DockerError(f"{name} is one of the engine's own networks; it stays.")
    rows, error = networks(fresh=True)
    if error:
        raise DockerError(error)
    if not any(r["name"] == name for r in rows):
        raise DockerError(f"There is no network {name} any more.")
    used = [c["name"] for c in _users() if name in c["networks"]]
    if used:
        raise DockerError(f"{name} has containers on it: {', '.join(used)}. Remove those containers first (stopped ones count too).")
    result = _run("network", "rm", name, timeout=60)
    forget()
    if not result.ok:
        raise DockerError(_error(result, f"Removing {name}"))
    return f"Removed network {name}."
