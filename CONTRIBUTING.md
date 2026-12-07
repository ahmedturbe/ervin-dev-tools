# Contributing

Thanks for helping. A few rules keep the tool light and safe.

## Ground rules

- **Python standard library only.** No `pip install` for users: everything must run on a plain Python 3.9+, which is
  the version macOS ships. The page is plain JS and CSS with no build step.
- **Linux, macOS and Windows.** Every change must work on all three. Put what differs between them in
  `ervin_dev_tools/core/plat.py`, never `if sys.platform` scattered through the code.
- **Safe by default.** The tool never deletes volumes, rewrites git history, writes to a database or kills a process
  it didn't start without the user confirming it on the page. Passwords stay in the server and never reach the page.
- **Standard tools, not our own versions of them.** Containers go through `docker` / `docker compose` (or Podman),
  phones through `adb`, iOS through `xcrun`. The tool is a window over the commands developers already know.
- **Messages are for people.** Errors the page shows say what happened and what to do next, in plain English.

## Running it from the source

```
python3 ervin-dev-tools.py [folder]     # the window
python3 -m unittest discover -s tests   # unit tests, no Docker, phone or browser needed
python3 tests/smoke.py                  # starts the real server with temporary settings and opens every page
```

CI runs both on Linux, macOS and Windows, with Python 3.9 and the newest Python, and on macOS also with Apple's
`/usr/bin/python3` and the bare PATH a launcher gets.

## Pull requests

- One change per pull request, with a test for the logic it adds (see `tests/`).
- Describe what you checked by hand, and on which system.
- New pages: a route module in `ervin_dev_tools/api/`, a page script in `ervin_dev_tools/web/pages/`.

## Reporting a bug

Please include the system and its version, the Python version (`python3 --version`), how the tool was started
(launcher or terminal) and what the page or the log said. On macOS the launcher's output is in
`~/Library/Logs/ervin-dev-tools.log`.
