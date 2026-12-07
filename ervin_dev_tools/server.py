"""The panel's local web server: the page and its JSON API, on 127.0.0.1 only.

The API can start containers and commands, so a request must carry the panel's token (a cookie the page gets when
it opens from the launcher's link), its Host must be the panel's own address (so another site can't reach it by
renaming itself to 127.0.0.1), and a POST must be JSON from the panel's own page.
"""

from __future__ import annotations

import http.cookies
import json
import mimetypes
import os
import secrets
import threading
import time
import traceback
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import parse_qs, urlparse

from . import api
from .core import plat
from .core import project as projects

WEB = os.path.join(os.path.dirname(os.path.abspath(__file__)), "web")
STATE_FILE = os.path.join(plat.CACHE, "server.json")
TOKEN_FILE = os.path.join(plat.CONFIG, "token")
IDLE_MINUTES = 20
COOKIE = "edt"
FIXED_TYPES = {".html": "text/html", ".js": "application/javascript", ".css": "text/css", ".svg": "image/svg+xml",
               ".json": "application/json", ".png": "image/png", ".ico": "image/x-icon", ".woff2": "font/woff2"}


def token() -> str:
    """One token per user, kept between starts so an open window keeps working after the server restarts."""
    try:
        with open(TOKEN_FILE, encoding="utf-8") as file:
            value = file.read().strip()
            if len(value) >= 32:
                return value
    except OSError:
        pass
    os.makedirs(plat.CONFIG, exist_ok=True)
    value = secrets.token_urlsafe(32)
    with open(TOKEN_FILE, "w", encoding="utf-8") as file:
        file.write(value)
    try:
        os.chmod(TOKEN_FILE, 0o600)
    except OSError:
        pass
    return value


class Server(ThreadingHTTPServer):
    daemon_threads = True
    allow_reuse_address = not plat.WINDOWS  # on Windows reuse would let two panels share the port

    def __init__(self, port: int):
        super().__init__(("127.0.0.1", port), Handler)
        self.token = token()
        self.port = self.server_address[1]
        self.hosts = {f"127.0.0.1:{self.port}", f"localhost:{self.port}"}
        self.origins = {f"http://{host}" for host in self.hosts}
        self.last_request = time.time()

    def url(self, with_token: bool = True) -> str:
        return f"http://127.0.0.1:{self.port}/" + (f"?t={self.token}" if with_token else "")


