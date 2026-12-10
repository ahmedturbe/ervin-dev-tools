# Moving the server from Python to Go

The Python version is frozen as tag `v0.1.0`. This branch (`go`) replaces only the server; the page (`web/`: HTML,
JS, CSS) and the JSON API stay the same, so `tests/smoke.py` checks that the Go server answers like the Python one.

## Decisions

- Module `github.com/ahmedturbe/ervin-dev-tools`, one binary `edt` (`cmd/edt`), Go 1.24+ (`GOTOOLCHAIN=auto`
  fetches it). The page is embedded with `embed.FS`, so the binary needs no other files.
- Same paths as Python: `~/.config/ervin-dev-tools` (workspaces.json, token), `~/.cache/…`, `~/.local/share/…`;
  `%APPDATA%` / `%LOCALAPPDATA%` on Windows. An installed 0.1 keeps its workspaces.
- Same security: 127.0.0.1 only, token cookie or `X-EDT-Token`, Host and Origin checks, CSP, nosniff.
- Plugins are dropped (the only one was project-specific).
- Databases: Compose services keep the client inside their container (`docker compose exec psql|mysql|redis-cli`);
  connections from .env files and saved connections use Go drivers (pgx, go-sql-driver/mysql, go-redis,
  ncruces/go-sqlite3: no cgo) and golang.org/x/crypto/ssh for tunnels, so no client is needed on the computer.
  Each driver gives the text the client in the container prints (pgx simple protocol with raw values; MySQL raw
  bytes, binary as 0x… hex; Redis protocol 2), and a server's error reads the way psql or mysql print it, so
  both ways give the same answer. SQLite uses ncruces (SQLite compiled to WebAssembly) and not modernc.org/sqlite,
  which turns DATE/DATETIME/TIMESTAMP text into times and loses the stored text.
- Unsigned downloads: README and release notes say plainly why macOS / Windows warn (no paid Apple or Microsoft
  signing), how to open the app, and the install commands that avoid the warning; checksums with every release.
- After parity: a colour pass on the page. Blue = your next step, green = running, amber = needs you,
  red = deletes or failed, grey = idle. Colours only: the interface stays in English (a tool for developers).

## Where things stand (10 Dec)

- The port is finished. `main` is the Go version, the Python one stays at tag `v0.1.0`, and the repo is public.
- v0.2.0 is released. Every archive was built by `release.yml`, and the install from GitHub was checked on Linux.
- On `main` but not released yet: the UI pass (5ba9ccd).
- Next:
  1. Hear back from the Windows test from GitHub and from the look at the UI build, and fix what turns up.
  2. Release v0.2.1. Write `docs/releases/v0.2.1.md` first, or `release.yml` takes `template.md`. Then tag `v0.2.1`
     on `main` and push the tag.
  3. Database: write and import (item 3 below), released as 0.3.
- CI notes:
  - `actions/checkout@v4` and `setup-go@v5` run on Node 20, which GitHub has deprecated: move them to their
    Node 24 versions.
  - `macos-latest` (Apple silicon) jobs sometimes get no runner at all ("not acquired"). The Intel Mac job covers
    the tests then.

## After parity (decided 7 Dec)

1. Own window. `edt` opens a native window (the system's web view: WebKitGTK on Linux, WebView2 on Windows,
   WKWebView on macOS) on the same local server and page, instead of Chrome's `--app` mode or a browser tab;
   `edt --server` stays for a browser. Library (Wails or webview/webview_go) is chosen when we get there: the one that
   opens the http://127.0.0.1 page most simply. A web view needs cgo on Linux and macOS, so release builds are made
   on each system (a CI matrix) instead of cross-compiled: settle this before the installers. Linux needs
   libwebkit2gtk-4.1 (most desktops have it; the installer says how to get it).
2. The colour pass (above). Done in 5ba9ccd, together with a next-step line on Overview and Start on the
   Database page; not released yet.
3. Database: write and import.
   - Read only stays the default; writing is switched on per database for the session, with a red "Writing" badge.
   - SQL window: several statements, Ctrl+Enter, a history per database, rows affected per statement. DROP,
     TRUNCATE, DELETE/UPDATE without WHERE and ALTER … DROP ask for the database's name first. Postgres and SQLite
     run a script in one transaction (all or nothing); MySQL can't undo DDL, and the page says so.
   - Import a file, as in phpMyAdmin: .sql / .sql.gz runs as a script (streamed to the client in the container);
     CSV/TSV, .xlsx and JSON show a preview, find the header, separator and column types, then make the table (or
     add to one) and fill it in batches (COPY on Postgres).
   - From another source: a table or a query's result copied from one of the project's databases to another; a CSV
     or JSON from a URL.
   - Export a table or a result as CSV, JSON or SQL, and offer a backup before a script that changes data.

## Status

