"""Scripts: package.json scripts (bun, npm, pnpm, yarn), Composer scripts, Makefile targets, Django's runserver and
the project's own tasks from `.edt.json`, each startable with one click, its output in the log drawer and its
local address (http://localhost:5173 …) picked from the output for an Open button.

In light mode a script gets a lower priority and, on Linux, a memory cap, so `vite`, `next dev` or a test run on
a small laptop slows down instead of freezing it.
"""

from __future__ import annotations

import os
import re

from ..core import config, plat, scripts
from . import ApiError, route

LONG_RUNNING = re.compile(r"\b(dev|start|serve|watch|preview|storybook|server|up)\b", re.I)
# Words of a script that may change or delete data: such a script asks first, so one click can't reset a database.
RISKY = re.compile(
    r"down\s+(-\w*v\b|--volumes)|volume\s+(rm|prune)|system\s+prune|migrate:(fresh|reset|refresh|rollback)|db:(wipe|seed)|"
    r"\bseed(er|ers|ing)?\b|demo:refresh|\bmigrate\b|\bimport\b|:import\b|\btruncate\b|\bdrop\b|\brm\s+-\w*[rf]|prisma\s+(migrate\s+reset|db\s+push)|"
    r"\bflush(all|db)?\b|\breset\b|\bwipe\b|\bfresh\b|\bpurge\b|\bdestroy\b|\bclean\b|\bdeploy\b|\bpublish\b|\brelease\b", re.I)


def risk(*texts: str) -> str | None:
    """The first words that make a script risky, or None."""
    for text in texts:
        match = RISKY.search(text or "")
        if match:
            return match.group(0)
    return None


def _venv_python(folder: str) -> str | None:
    for candidate in (".venv", "venv", "env"):
        path = os.path.join(folder, candidate, "Scripts" if plat.WINDOWS else "bin", "python.exe" if plat.WINDOWS else "python")
        if os.path.exists(path):
            return path
    return None


def _groups(project) -> list[dict]:
    facts = project.facts
    groups = []
    for package in facts["node"]:
        if not package["scripts"]:
            continue
        groups.append({"id": f"node:{package['rel']}", "kind": "node", "dir": package["dir"], "rel": package["rel"],
                       "title": package["name"], "tool": package["manager"], "labels": package["kinds"],
                       "tasks": [{"name": name, "command": command} for name, command in package["scripts"].items()]})
    for package in facts["composer"]:
        if package["scripts"]:
            groups.append({"id": f"composer:{package['rel']}", "kind": "composer", "dir": package["dir"], "rel": package["rel"],
                           "title": package["name"], "tool": "composer", "labels": ["Laravel"] if package["laravel"] else [],
                           "tasks": [{"name": name, "command": command} for name, command in package["scripts"].items()]})
    for makefile in facts["make"]:
        if makefile["targets"]:
            groups.append({"id": f"make:{makefile['rel']}", "kind": "make", "dir": makefile["dir"], "rel": makefile["rel"],
                           "title": f"{makefile['file']} ({makefile['rel']})", "tool": "make", "labels": [],
                           "tasks": [{"name": t["name"], "command": t["help"] or f"make {t['name']}", "recipe": t.get("recipe", "")}
                                     for t in makefile["targets"]]})
    for python in facts["python"]:
        if python["kind"] == "django":
            groups.append({"id": f"django:{python['rel']}", "kind": "django", "dir": python["dir"], "rel": python["rel"],
                           "title": f"Django ({python['rel']})", "tool": "python", "labels": ["Django"],
                           "tasks": [{"name": "runserver", "command": "manage.py runserver"}, {"name": "migrate", "command": "manage.py migrate"},
                                     {"name": "test", "command": "manage.py test"}]})
    own = project.overrides.get("tasks") or []
    if own:
        groups.insert(0, {"id": "own:.", "kind": "own", "dir": project.path, "rel": ".", "title": f"{project.name} (.edt.json)",
                          "tool": "", "labels": [], "tasks": [{"name": t.get("name", "task"), "command": t.get("command", ""),
                                                               "dir": project.resolve(t.get("dir")) or project.path} for t in own]})
    return groups


