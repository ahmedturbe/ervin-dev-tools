"""Docker for the whole computer (the Docker page): the engine, every container, images, volumes and networks.

Not only the open project's: this page replaces Docker Desktop. The checks that keep data safe (a volume, image or
network in use is never removed, a running container is never removed, nothing gets -f or -v) are in
core/dockerctl.py; here they become messages for the page. Long commands (pulls, logs, backups, starting the engine)
run as jobs of the open project, so they show in the log drawer.
"""

from __future__ import annotations

import re

from ..core import compose, dockerctl, plat
from . import ApiError, route


def _do(work, *args, **kwargs):
    try:
        return work(*args, **kwargs)
    except dockerctl.DockerError as error:
        raise ApiError(str(error)) from error


def _need_engine() -> None:
    if not compose.engine()["ok"]:
        engine = compose.engine(refresh=True)
        if not engine["ok"]:
            raise ApiError(f"{engine['detail']} {compose.install_hint()}".strip())


def _job(project, key: str, argv: list[str], title: str, keep: bool = True, kind: str = "docker", cwd: str | None = None) -> dict:
    try:
        return project.jobs.start(key, argv, title, cwd=cwd, keep=keep, kind=kind)
    except RuntimeError as error:
        raise ApiError(str(error)) from error


def _slug(text: str) -> str:
    return re.sub(r"[^A-Za-z0-9_.-]+", "-", text).strip("-.")[:60] or "x"


# Engine -----------------------------------------------------------------------------------------------------------

@route("GET", "/api/docker/engine")
def engine(request):
    request.project()
    return dockerctl.engine_status(refresh=bool(request.get("refresh")))


@route("POST", "/api/docker/engine")
def engine_action(request):
    """Start or stop the engine: Colima and Podman's machine as jobs; Docker Engine on Linux and Docker in WSL in a
    terminal window, where the user types the sudo password (the panel never runs sudo)."""
    project = request.project()
    status = dockerctl.engine_status(refresh=True)
    plan = _do(dockerctl.engine_plan, str(request.need("action")), status["control"].get("kind", ""),
               cpu=request.get("cpu"), memory=request.get("memory"), disk=request.get("disk"))
    dockerctl.forget()
    if plan["terminal"]:
        if not plat.open_terminal(plat.HOME, plan["argv"], title=plan["title"]):
            raise ApiError(f"No terminal program found. Run this in a terminal: {' '.join(plan['argv'])}")
        return {"message": "A terminal opened: type your password there. The page sees the engine a few seconds after it starts."}
    job = _job(project, "engine", plan["argv"], plan["title"], keep=True, kind="compose")
    return {"job": job}


# Containers -------------------------------------------------------------------------------------------------------

@route("GET", "/api/docker/containers")
def containers(request):
    request.project()
    if not compose.engine()["ok"]:
        return {"groups": [], "count": 0, "running": 0, "error": ""}
    rows, error = dockerctl.containers(fresh=bool(request.get("fresh")))
    return {"groups": dockerctl.group_by_project(rows), "count": len(rows),
            "running": sum(1 for r in rows if r["state"] == "running"), "error": error}


@route("POST", "/api/docker/container")
def container_action(request):
    request.project()
    _need_engine()
    action, ident = str(request.need("action")), str(request.need("id"))
    if action == "remove":
        return {"message": _do(dockerctl.remove_container, ident)}
    return {"message": _do(dockerctl.container_action, ident, action)}


@route("GET", "/api/docker/container/inspect")
def container_inspect(request):
    request.project()
    _need_engine()
    return _do(dockerctl.inspect_container, str(request.need("id")))


@route("POST", "/api/docker/container/logs")
def container_logs(request):
    project = request.project()
    _need_engine()
    row = _do(dockerctl.find_container, str(request.need("id")))
    key = f"docker-logs-{_slug(row['name'])}"
    if project.jobs.running(key):
        return {"job": project.jobs.get(key)}
    return {"job": _job(project, key, dockerctl.logs_argv(row), f"Log: {row['name']}", keep=False, kind="logs")}