| Part | Python | Go | State |
|---|---|---|---|
| plat, config, detect, jobs, compose, scripts, presets, project | core/*.py | internal/… | done (scan checked against Python on a real project) |
| server, API registry, `edt` command | server.py, api/__init__.py, main.py | internal/server, internal/api, cmd/edt | done |
| ping, quit, system, settings, tools, folders, project, open, overview, jobs | api/system, files, overview, jobs | internal/routes | done (smoke: 200) |
| tasks, git, ports, containers | api/tasks, git, ports, containers | internal/routes | done (GET and POST answers equal to Python on four projects) |
| Docker page | core/dockerctl.py, api/docker.py | internal/dockerctl | done (GET answers equal to Python on a real engine; test_docker.py ported: 39 Go tests) |
| Database | core/db.py, api/database.py | internal/db | done (answers equal to Python on SQLite and the live stack; test_db.py ported; live tests check container = direct) |
| Database studio (v0.2) | | internal/db | after parity |
| Phone, emulator, iOS | core/android.py, ios.py, api/mobile.py | internal/mobile | done (GET answers equal to Python on three projects; test_mobile.py ported: 36 Go tests) |
| Project setup | core/blueprint.py, api/wizard.py | internal/blueprint, internal/omap | done (wizard and preview answers equal to Python on four folders and 18 forms; test_blueprint.py ported: 25 Go tests; Compose accepts the written file) |
| Go unit tests (port of tests/test_*.py) | tests/ | *_test.go | done (every Python test file ported; `go test -race ./...` clean) |
| Own window | (Chrome `--app` mode) | cmd/edt (window_native.go) | done on Linux (Wails v3.1, GTK3 / WebKitGTK 4.1: opens, hides on close, shows again on the next start, quits with the server); the Windows build compiles from Linux; macOS untested |
| Installers, CI (setup-go), release builds + checksums, Mac/Windows notes | install.sh, install.ps1, ci.yml | install.sh, install.ps1, tools/package.sh, ci.yml, release.yml | done (CI installs the packed app on Linux, macOS and Windows; first tests by hand on Linux and Windows). The Python code was removed after this; it stays at tag v0.1.0 |

Notes for whoever continues:
- A big module registers its routes in its own package (`api.Route` in `init`) and is imported with `_` in cmd/edt.
- Handlers return `(any, error)`; `api.Fail(...)` is a 400 with a message for the page, `api.FailStatus(404, ...)` another status.
- JSON shapes must match the Python answers: the page (web/) is unchanged. Lists are `[]`, never `null`.
- Script order: Go maps forget the order of package.json / composer.json scripts, so `detect` keeps it in
  `ScriptNames` (`detect.KeyOrder`); use that, not a range over `Scripts`.
- Tests that write settings point `plat.Config` / `plat.Cache` (and `config.UserFile`, which is set at start) at a
  temp folder in `TestMain`. A test that needs a running program starts the test binary itself with an env var
  that `TestMain` answers (see internal/jobs), so no Python or shell is needed on Windows CI.
- Tests that need an engine, a phone or a tool use a fake: the package keeps what it calls in variables
  (`runCommand`, `CLI`, `getEngine` in dockerctl) and the test swaps them; fixtures go in `testdata/`.
- Long jobs that ran as `python -m ervin_dev_tools.core.<module> …` (downloads, builds) are `edt <name> …`: a package
  registers them with `api.Command` in `init`, and the page starts `plat.Executable()` with that name.
- Objects whose key order the page or a written file shows (the setup's catalog, the emulator's screens, a Compose
  file, .edt.json, app.json) are `omap.Map`, not Go maps: a Go map's JSON keys come out sorted. `omap.Parse` reads
  JSON keeping its order, so a file can be changed and written back as it was.
- Builds. `go build ./cmd/edt` has no own window: the page opens in Chrome's app mode or a browser tab (what the
  smoke test and CI tests use). The own window is `-tags window`, through Wails v3:
  - Linux: `go build -tags window,gtk3,production ./cmd/edt`, with cgo and `libgtk-3-dev libwebkit2gtk-4.1-dev` to
    build; users need only `libwebkit2gtk-4.1-0`, which desktop Ubuntu, Mint, Debian 12+ and Fedora have. GTK3 over
    Wails' default GTK4 / WebKitGTK 6.0: more systems have it.
  - Windows: `GOOS=windows go build -tags window,production ./cmd/edt`, no cgo, so it builds on Linux too; WebView2
    comes with Windows 10 and 11.
  - macOS: `go build -tags window,production ./cmd/edt` on a Mac (cgo, Xcode command line tools).
  - Without `production` Wails runs in its debug mode (developer tools in the window). `EDT_WINDOW_DEBUG=1` shows
    Wails' own log lines.
  - Wails' `purego` mode (no cgo on Linux and macOS, so every build from one machine) is still marked
    experimental; worth a look when it is not.
- The window and the server: `edt` starts the server and its window in one process. Closing the window hides it;
  the server stays up as it did for a browser window and quits after 20 idle minutes, `--stop`, the page's Stop or a
  signal (the window goes with it). Starting `edt` again asks the running server to show its window
  (`POST /api/window/show`); a server started with `--server` has none, so the new process opens a window on it.
- Test a build without touching the installed app: `go build -o /tmp/edt ./cmd/edt && EDT_BINARY=/tmp/edt python3 tests/smoke.py`
  (the smoke test uses its own config, cache and port 47990).

## Testing

- Unit tests per package (`go test ./...`), ported from `tests/test_*.py`.
- `tests/live/compose.yaml`: Postgres, MySQL and Redis for the live database tests (no volumes):
  `docker compose -f tests/live/compose.yaml up -d --wait`, then
  `EDT_DB_SELFTEST=$PWD/tests/live go test ./internal/db -run Live -v`. Each database is asked through its
  container and directly over its published port; the two answers must be equal.
- `EDT_COMPOSE_CHECK=1 go test ./internal/blueprint -run ComposeReads`: Compose itself reads the stack the setup
  writes (`docker compose config` only; nothing is started).
- `tests/smoke.py` against the Go binary until it is ported to Go.