class Handler(BaseHTTPRequestHandler):
    server: Server
    protocol_version = "HTTP/1.1"

    def log_message(self, *_args):  # quiet: the panel's own log is the page
        pass

    # Answers

    def send(self, status: int, body: bytes, content_type: str, extra: dict | None = None) -> None:
        self.send_response(status)
        self.send_header("Content-Type", content_type)
        self.send_header("Content-Length", str(len(body)))
        self.send_header("Cache-Control", "no-store")
        self.send_header("X-Content-Type-Options", "nosniff")
        self.send_header("Referrer-Policy", "no-referrer")
        self.send_header("Content-Security-Policy",
                         "default-src 'self'; img-src 'self' data: blob:; style-src 'self' 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'")
        for key, value in (extra or {}).items():
            self.send_header(key, value)
        self.end_headers()
        if self.command != "HEAD":
            self.wfile.write(body)

    def json(self, status: int, data) -> None:
        self.send(status, json.dumps(data, default=str).encode("utf-8"), "application/json; charset=utf-8")

    # Checks

    def host_ok(self) -> bool:
        return self.headers.get("Host", "") in self.server.hosts

    def authorized(self) -> bool:
        header = self.headers.get("X-EDT-Token", "")
        if header and secrets.compare_digest(header, self.server.token):
            return True
        cookies = http.cookies.SimpleCookie(self.headers.get("Cookie", ""))
        value = cookies.get(COOKIE)
        return bool(value and secrets.compare_digest(value.value, self.server.token))

    # Methods

    def do_HEAD(self):
        self.do_GET()

    def do_GET(self):
        self.handle_request("GET")

    def do_POST(self):
        self.handle_request("POST")

    def handle_request(self, method: str) -> None:
        if not self.host_ok():
            return self.send(421, b"Wrong host", "text/plain")
        url = urlparse(self.path)
        params = {key: values[0] for key, values in parse_qs(url.query).items()}

        if url.path.startswith("/api/"):
            if not self.authorized():
                return self.json(401, {"error": "Open the panel from its launcher (the link has the key)."})
            body = {}
            if method == "POST":
                origin = self.headers.get("Origin")
                if origin and origin not in self.server.origins:
                    return self.json(403, {"error": "Not from the panel's page."})
                if not self.headers.get("Content-Type", "").startswith("application/json") and not self.headers.get("X-EDT-Token"):
                    return self.json(415, {"error": "JSON only."})
                length = int(self.headers.get("Content-Length") or 0)
                try:
                    body = json.loads(self.rfile.read(length) or b"{}") if length else {}
                except ValueError:
                    return self.json(400, {"error": "Body is not JSON."})
                if not isinstance(body, dict):
                    return self.json(400, {"error": "Body must be an object."})
            self.server.last_request = time.time()
            return self.call_api(method, url.path, params, body)

        if method != "GET":
            return self.send(405, b"", "text/plain")
        if "t" in params:
            if not secrets.compare_digest(params["t"], self.server.token):
                return self.send(403, b"Wrong key", "text/plain")
            cookie = f"{COOKIE}={self.server.token}; Path=/; HttpOnly; SameSite=Strict; Max-Age=31536000"
            return self.send(302, b"", "text/plain", {"Location": "/", "Set-Cookie": cookie})
        return self.static(url.path)

    def call_api(self, method: str, path: str, params: dict, body: dict) -> None:
        for route_method, pattern, handler in api.ROUTES:
            match = pattern.match(path)
            if match and route_method == method:
                try:
                    return self.json(200, handler(api.Request(method, path, params, body, match)))
                except api.ApiError as error:
                    return self.json(error.status, {"error": str(error)})
                except Exception as error:  # noqa: BLE001 - shown on the page instead of a dead request
                    traceback.print_exc()
                    return self.json(500, {"error": f"{type(error).__name__}: {error}"})
        return self.json(404, {"error": f"No API {method} {path}"})

    def static(self, path: str) -> None:
        if path == "/plugins.js":
            from .plugins import scripts
            return self.send(200, scripts().encode("utf-8"), "application/javascript; charset=utf-8")
        if path in ("", "/"):
            path = "/index.html"
        full = os.path.normpath(os.path.join(WEB, path.lstrip("/")))
        if not full.startswith(WEB + os.sep) or not os.path.isfile(full):
            return self.send(404, b"Not found", "text/plain")
        # Fixed types for the page's own files: on Windows `mimetypes` reads the registry, where an editor may have
        # set .js to text/plain, and with nosniff the browser would then refuse to run the page.
        content_type = FIXED_TYPES.get(os.path.splitext(full)[1].lower()) or mimetypes.guess_type(full)[0] or "application/octet-stream"
        if content_type.startswith("text/") or content_type in ("application/javascript", "image/svg+xml"):
            content_type += "; charset=utf-8"
        with open(full, "rb") as file:
            self.send(200, file.read(), content_type)


def write_state(server: Server) -> None:
    os.makedirs(plat.CACHE, exist_ok=True)
    with open(STATE_FILE, "w", encoding="utf-8") as file:
        json.dump({"port": server.port, "pid": os.getpid(), "started": time.time()}, file)


def read_state() -> dict | None:
    try:
        with open(STATE_FILE, encoding="utf-8") as file:
            return json.load(file)
    except (OSError, ValueError):
        return None


def clear_state() -> None:
    state = read_state()
    if state and state.get("pid") == os.getpid():
        try:
            os.remove(STATE_FILE)
        except OSError:
            pass


def shutdown_jobs() -> None:
    """Followers (container logs, logcat) stop with the panel; servers, Metro and emulators keep running."""
    for project in projects.loaded():
        try:
            project.jobs.stop_followers()
        except Exception:  # noqa: BLE001 - closing must not fail halfway
            pass


def serve(port: int, on_ready=None, idle_minutes: int = IDLE_MINUTES) -> None:
    api.load_all()
    server = None
    for candidate in range(port, port + 20):
        try:
            server = Server(candidate)
            break
        except OSError:
            continue
    if server is None:
        raise SystemExit(f"No free port between {port} and {port + 19}.")
    write_state(server)
    api.SERVER["instance"] = server

    def idle_watch():
        # With no window open nothing calls the API; the server then quits so nothing is left running for nothing.
        while True:
            time.sleep(30)
            if idle_minutes and time.time() - server.last_request > idle_minutes * 60:
                server.shutdown()
                return

    threading.Thread(target=idle_watch, daemon=True).start()
    if on_ready:
        threading.Thread(target=on_ready, args=(server,), daemon=True).start()
    try:
        server.serve_forever(poll_interval=0.5)
    except KeyboardInterrupt:
        pass
    finally:
        shutdown_jobs()
        clear_state()
        server.server_close()
