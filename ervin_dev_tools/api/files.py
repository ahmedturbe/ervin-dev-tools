"""Project folders: the list, adding one (the system's folder window or the panel's own browser), opening a
project, and opening a link, a folder, an editor or a terminal."""

from __future__ import annotations

import os
from urllib.parse import urlparse

from ..core import config, plat
from ..core import project as projects
from . import ApiError, route


def _workspace_list() -> dict:
    data = config.load()
    items = [{"id": projects.project_id(w["path"]), "name": w.get("name") or os.path.basename(w["path"]), "path": w["path"],
              "exists": os.path.isdir(w["path"])} for w in data["workspaces"]]
    last = projects.project_id(data["last"]) if data.get("last") else None
    return {"workspaces": items, "last": last if any(i["id"] == last for i in items) else None}


@route("GET", "/api/workspaces")
def workspaces(_request):
    """On the very first start the known projects on this computer (those with a preset) are found and added, so the panel opens
    ready; done once, so a folder the user removes later stays removed."""
    data = config.load()
    if not data["workspaces"] and not data.get("discovered"):
        from ..presets import discover

        found = discover()
        for item in found:
            try:
                config.add_workspace(item["path"], item["name"])
            except ValueError:
                pass
        config.update(discovered=True)
    return _workspace_list()


@route("POST", "/api/workspaces/reload")
def reload(_request):
    return _workspace_list()


@route("POST", "/api/workspaces/add")
def add(request):
    path = os.path.abspath(os.path.expanduser(str(request.need("path")).strip()))
    try:
        config.add_workspace(path, request.get("name"))
    except ValueError as error:
        raise ApiError(str(error)) from error
    projects.forget(path)
    project = projects.get(projects.project_id(path))
    # A name from the folder's own settings beats the folder name, unless the user gave one.
    if not request.get("name") and project.overrides.get("name"):
        data = config.load()
        for workspace in data["workspaces"]:
            if projects.project_id(workspace["path"]) == project.id:
                workspace["name"] = project.name
        config.save(data)
    return {"project": project.summary(), **_workspace_list()}


@route("POST", "/api/workspaces/remove")
def remove(request):
    project = request.project()
    config.remove_workspace(project.path)
    projects.forget(project.path)
    return {"message": f"{project.name} is off the list. Nothing in the folder was changed.", **_workspace_list()}


@route("POST", "/api/workspaces/rename")
def rename(request):
    project = request.project()
    name = str(request.need("name")).strip()[:80]
    data = config.load()
    for workspace in data["workspaces"]:
        if projects.project_id(workspace["path"]) == project.id:
            workspace["name"] = name
    config.save(data)
    project.default_name = name
    project.rescan()
    return _workspace_list()


@route("POST", "/api/workspaces/pick")
def pick(request):
    start = request.get("start")
    start = os.path.dirname(start) if start and os.path.isdir(start) else plat.HOME
    path, dialog = plat.pick_folder(start)
    return {"path": path, "dialog": dialog, "home": start}


def _looks_like_project(path: str) -> str | None:
    markers = (("docker-compose.yml", "compose"), ("compose.yaml", "compose"), ("compose.yml", "compose"),
               ("package.json", "node"), ("composer.json", "php"), ("pubspec.yaml", "flutter"), ("pyproject.toml", "python"),
               ("settings.gradle", "android"), (".git", "git"))
    try:
        names = set(os.listdir(path))
    except OSError:
        return None
    return next((label for marker, label in markers if marker in names), None)


@route("GET", "/api/fs/list")
def list_folders(request):
    """Subfolders of a folder, for the panel's own folder browser. Hidden folders are left out."""
    path = os.path.abspath(os.path.expanduser(str(request.get("path") or plat.HOME)))
    if plat.WINDOWS and path in ("\\", "/"):
        drives = [f"{letter}:\\" for letter in "CDEFGHIJKLMNOPQRSTUVWXYZ" if os.path.exists(f"{letter}:\\")]
        return {"path": "\\", "parent": None, "folders": [{"name": d, "path": d, "project": None} for d in drives]}
    if not os.path.isdir(path):
        raise ApiError(f"Not a folder: {path}")
    folders = []
    try:
        for entry in sorted(os.scandir(path), key=lambda e: e.name.lower()):
            if entry.is_dir() and not entry.name.startswith(".") and entry.name not in ("node_modules", "vendor", "__pycache__"):
                folders.append({"name": entry.name, "path": entry.path, "project": _looks_like_project(entry.path)})
    except PermissionError as error:
        raise ApiError(f"No access to {path}") from error
    parent = os.path.dirname(path)
    if plat.WINDOWS and parent == path:
        parent = "\\"
    return {"path": path, "parent": parent if parent != path else None, "folders": folders[:500]}


@route("GET", "/api/project")
def get_project(request):
    project = request.project()
    if request.get("rescan"):
        project.rescan()
    config.update(last=project.path)
    return project.summary()


@route("POST", "/api/open")
def open_thing(request):
    kind, target = request.need("kind"), str(request.need("target"))
    if kind == "url":
        if urlparse(target).scheme not in ("http", "https"):
            raise ApiError("Only http and https links open from the panel.")
        plat.open_url(target)
        return {}
    path = os.path.abspath(os.path.expanduser(target))
    if not os.path.exists(path):
        raise ApiError(f"Not found: {path}")
    folder = path if os.path.isdir(path) else os.path.dirname(path)
    opened = {"folder": lambda: plat.open_folder(path), "editor": lambda: plat.open_editor(path),
              "terminal": lambda: plat.open_terminal(folder)}.get(kind, lambda: None)()
    if opened is None:
        raise ApiError(f"Can't open {kind}.")
    if opened is False:
        raise ApiError("No terminal program found." if kind == "terminal" else f"Could not open {path}.")
    return {}
