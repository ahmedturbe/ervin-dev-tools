"""Containers: every Docker Compose stack of the project, each service's state, ports, CPU and memory, and
start / stop / restart / logs / shell per service or for the whole stack.

Nothing here deletes data: "Down" removes the containers but keeps volumes (the databases), and there is no button
for `down -v` or `volume rm`.
"""

from __future__ import annotations

import os
import re

from ..core import compose, config, plat, scripts
from . import ApiError, route

ACTIONS = {
    "up": ("Starting", ["up", "-d", "--wait"]),
    "stop": ("Stopping", ["stop"]),
    "restart": ("Restarting", ["restart"]),
    "down": ("Removing the containers of", ["down", "--timeout", "60"]),
    "pull": ("Pulling images for", ["pull"]),
    "build": ("Building", ["build"]),
}


def _stack(project, compose_dir: str) -> dict:
    if compose_dir not in project.compose_dirs():
        raise ApiError("That compose folder is not part of this project.")
    return {"dir": compose_dir, "rel": os.path.relpath(compose_dir, project.path).replace("\\", "/")}


def _key(rel: str, service: str | None = None) -> str:
    """One job per stack for its lifecycle (start and stop can't run at once), one per service."""
    base = "compose" if rel == "." else "compose-" + re.sub(r"[^A-Za-z0-9_.-]+", "-", rel).strip("-.")
    return base + (f"-{service}" if service else "")


def _custom(project) -> dict:
    """A project's own scripts for the whole stack (start / stop), from .edt.json → containers."""
    section = project.section("containers")
    return {"start": section.get("start"), "stop": section.get("stop"), "services": section.get("services") or [],
            "stop_warning": section.get("stop_warning"), "start_label": section.get("start_label"), "stop_label": section.get("stop_label")}


@route("GET", "/api/containers")
def containers(request):
    project = request.project()
    engine = compose.engine()
    custom = _custom(project)
    stacks = []
    for compose_dir in project.compose_dirs():
        info = _stack(project, compose_dir)
        data, error = compose.config(compose_dir)
        services = compose.services(data)
        states, ps_error = compose.ps(compose_dir) if engine["ok"] else (None, engine["detail"])
        name = (data or {}).get("name") or os.path.basename(compose_dir)
        usage = compose.stats(name) if request.get("stats") and states and any(s["state"] == "running" for s in states.values()) else {}
        rows = []
        for service in compose.public_services(services):
            state = (states or {}).get(service["name"], {})
            rows.append({**service, **{k: state.get(k, "") for k in ("state", "health", "status", "name")}, "service": service["name"],
                         "cpu": usage.get(service["name"], {}).get("cpu"), "memory": usage.get(service["name"], {}).get("memory"),
                         "busy": project.jobs.running(_key(info["rel"], service["name"]))})
        # Services Compose knows only from running containers (removed from the file since) still show.
        for service_name, state in (states or {}).items():
            if not any(r["service"] == service_name for r in rows):
                rows.append({"service": service_name, "image": "", "ports": [], "profiles": [], "kind": None, **state, "orphan": True})
        if custom["services"]:
            rows.sort(key=lambda r: (r["service"] not in custom["services"], r["service"]))
        stacks.append({**info, "name": name, "error": error, "ps_error": ps_error if states is None else "", "services": rows,
                       "busy": project.jobs.running(_key(info["rel"])), "key": _key(info["rel"])})
    return {"engine": {k: v for k, v in engine.items() if k != "argv"}, "stacks": stacks,
            "custom": {k: v for k, v in custom.items() if k not in ("start", "stop")} | {"has_start": bool(custom["start"]), "has_stop": bool(custom["stop"])},
            "light_mode": config.load().get("light_mode", True)}


@route("POST", "/api/containers/action")
def action(request):
    project = request.project()
    name = request.need("action")
    if name not in ACTIONS and name not in ("custom_start", "custom_stop"):
        raise ApiError(f"Unknown action {name}.")
    service = request.get("service") or None
    custom = _custom(project)

    if name in ("custom_start", "custom_stop"):
        script = custom["start" if name == "custom_start" else "stop"]
        if not script:
            raise ApiError("This project has no own script for that (.edt.json → containers).")
        dirs = project.compose_dirs()
        key = _key(os.path.relpath(dirs[0], project.path).replace("\\", "/")) if dirs else "compose"
        try:
            argv = scripts.argv_for(script, project.path)
        except RuntimeError as error:
            raise ApiError(str(error)) from error
        title = custom.get("start_label" if name == "custom_start" else "stop_label") or ("Starting the containers" if name == "custom_start" else "Stopping everything")
        try:
            job = project.jobs.start(key, argv, title, cwd=project.path, keep=True, kind="compose")
        except RuntimeError as error:
            raise ApiError(str(error)) from error
        return {"job": job}

    info = _stack(project, str(request.need("dir")))
    if not compose.engine()["ok"]:
        raise ApiError(compose.engine(refresh=True)["detail"])
    verb, args = ACTIONS[name]
    targets = [service] if service else []
    if name == "up" and not service and custom["services"] and len(project.compose_dirs()) == 1:
        targets = list(custom["services"])
    if name == "down" and service:
        raise ApiError("Down is for the whole stack; stop a single service instead.")
    key = _key(info["rel"], service)
    title = f"{verb} {service or (info['rel'] if info['rel'] != '.' else 'the stack')}"
    try:
        job = project.jobs.start(key, compose.compose_argv(*args, *targets), title, cwd=info["dir"], keep=True, kind="compose")
    except RuntimeError as error:
        raise ApiError(str(error)) from error
    return {"job": job}


@route("POST", "/api/containers/logs")
def logs(request):
    project = request.project()
    info = _stack(project, str(request.need("dir")))
    service = str(request.need("service"))
    key = "logs-" + _key(info["rel"], service)
    if project.jobs.running(key):
        return {"job": project.jobs.get(key)}
    job = project.jobs.start(key, compose.compose_argv("logs", "--follow", "--tail", "300", "--timestamps", service),
                             f"Log: {service}", cwd=info["dir"], keep=False, kind="logs")
    return {"job": job}


@route("POST", "/api/containers/shell")
def shell(request):
    project = request.project()
    info = _stack(project, str(request.need("dir")))
    service = str(request.need("service"))
    inner = "if command -v bash >/dev/null 2>&1; then exec bash; else exec sh; fi"
    if not plat.open_terminal(info["dir"], compose.compose_argv("exec", service, "sh", "-c", inner), title=f"{service} shell"):
        raise ApiError("No terminal program found on this computer.")
    return {"message": f"A terminal with a shell in {service} opened."}


@route("POST", "/api/containers/engine")
def start_engine(request):
    """Starting the engine where the panel can do it without a password: Colima (macOS) and Podman's machine."""
    project = request.project()
    if plat.MAC and plat.which("colima"):
        argv, title = ["colima", "start"], "Starting Colima"
    elif plat.which("podman") and not plat.LINUX:
        argv, title = ["podman", "machine", "start"], "Starting the Podman machine"
    else:
        hint = ("Docker Engine starts with the computer (sudo systemctl enable --now docker)." if plat.LINUX
                else "Start Docker inside WSL (wsl -e sudo service docker start), or start Rancher Desktop." if plat.WINDOWS
                else compose.install_hint())
        raise ApiError(hint)
    job = project.jobs.start("engine", argv, title, keep=True, kind="compose")
    compose.engine(refresh=True)
    return {"job": job}
