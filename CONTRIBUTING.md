# Contributing

Thanks for helping. A few rules keep the tool light and safe.

## Ground rules

- **One program, few dependencies.** The app is a single Go binary; the page is plain JS and CSS with no build step
  (`web/`, built into the binary). A new Go module needs a good reason.
- **Linux, macOS and Windows.** Every change must work on all three. Put what differs between them in
  `internal/plat`, never `runtime.GOOS` checks scattered through the code.
- **Safe by default.** The tool never deletes volumes, rewrites git history, writes to a database or kills a process
  it didn't start without the user confirming it on the page. Passwords stay in the server and never reach the page.
- **Standard tools, not our own versions of them.** Containers go through `docker` / `docker compose` (or Podman),
  phones through `adb`, iOS through `xcrun`. The tool is a window over the commands developers already know.
- **Messages are for people.** Errors the page shows say what happened and what to do next, in plain English.

## Running it from the source

```
go test ./...                               # unit tests, no Docker, phone or browser needed
go build -o edt ./cmd/edt && ./edt [folder] # the app (in a browser window; -tags window for its own, see README)
EDT_BINARY=$PWD/edt python3 tests/smoke.py  # the real server with temporary settings, every page's API
```

CI runs all of it on Linux, macOS (Apple silicon and Intel) and Windows, builds the own window on each system and
installs the packed app with the real installers.

## Pull requests

- One change per pull request, with a test for the logic it adds (`*_test.go` next to the code). Tests that need
  a tool, an engine or a phone replace what the package calls (see the hooks in `internal/mobile` or
  `internal/dockerctl`).
- Describe what you checked by hand, and on which system.
- New pages: routes in their own package under `internal/` (registered with `api.Route` in `init`), a page script
  in `web/pages/`.

## Reporting a bug

Please include the system and its version, `edt --version`, how the tool was started (launcher or terminal) and
what the page or the log said. Started from a terminal, the app prints its errors there.
