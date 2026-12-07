"""Git: every repo in the project folder at a glance (branch, ahead/behind, changed files, last commit), and the
safe actions only: fetch and a fast-forward pull. Nothing that rewrites history or throws away changes."""

from __future__ import annotations

import concurrent.futures
import re

from ..core import plat
from . import ApiError, route


def parse_status(text: str) -> dict:
    """`git status --porcelain=v2 --branch` → branch, upstream, ahead, behind, staged / changed / untracked counts."""
    info = {"branch": "", "upstream": "", "ahead": 0, "behind": 0, "staged": 0, "changed": 0, "untracked": 0, "conflicts": 0}
    for line in text.splitlines():
        if line.startswith("# branch.head "):
            info["branch"] = line[14:].strip()
        elif line.startswith("# branch.upstream "):
            info["upstream"] = line[18:].strip()
        elif line.startswith("# branch.ab "):
            match = re.match(r"# branch\.ab \+(\d+) -(\d+)", line)
            if match:
                info["ahead"], info["behind"] = int(match.group(1)), int(match.group(2))
        elif line.startswith(("1 ", "2 ")):
            xy = line.split(" ", 2)[1]
            info["staged"] += xy[0] != "."
            info["changed"] += xy[1] != "."
        elif line.startswith("u "):
            info["conflicts"] += 1
        elif line.startswith("? "):
            info["untracked"] += 1
    return info


def safe_remote(url: str) -> str:
    """A remote without a token or password in it (https://user:token@host/…)."""
    return re.sub(r"(https?://)[^/@\s]+@", r"\1", url.strip())


def repo_info(folder: str, rel: str) -> dict:
    git = plat.which("git")
    if not git:
        return {"dir": folder, "rel": rel, "error": "git is not installed"}
    status = plat.run([git, "--no-optional-locks", "-C", folder, "status", "--porcelain=v2", "--branch"], timeout=15)
    if not status.ok:
        return {"dir": folder, "rel": rel, "error": status.text[:300]}
    info = {"dir": folder, "rel": rel, **parse_status(status.out)}
    last = plat.run([git, "--no-optional-locks", "-C", folder, "log", "-1", "--format=%h%x1f%s%x1f%an%x1f%ct"], timeout=8)
    if last.ok and last.out.strip():
        parts = last.out.strip().split("\x1f")
        if len(parts) == 4:
            info["last"] = {"hash": parts[0], "subject": parts[1], "author": parts[2], "when": int(parts[3])}
    remote = plat.run([git, "--no-optional-locks", "-C", folder, "remote", "get-url", "origin"], timeout=5)
    info["remote"] = safe_remote(remote.out) if remote.ok else ""
    stashes = plat.run([git, "--no-optional-locks", "-C", folder, "stash", "list"], timeout=5)
    info["stashes"] = len(stashes.out.splitlines()) if stashes.ok else 0
    return info


@route("GET", "/api/git")
def repos(request):
    project = request.project()
    items = project.facts["git"]
    with concurrent.futures.ThreadPoolExecutor(max_workers=6) as pool:
        found = list(pool.map(lambda r: repo_info(r["dir"], r["rel"]), items))
    return {"repos": found}


def _repo(project, folder: str) -> dict:
    for repo in project.facts["git"]:
        if repo["dir"] == folder:
            return repo
    raise ApiError("That repo is not part of this project.")


@route("POST", "/api/git/action")
def action(request):
    project = request.project()
    repo = _repo(project, str(request.need("dir")))
    name = request.need("action")
    git = plat.which("git")
    commands = {"fetch": ([git, "-C", repo["dir"], "fetch", "--prune"], "Fetching"),
                "pull": ([git, "-C", repo["dir"], "pull", "--ff-only"], "Pulling")}
    if name not in commands:
        raise ApiError("Only fetch and pull (fast-forward) are offered here.")
    argv, verb = commands[name]
    key = "git-" + re.sub(r"[^A-Za-z0-9_.-]+", "-", repo["rel"]) + "-" + name
    try:
        job = project.jobs.start(key, argv, f"{verb} {repo['rel'] if repo['rel'] != '.' else project.name}", cwd=repo["dir"],
                                 env={"GIT_TERMINAL_PROMPT": "0"}, keep=False, kind="git")
    except RuntimeError as error:
        raise ApiError(str(error)) from error
    return {"job": job}


@route("GET", "/api/git/changes")
def changes(request):
    project = request.project()
    repo = _repo(project, str(request.need("dir")))
    git = plat.which("git")
    status = plat.run([git, "--no-optional-locks", "-C", repo["dir"], "status", "--short", "--branch"], timeout=10)
    stat = plat.run([git, "--no-optional-locks", "-C", repo["dir"], "diff", "--stat", "HEAD"], timeout=15)
    log = plat.run([git, "--no-optional-locks", "-C", repo["dir"], "log", "--oneline", "--decorate", "-15"], timeout=10)
    return {"status": status.out, "diffstat": stat.out, "log": log.out}
