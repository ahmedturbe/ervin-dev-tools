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
  modernc.org/sqlite: no cgo) and golang.org/x/crypto/ssh for tunnels, so no client is needed on the computer.
- Unsigned downloads: README and release notes say plainly why macOS / Windows warn (no paid Apple or Microsoft
  signing), how to open the app, and the install commands that avoid the warning; checksums with every release.
- After parity: a colour pass on the page. Blue = your next step, green = running, amber = needs you,
  red = deletes or failed, grey = idle.

## Status

| Part | Python | Go | Who |
|---|---|---|---|
| plat, config, project, detect, jobs, compose, scripts, presets | core/*.py | internal/… | main session |
| server, API registry, main (window, --server, --stop) | server.py, api/__init__.py, main.py | internal/server, cmd/edt | main session |
| system, files, overview, jobs, tasks, git, ports APIs | api/*.py | internal/api | main session |
| Docker page + containers | dockerctl.py, api/docker.py, api/containers.py | internal/dockerctl | agent |
| Database (+ v0.2: changes, saved connections, SSH, import/export) | db.py, api/database.py | internal/db | agent |
| Phone, emulator, iOS | android.py, ios.py, api/mobile.py | internal/mobile | agent |
| Project setup | blueprint.py, api/wizard.py | internal/blueprint | agent |
| Installers, CI, release builds (6 targets + checksums) | install.sh, install.ps1, ci.yml | | main session |

Nothing is ported yet: the next step is the foundation (first row) and the server.

## Testing

- Unit tests per package (`go test ./...`), ported from `tests/test_*.py`.
- `tests/live/compose.yaml`: Postgres, MySQL and Redis for the live database tests (no volumes).
- `tests/smoke.py` against the Go binary until it is ported to Go.
