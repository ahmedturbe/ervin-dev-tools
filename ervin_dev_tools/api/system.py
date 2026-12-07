"""The panel itself: is it alive, memory and container engine for the header, settings, the tools it can use."""

from __future__ import annotations

import concurrent.futures
import platform
import re
import sys
import threading
import time

from .. import __version__
from ..core import compose, config, plat
from . import SERVER, ApiError, route

_engine_checked = 0.0


@route("GET", "/api/ping")
def ping(_request):
    return {"app": "ervin-dev-tools", "version": __version__}


@route("POST", "/api/quit")
def quit_panel(_request):
    server = SERVER["instance"]
    if server is None:
        raise ApiError("No server to stop.")
    threading.Thread(target=server.shutdown, daemon=True).start()
    return {"message": "The panel server stops now. Servers, Metro and emulators it started keep running."}


@route("GET", "/api/system")
def system(request):
    """Memory and the container engine, for the header. The engine is asked again every 20 s at most."""
    global _engine_checked
    refresh = time.time() - _engine_checked > 20 or bool(request.get("refresh"))
    if refresh:
        _engine_checked = time.time()
    engine = compose.engine(refresh=refresh)
    settings = config.load()
    return {"memory": plat.memory(), "engine": {k: v for k, v in engine.items() if k != "argv"},
            "light_mode": settings.get("light_mode", True), "system": plat.SYSTEM, "cpus": plat.cpu_count()}


@route("GET", "/api/settings")
def get_settings(_request):
    settings = config.load()
    return {"light_mode": settings.get("light_mode", True), "window": settings.get("window", "app"),
            "port": settings.get("port", 47900), "paths": {"config": plat.CONFIG, "cache": plat.CACHE, "tools": plat.TOOLS},
            "version": __version__, "python": sys.version.split()[0], "system": f"{platform.system()} {platform.release()}"}


@route("POST", "/api/settings")
def set_settings(request):
    changes = {}
    if "light_mode" in request.body:
        changes["light_mode"] = bool(request.body["light_mode"])
    if request.body.get("window") in ("app", "browser"):
        changes["window"] = request.body["window"]
    if not changes:
        raise ApiError("Nothing to change.")
    config.update(**changes)
    return get_settings(request)


# name, commands to try, version flag, what it is for, how to get it per system
TOOLS = [
    ("Python", ["python3", "python", "py"], "--version", "runs this panel", {}),
    ("Git", ["git"], "--version", "the Git page, pull and fetch",
     {"Linux": "sudo apt install git", "Darwin": "xcode-select --install (or brew install git)", "Windows": "winget install Git.Git"}),
    ("Docker CLI", ["docker"], "--version", "containers (any engine: Docker Engine, Colima, OrbStack, Rancher)",
     {"Linux": "sudo apt install docker.io docker-compose-v2", "Darwin": "brew install colima docker docker-compose && colima start",
      "Windows": "Docker Engine inside WSL 2, or Rancher Desktop"}),
    ("Podman", ["podman"], "--version", "containers, instead of Docker", {"Linux": "sudo apt install podman", "Darwin": "brew install podman", "Windows": "winget install RedHat.Podman"}),
    ("Colima", ["colima"], "version", "a light Docker engine for macOS, no Docker Desktop", {"Darwin": "brew install colima"}),
    ("WSL", ["wsl"], "--version", "Docker Engine inside Linux on Windows, no Docker Desktop", {"Windows": "wsl --install"}),
    ("Node.js", ["node"], "--version", "Node scripts, Expo and React Native", {"Linux": "nvm install --lts", "Darwin": "brew install node", "Windows": "winget install OpenJS.NodeJS.LTS"}),
    ("bun", ["bun"], "--version", "bun projects", {"Linux": "curl -fsSL https://bun.sh/install | bash", "Darwin": "brew install oven-sh/bun/bun", "Windows": "powershell -c \"irm bun.sh/install.ps1 | iex\""}),
    ("pnpm", ["pnpm"], "--version", "pnpm projects", {"Linux": "npm install -g pnpm", "Darwin": "brew install pnpm", "Windows": "npm install -g pnpm"}),
    ("Yarn", ["yarn"], "--version", "yarn projects", {"Linux": "npm install -g yarn", "Darwin": "brew install yarn", "Windows": "npm install -g yarn"}),
    ("PHP", ["php"], "--version", "PHP scripts on this computer (not needed when PHP runs in a container)", {"Darwin": "brew install php"}),
    ("Composer", ["composer"], "--version", "Composer scripts", {"Darwin": "brew install composer"}),
    ("make", ["make"], "--version", "Makefile targets", {"Linux": "sudo apt install make", "Darwin": "xcode-select --install", "Windows": "winget install GnuWin32.Make"}),
    ("Java (JDK)", ["java"], "-version", "Gradle builds and the Android SDK tools",
     {"Linux": "sudo apt install openjdk-17-jdk-headless", "Darwin": "brew install openjdk@17", "Windows": "winget install EclipseAdoptium.Temurin.17.JDK"}),
    ("VS Code", ["code", "codium", "cursor"], "--version", "the Open in editor buttons", {}),
]


def _version(commands: list[str], flag: str) -> dict:
    for command in commands:
        # macOS's /usr/bin/java is only a "please install a JDK" stub: asking it for a version opens that dialog.
        path = plat.java_on_path() if command == "java" else plat.which(command)
        if not path:
            continue
        result = plat.run([path, flag], timeout=6)
        text = (result.out or result.err).strip().splitlines()
        version = ""
        for line in text[:3]:
            match = re.search(r"\d+\.\d+(\.\d+)?", line)
            if match:
                version = match.group(0)
                break
        return {"found": True, "path": path, "version": version}
    return {"found": False}


@route("GET", "/api/tools")
def tools(_request):
    relevant = [tool for tool in TOOLS if not tool[4] or plat.SYSTEM in tool[4] or tool[0] in ("Python", "Git", "Node.js", "Java (JDK)", "VS Code")]
    relevant = [tool for tool in relevant if not (tool[0] == "Colima" and not plat.MAC) and not (tool[0] == "WSL" and not plat.WINDOWS)]
    with concurrent.futures.ThreadPoolExecutor(max_workers=8) as pool:
        found = list(pool.map(lambda tool: _version(tool[1], tool[2]), relevant))
    engine = compose.engine(refresh=True)
    return {
        "tools": [{"name": tool[0], "for": tool[3], "hint": tool[4].get(plat.SYSTEM, ""), **info} for tool, info in zip(relevant, found)],
        "engine": {k: v for k, v in engine.items() if k != "argv"},
        "engine_hint": compose.install_hint(),
        "system": plat.SYSTEM,
    }