@route("POST", "/api/docker/container/shell")
def container_shell(request):
    request.project()
    _need_engine()
    row = _do(dockerctl.find_container, str(request.need("id")))
    if row["state"] != "running":
        raise ApiError(f"{row['name']} is not running. Start it first.")
    if not plat.open_terminal(plat.HOME, dockerctl.shell_argv(row), title=f"{row['name']} shell"):
        raise ApiError("No terminal program found on this computer.")
    return {"message": f"A terminal with a shell in {row['name']} opened."}


# Images -----------------------------------------------------------------------------------------------------------

@route("GET", "/api/docker/images")
def images(request):
    request.project()
    if not compose.engine()["ok"]:
        return {"images": [], "error": ""}
    rows, error = dockerctl.images(fresh=bool(request.get("fresh")))
    return {"images": rows, "error": error}


@route("GET", "/api/docker/images/dangling")
def images_dangling(request):
    request.project()
    _need_engine()
    return _do(dockerctl.dangling)


@route("POST", "/api/docker/images/prune")
def images_prune(request):
    request.project()
    _need_engine()
    return {"message": _do(dockerctl.prune_dangling)}


@route("POST", "/api/docker/image/pull")
def image_pull(request):
    project = request.project()
    _need_engine()
    name = str(request.need("name")).strip()
    argv = _do(dockerctl.pull_argv, name)
    dockerctl.forget("images")
    return {"job": _job(project, f"docker-pull-{_slug(name)}", argv, f"Pull {name}")}


@route("POST", "/api/docker/image/remove")
def image_remove(request):
    request.project()
    _need_engine()
    return {"message": _do(dockerctl.remove_image, str(request.need("id")), str(request.get("name") or ""))}


# Volumes ----------------------------------------------------------------------------------------------------------

@route("GET", "/api/docker/volumes")
def volumes(request):
    request.project()
    if not compose.engine()["ok"]:
        return {"volumes": [], "error": "", "backup_folder": dockerctl.default_backup_folder()}
    rows, error = dockerctl.volumes(fresh=bool(request.get("fresh")))
    return {"volumes": rows, "error": error, "backup_folder": dockerctl.default_backup_folder()}


@route("POST", "/api/docker/volume/remove")
def volume_remove(request):
    request.project()
    _need_engine()
    return {"message": _do(dockerctl.remove_volume, str(request.need("name")), str(request.get("confirm") or ""))}


@route("POST", "/api/docker/volume/backup")
def volume_backup(request):
    project = request.project()
    _need_engine()
    name = str(request.need("name"))
    plan = _do(dockerctl.backup_plan, name, request.get("folder"))
    job = _job(project, f"docker-backup-{_slug(name)}", plan["argv"], f"Back up {name}", cwd=plan["folder"])
    return {"job": job, "message": f"Backing up {name} to {plan['file']}", "file": plan["file"]}


@route("GET", "/api/docker/backups")
def backups(request):
    request.project()
    return _do(dockerctl.backups, request.get("folder"))


@route("POST", "/api/docker/volume/restore")
def volume_restore(request):
    project = request.project()
    _need_engine()
    plan = _do(dockerctl.restore_plan, str(request.need("file")), str(request.need("name")))
    dockerctl.forget()
    job = _job(project, f"docker-restore-{_slug(plan['volume'])}", plan["argv"], f"Restore into {plan['volume']}", cwd=plan["folder"])
    return {"job": job, "message": f"Restoring into the new volume {plan['volume']}"}


# Networks ---------------------------------------------------------------------------------------------------------

@route("GET", "/api/docker/networks")
def networks(request):
    request.project()
    if not compose.engine()["ok"]:
        return {"networks": [], "error": ""}
    rows, error = dockerctl.networks(fresh=bool(request.get("fresh")))
    return {"networks": rows, "error": error}


@route("POST", "/api/docker/network/remove")
def network_remove(request):
    request.project()
    _need_engine()
    return {"message": _do(dockerctl.remove_network, str(request.need("name")))}
