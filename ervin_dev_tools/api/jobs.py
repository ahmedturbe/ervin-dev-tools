"""The log drawer: a project's jobs, their output, stopping one."""

from __future__ import annotations

from . import ApiError, route


def public(job: dict) -> dict:
    return {k: job.get(k) for k in ("key", "title", "running", "exit", "url", "started", "ended", "kind", "keep", "capped", "cwd")}


@route("GET", "/api/jobs")
def list_jobs(request):
    project = request.project()
    return {"jobs": [public(job) for job in project.jobs.list()]}


@route("GET", "/api/jobs/log")
def job_log(request):
    project = request.project()
    return project.jobs.read_log(str(request.need("key")), request.int("offset", 0))


@route("POST", "/api/jobs/stop")
def stop_job(request):
    project = request.project()
    if not project.jobs.stop(str(request.need("key"))):
        raise ApiError("That job is not running.")
    return {"message": "Stopping…"}


@route("POST", "/api/jobs/forget")
def forget_job(request):
    project = request.project()
    project.jobs.forget(str(request.need("key")))
    return {}
