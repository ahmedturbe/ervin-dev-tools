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
  red = deletes or failed, grey = idle.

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
| Project setup | core/blueprint.py, api/wizard.py | internal/blueprint | next |
| Go unit tests (port of tests/test_*.py) | tests/ | *_test.go | to do |
| Installers, CI (setup-go), release builds + checksums, Mac/Windows notes | install.sh, install.ps1, ci.yml | | to do |

Notes for whoever continues:
- A big module registers its routes in its own package (`api.Route` in `init`) and is imported with `_` in cmd/edt.
- Handlers return `(any, error)`; `api.Fail(...)` is a 400 with a message for the page, `api.FailStatus(404, ...)` another status.
- JSON shapes must match the Python answers: the page (web/) is unchanged. Lists are `[]`, never `null`.
- Script order: Go maps forget the order of package.json / composer.json scripts, so `detect` keeps it in
  `ScriptNames` (`detect.KeyOrder`); use that, not a range over `Scripts`.
- Tests that need an engine, a phone or a tool use a fake: the package keeps what it calls in variables
  (`runCommand`, `CLI`, `getEngine` in dockerctl) and the test swaps them; fixtures go in `testdata/`.
- Long jobs that ran as `python -m ervin_dev_tools.core.<module> …` (downloads, builds) are `edt <name> …`: a package
  registers them with `api.Command` in `init`, and the page starts `plat.Executable()` with that name.
- Test a build without touching the installed app: `go build -o /tmp/edt ./cmd/edt && EDT_BINARY=/tmp/edt python3 tests/smoke.py`
  (the smoke test uses its own config, cache and port 47990).

## Testing

- Unit tests per package (`go test ./...`), ported from `tests/test_*.py`.
- `tests/live/compose.yaml`: Postgres, MySQL and Redis for the live database tests (no volumes):
  `docker compose -f tests/live/compose.yaml up -d --wait`, then
  `EDT_DB_SELFTEST=$PWD/tests/live go test ./internal/db -run Live -v`. Each database is asked through its
  container and directly over its published port; the two answers must be equal.
- `tests/smoke.py` against the Go binary until it is ported to Go.
