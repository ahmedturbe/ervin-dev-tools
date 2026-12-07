"""Overview: the project at a glance, its stacks, what runs, and the local pages to open."""

from __future__ import annotations

import os

from ..core import compose
from . import route

WEB_TARGETS = {80, 443, 3000, 3001, 4200, 5000, 5173, 8000, 8025, 8080, 8888, 9000, 15672}


@route("GET", "/api/overview")
def overview(request):
    project = request.project()
    engine = compose.engine()
    stacks, links = [], []
    for compose_dir in project.compose_dirs():
        data, error = compose.config(compose_dir)
        services = [s for s in compose.services(data) if not s["profiles"]]
        chosen = project.section("containers").get("services")
        if chosen:
            # A project that names its services (e.g. 7 of 9, without the tools) counts only those.
            services = [s for s in services if s["name"] in chosen]
        states, _ = compose.ps(compose_dir) if engine["ok"] else (None, "")
        running = sorted(name for name, s in (states or {}).items() if s["state"] == "running" and (not chosen or name in chosen))
        unhealthy = sorted(name for name, s in (states or {}).items() if s["health"] == "unhealthy")
        stacks.append({"dir": compose_dir, "rel": os.path.relpath(compose_dir, project.path).replace("\\", "/"), "error": error,
                       "total": len(services), "running": running, "unhealthy": unhealthy})
        for service in services:
            if service["name"] not in running or service["kind"] in ("postgres", "mysql", "redis", "mongo", "sqlserver"):
                continue
            for port in service["ports"]:
                if port["protocol"] == "tcp" and (port["target"] in WEB_TARGETS or service["kind"] == "mail") and port["target"] not in (1025, 6001):
                    links.append({"label": f"{service['name']} · localhost:{port['published']}", "url": f"http://localhost:{port['published']}", "auto": True})
    for job in project.jobs.list():
        if job["running"] and job.get("url"):
            links.append({"label": f"{job['title']} · {job['url'].split('//')[-1]}", "url": job["url"], "auto": True})
    own = [{"label": link.get("label") or link.get("url"), "url": link.get("url"), "auto": False}
           for link in (project.overrides.get("links") or []) if link.get("url")]
    seen, unique = set(), []
    for link in own + links:
        if link["url"] not in seen:
            seen.add(link["url"])
            unique.append(link)
    return {"stacks": stacks, "links": unique, "engine": {k: v for k, v in engine.items() if k != "argv"},
            "running_jobs": [{"key": j["key"], "title": j["title"], "url": j.get("url")} for j in project.jobs.list() if j["running"]]}
