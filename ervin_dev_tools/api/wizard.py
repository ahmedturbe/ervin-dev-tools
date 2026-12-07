"""Project setup: pick the parts of a project (apps, database, Redis, mail, the phone), see the files and commands,
then create. See core/blueprint.py for what is made and how."""

from __future__ import annotations

import json
import os
import sys
import time

from ..core import blueprint, compose, plat
from . import ApiError, route

REPO = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))


def _plan(project, spec) -> dict:
    try:
        return blueprint.plan(spec, project.path)
    except blueprint.BlueprintError as error:
        raise ApiError(str(error)) from error


@route("GET", "/api/wizard")
def wizard(request):
    project = request.project()
    engine = compose.engine()
    return {"catalog": blueprint.catalog(), "suggestion": blueprint.suggest(project.path),
            "engine": {"ok": engine["ok"], "detail": engine["detail"], "compose": engine.get("compose", False)},
            "node": bool(plat.which("npx")), "running": project.jobs.running("setup"),
            "has_compose": bool(project.facts.get("compose"))}


@route("POST", "/api/wizard/preview")
def preview(request):
    project = request.project()
    return blueprint.public(_plan(project, request.need("spec")))


@route("POST", "/api/wizard/create")
def create(request):
    project = request.project()
    result = _plan(project, request.need("spec"))
    shown = blueprint.public(result)
    if not shown["can_create"]:
        raise ApiError(next(w for w in shown["warnings"] if w.startswith(("No container engine", "Node.js is needed"))))
    # The plan goes to the job as a file: exactly what was checked here, run step by step in the log drawer.
    path = os.path.join(project.jobs.folder, f"setup-{int(time.time())}.json")
    # Readable by this user only: it holds the new passwords until the job has written them to infra/.env.
    with os.fdopen(os.open(path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600), "w", encoding="utf-8") as file:
        json.dump(result, file)
    try:
        job = project.jobs.start("setup", [sys.executable, "-m", "ervin_dev_tools.core.blueprint", "run", path],
                                 f"Project setup: {result['spec']['name']}", cwd=REPO, keep=True, kind="setup")
    except RuntimeError as error:
        raise ApiError(str(error)) from error
    return {"job": job}