def _job_key(group_id: str, name: str) -> str:
    return "task-" + re.sub(r"[^A-Za-z0-9_.:-]+", "-", f"{group_id}:{name}")


@route("GET", "/api/tasks")
def tasks(request):
    project = request.project()
    groups = _groups(project)
    for group in groups:
        found = bool(plat.which(group["tool"])) if group["tool"] not in ("", "python") else True
        group["tool_found"] = found
        for task in group["tasks"]:
            job = project.jobs.get(_job_key(group["id"], task["name"]))
            task["key"] = _job_key(group["id"], task["name"])
            task["running"] = bool(job and job["running"])
            task["url"] = job.get("url") if job and job["running"] else None
            task["exit"] = job.get("exit") if job and not job["running"] else None
            task["long"] = bool(LONG_RUNNING.search(task["name"]))
            task["risk"] = risk(task["name"], str(task["command"]), task.get("recipe", ""))
    return {"groups": groups, "light_mode": config.load().get("light_mode", True)}


def _argv(group: dict, task: dict, project) -> tuple[list[str], str]:
    kind, folder, name = group["kind"], group["dir"], task["name"]
    if kind == "node":
        tool = plat.which(group["tool"]) or (plat.which("npm") if group["tool"] != "npm" else None)
        if not tool:
            raise ApiError(f"{group['tool']} is not installed (Setup page shows how to get it).")
        return [tool, "run", name], folder
    if kind == "composer":
        tool = plat.which("composer")
        if not tool:
            raise ApiError("Composer is not installed on this computer. If PHP runs in a container, use its shell on the Containers page.")
        return [tool, "run-script", name], folder
    if kind == "make":
        tool = plat.which("make")
        if not tool:
            raise ApiError("make is not installed.")
        return [tool, name], folder
    if kind == "django":
        python = _venv_python(folder) or plat.which("python3") or plat.which("python")
        return [python, "manage.py", name], folder
    if kind == "own":
        try:
            return scripts.argv_for(task["command"], project.path), task.get("dir") or project.path
        except RuntimeError as error:
            raise ApiError(str(error)) from error
    raise ApiError("Unknown kind of script.")


def _find(project, group_id: str, name: str) -> tuple[dict, dict]:
    for group in _groups(project):
        if group["id"] == group_id:
            for task in group["tasks"]:
                if task["name"] == name:
                    return group, task
    raise ApiError("That script is not in the project any more; scan the folder again.")


@route("POST", "/api/tasks/run")
def run_task(request):
    project = request.project()
    group, task = _find(project, str(request.need("group")), str(request.need("name")))
    danger = risk(task["name"], str(task["command"]), task.get("recipe", ""))
    if danger and not request.get("confirmed"):
        raise ApiError(f"“{task['name']}” may change or delete data ({danger}); confirm it on the page first.", 409)
    argv, cwd = _argv(group, task, project)
    light = config.load().get("light_mode", True)
    total = (plat.memory() or {}).get("total", 16000)
    # The cap leaves room for the rest of the desktop: at most a third of the memory, 3-6 GB.
    cap = max(3, min(6, total // 3072))
    env = {"FORCE_COLOR": "0", "NO_COLOR": "1", "BROWSER": "none"}
    try:
        job = project.jobs.start(_job_key(group["id"], task["name"]), argv, f"{task['name']} · {group['title']}", cwd=cwd, env=env, keep=True,
                                 memory_cap=(f"{cap}G", f"{cap + 1}G") if light else None, lower_priority=light, kind="task")
    except RuntimeError as error:
        raise ApiError(str(error)) from error
    return {"job": job}


@route("POST", "/api/tasks/stop")
def stop_task(request):
    project = request.project()
    key = _job_key(str(request.need("group")), str(request.need("name")))
    if not project.jobs.stop(key):
        raise ApiError("It is not running.")
    return {"message": "Stopping…"}
