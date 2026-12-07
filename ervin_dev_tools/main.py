"""Starts the panel: its server (once per user) and a window on it.

    python3 -m ervin_dev_tools                 open the panel
    python3 -m ervin_dev_tools ~/code/shop     add that folder and open the panel on it
    python3 -m ervin_dev_tools --server        only the server (no window), e.g. to open it in a browser yourself
    python3 -m ervin_dev_tools --stop          stop a running panel server (Metro, servers and emulators keep running)

The window is the browser's app mode (Chrome, Edge, Chromium or Brave: a window without tabs or address bar); with
none of those it opens as a normal browser tab. Edge is on every Windows, so Windows always gets the app window.
"""

from __future__ import annotations

import argparse
import json
import os
import sys
import urllib.request

from . import __version__
from .core import config, plat


def browsers() -> list[str]:
    if plat.WINDOWS:
        roots = [os.environ.get(name, "") for name in ("PROGRAMFILES(X86)", "PROGRAMFILES", "LOCALAPPDATA")]
        found = [os.path.join(root, *parts) for root in roots if root for parts in (
            ("Microsoft", "Edge", "Application", "msedge.exe"), ("Google", "Chrome", "Application", "chrome.exe"),
            ("BraveSoftware", "Brave-Browser", "Application", "brave.exe"))]
        return [path for path in found if os.path.exists(path)] + [b for b in (plat.which("msedge"), plat.which("chrome")) if b]
    if plat.MAC:
        apps = ["Google Chrome", "Microsoft Edge", "Brave Browser", "Chromium", "Arc"]
        return [f"/Applications/{app}.app/Contents/MacOS/{app}" for app in apps if os.path.exists(f"/Applications/{app}.app/Contents/MacOS/{app}")]
    names = ["google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "microsoft-edge", "microsoft-edge-stable",
             "brave-browser", "vivaldi"]
    return [path for path in (plat.which(name) for name in names) if path]


def open_window(url: str) -> None:
    settings = config.load()
    if settings.get("window", "app") == "app":
        for browser in browsers():
            if plat._detach([browser, f"--app={url}", "--window-size=1320,880", "--class=ervin-dev-tools"]):
                return
    plat.open_url(url)


def running_server() -> dict | None:
    """The panel server already running for this user, if any: {"port", "url"}."""
    from .server import read_state, token

    state = read_state()
    if not state:
        return None
    request = urllib.request.Request(f"http://127.0.0.1:{state['port']}/api/ping", headers={"X-EDT-Token": token()})
    try:
        with urllib.request.urlopen(request, timeout=2) as response:
            if json.load(response).get("app") == "ervin-dev-tools":
                return {"port": state["port"], "url": f"http://127.0.0.1:{state['port']}/?t={token()}"}
    except (OSError, ValueError):
        return None
    return None


def call(server: dict, path: str, body: dict) -> dict:
    from .server import token

    request = urllib.request.Request(f"http://127.0.0.1:{server['port']}{path}", data=json.dumps(body).encode(), method="POST",
                                     headers={"X-EDT-Token": token(), "Content-Type": "application/json"})
    with urllib.request.urlopen(request, timeout=10) as response:
        return json.load(response)


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(prog="ervin-dev-tools", description="Containers, databases, phones and emulators for any project folder.")
    parser.add_argument("folder", nargs="?", help="a project folder to add and open")
    parser.add_argument("--server", action="store_true", help="start only the server, print its address")
    parser.add_argument("--stop", action="store_true", help="stop the running panel server")
    parser.add_argument("--port", type=int, default=None)
    parser.add_argument("--version", action="version", version=f"ervin-dev-tools {__version__}")
    args = parser.parse_args(argv)
    plat.prepare_environment()

    if args.folder:
        config.add_workspace(args.folder)

    server = running_server()
    if args.stop:
        if server:
            call(server, "/api/quit", {})
            print("Ervin Dev Tools stopped.")
        else:
            print("Ervin Dev Tools is not running.")
        return 0
    if server:
        if args.folder:
            call(server, "/api/workspaces/reload", {})
        if args.server:
            print(server["url"])
        else:
            open_window(server["url"])
        return 0

    from .server import serve

    def ready(started):
        url = started.url()
        if args.server:
            print(f"Ervin Dev Tools: {url}", flush=True)
        else:
            open_window(url)

    port = args.port or int(config.load().get("port") or 47900)
    # --server runs until stopped; a window's server quits on its own once no window has asked anything for a while.
    serve(port, on_ready=ready, idle_minutes=0 if args.server else 20)
    return 0


if __name__ == "__main__":
    sys.exit(main())
