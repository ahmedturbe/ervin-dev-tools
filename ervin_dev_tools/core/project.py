"""A project is a folder the user added. It keeps what the scan found, the folder's `.edt.json` and its jobs."""

from __future__ import annotations

import hashlib
import os
import threading
import time

from . import config, detect
from .jobs import Jobs

_projects: dict[str, "Project"] = {}
_lock = threading.Lock()


def project_id(path: str) -> str:
    return hashlib.sha1(os.path.normcase(os.path.abspath(path)).encode("utf-8")).hexdigest()[:12]


class Project:
    def __init__(self, path: str, name: str | None = None):
        self.path = os.path.abspath(path)
        self.id = project_id(self.path)
        self.default_name = name
        self.jobs = Jobs(self.id)
        self.lock = threading.RLock()
        self.scanned_at = 0.0
        self.rescan()

    def rescan(self) -> None:
        from ..presets import apply

        with self.lock:
            own = config.project_overrides(self.path)
            depth = int(own.get("scan_depth", 4))
            self.facts = detect.scan(self.path, max_depth=depth)
            # A known project (one with a preset) gets its settings; the folder's own file still wins.
            self.overrides = apply(self.path, self.facts, own) if "_error" not in own else own
            self.preset = self.overrides.get("_preset")
            self.name = self.overrides.get("name") or self.default_name or os.path.basename(self.path.rstrip("\\/")) or self.path
            self.scanned_at = time.time()

    def section(self, name: str) -> dict:
        value = self.overrides.get(name)
        return value if isinstance(value, dict) else {}

    def resolve(self, path: str | None) -> str | None:
        return config.resolve(self.path, path)

    def compose_dirs(self) -> list[str]:
        """Compose stacks: the ones `.edt.json` names under containers.compose_dirs, else every one found."""
        named = self.section("containers").get("compose_dirs")
        if named:
            return [d for d in (self.resolve(p) for p in named) if d and os.path.isdir(d)]
        return [item["dir"] for item in self.facts["compose"]]

    def pages(self) -> list[str]:
        """The panel pages this project has, in menu order."""
        facts = self.facts
        pages = ["overview"]
        # Project setup: compose stacks, apps and a phone for this folder, made from a short form. First in the
        # menu while the folder has nothing to run yet.
        empty = not (facts["compose"] or facts["node"] or facts["composer"] or facts["python"] or facts["mobile"])
        if empty:
            pages.append("wizard")
        if facts["compose"] or self.section("containers"):
            pages.append("containers")
        if facts["compose"] or facts["env_dbs"] or facts["sqlite"] or self.overrides.get("databases"):
            pages.append("database")
        if facts["mobile"] or self.section("mobile"):
            pages.append("mobile")
        if facts["node"] or facts["composer"] or facts["make"] or facts["python"] or self.overrides.get("tasks"):
            pages.append("tasks")
        if facts["git"]:
            pages.append("git")
        if not empty:
            pages.append("wizard")
        pages.append("ports")
        for plugin in (self.overrides.get("plugins") or {}):
            pages.append(f"plugin:{plugin}")
        return pages

    def summary(self) -> dict:
        return {"id": self.id, "name": self.name, "path": self.path, "pages": self.pages(),
                "facts": detect.public(self.facts), "error": self.overrides.get("_error"),
                "links": self.overrides.get("links") or [], "has_config": os.path.exists(os.path.join(self.path, config.PROJECT_FILE)),
                "preset": self.preset,
                "scanned_at": self.scanned_at}


def get(project: str) -> Project:
    """A project by id, made from the user's folder list on first use."""
    with _lock:
        if project in _projects:
            return _projects[project]
        for workspace in config.load()["workspaces"]:
            if project_id(workspace["path"]) == project:
                _projects[project] = Project(workspace["path"], workspace.get("name"))
                return _projects[project]
    raise KeyError("Unknown project; add its folder first.")


def loaded() -> list[Project]:
    with _lock:
        return list(_projects.values())


def forget(path: str) -> None:
    with _lock:
        _projects.pop(project_id(path), None)
