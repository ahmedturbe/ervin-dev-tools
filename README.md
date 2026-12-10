# Ervin Dev Tools

One light window for the local side of any project: its containers, databases, phones and emulators, scripts, git
repos and ports. It runs on **Linux, macOS and Windows** as one program with nothing else to install: no Python or
Node, no Electron, no Docker Desktop and no Android Studio. Xcode is needed only where Apple gives no other way.

Pick a folder, either one repo or a folder holding several, and the tool finds what is in it. A small local server
serves the page, which opens in the app's own window (the system's web view, so no browser is involved).

| Instead of | Ervin Dev Tools uses |
|---|---|
| Docker Desktop | Docker Engine (Linux), Colima (macOS), Docker inside WSL 2 (Windows), or Podman. Compose stacks, logs, shells, CPU and memory. |
| Android Studio | The Android SDK command-line tools, the emulator and adb. Emulators, phones on USB or Wi-Fi, screen mirroring with scrcpy, logcat, Gradle builds. |
| DBeaver / phpMyAdmin | The database clients inside the project's own containers. Postgres, MySQL/MariaDB, Redis and SQLite, read only for now (see Roadmap). |
| Laragon | Compose stacks per project, started and stopped from one place (see Roadmap). |

## Install

One command, for this user only (no administrator rights). It downloads the newest release for your system,
checks its SHA-256 against the release's `SHA256SUMS`, and adds the launchers and the `edt` command:

| System | Run in a terminal | You get |
|---|---|---|
| Linux | `curl -fsSL https://github.com/ahmedturbe/ervin-dev-tools/releases/latest/download/install.sh \| sh` | "Ervin Dev Tools" in the app menu and on the desktop, in a folder's right-click "Open With", and `edt [folder]` |
| macOS | the same command | `~/Applications/Ervin Dev Tools.app` (Spotlight and Launchpad find it) and `edt [folder]` |
| Windows | PowerShell: `irm https://github.com/ahmedturbe/ervin-dev-tools/releases/latest/download/install.ps1 \| iex` | "Ervin Dev Tools" in the Start menu and on the desktop, and `edt [folder]` in a new terminal |

The installer opens the app right away; after that it starts from its launcher like any other program. `edt` is
short for `ervin-dev-tools`; both commands work. Run the installer again to update, or with `--remove`
(Windows: `-Remove`) to take the app away; settings stay.

You can also download the archive for your system from the [releases page](https://github.com/ahmedturbe/ervin-dev-tools/releases),
unpack it and run `./install.sh` (Windows: double-click `install.cmd`).

Linux: the own window needs WebKitGTK 4.1, which desktop Ubuntu, Mint, Debian 12+ and Fedora already have
(`sudo apt install libwebkit2gtk-4.1-0` otherwise). Without it the installer takes the build that opens the page in
your browser instead.

### Why macOS and Windows may warn, and why it is safe to go on

Apple and Microsoft show a warning for programs that are not signed with a certificate bought from them (Apple
Developer Program, about $99 a year; a Windows code-signing certificate costs more). This free, open project has
neither, so:

- **macOS** may say *"Ervin Dev Tools" cannot be opened because Apple cannot check it for malicious software*.
- **Windows** SmartScreen may say *Windows protected your PC*, and some antivirus tools are wary of new Go programs.

The warning only means "not signed by a paid certificate"; it says nothing about what the program does. The code is
all here, every release is built by GitHub Actions from this repository (see `.github/workflows/release.yml`),
and `SHA256SUMS` lets you check that the file you have is the one that was built.

- **The install commands above avoid the warning:** files fetched by `curl` or PowerShell are not marked as
  "downloaded from the internet", and the installer checks the checksum itself.
- **Downloaded with a browser, macOS:** open System Settings → Privacy & Security, scroll to the message about Ervin
  Dev Tools and click **Open Anyway**; or run `xattr -dr com.apple.quarantine "/path/to/Ervin Dev Tools.app"`. Running
  `./install.sh` from the unpacked folder does the same for you.
- **Downloaded with a browser, Windows:** click **More info → Run anyway**, or right-click the zip → Properties →
  **Unblock** before unpacking. `install.cmd` unblocks the installed files for you.

macOS asks once whether the app may read a project folder in Desktop, Documents or Downloads: answer
**Allow**.

## What each page does

| Page | |
|---|---|
| **Overview** | What the folder holds, its stacks with start/stop, the local pages to open (found from running containers and dev servers), what runs now. |
| **Project setup** | Say what goes where (apps in their folders, a database, Redis, mail, the phone), see the files and commands, create. See below. |
| **Containers** | Every Docker Compose stack in the folder. Per service: state, health, ports (click to open), CPU and memory. Start, stop, restart, follow its log, a shell inside it. **Down** and **Stop** never delete volumes, so databases keep their data. |
| **Database** | Postgres, MySQL/MariaDB and Redis in the project's containers (credentials from Compose and `.env`, no client needed on the computer), SQLite files, and databases from `.env` on the computer. Tables with row counts, structure (columns, keys, indexes, foreign keys both ways), data with paging, sorting and a WHERE filter, and a SQL box. **Read only.** |
| **Phone & emulator** | See below. |
| **Scripts** | package.json scripts (bun, npm, pnpm, yarn), Composer scripts, Makefile targets, Django, and the project's own tasks. One click to run; the address a dev server prints becomes an **Open** button. Scripts that may change or delete data (seeders, `migrate:fresh`, `down -v`, `rm -rf`, imports…) ask first. |
| **Git** | Every repo: branch, ahead/behind, changed files, last commit. Only safe actions: fetch and a fast-forward pull. |
| **Ports** | Everything listening on the computer and whose it is (a container, Metro, a dev server…), for "port already in use". |
| **Docker** | The whole engine, not one project: start and stop it (Colima, a Podman machine, Docker in WSL, Docker Engine), disk use, every container grouped by its Compose project, images, volumes and networks. Start, stop, restart, log, shell, inspect with passwords hidden. Removes only what nothing uses, a volume only after you type its name. Volume backups to `.tar.gz` and restore into a new volume. |
| **Setup** | Light mode, the window, the tools this computer has and how to get the missing ones. |

The **log** at the bottom shows the output of everything started from the window. Servers, Metro and emulators
keep running when the window closes and are found again when it opens. Followers such as a container's log or
logcat stop with it.

**Light mode** is on by default. Dev servers, Metro, Gradle and emulators run at a lower priority and, on Linux,
with a memory cap. Metro gets 4 workers and Gradle 4 GB. A laptop with little memory then slows down instead of
freezing.

## Containers without Docker Desktop

Any engine that answers the `docker` command works, and Podman too:

- **Linux:** Docker Engine (`sudo apt install docker.io docker-compose-v2`, or docker-ce), then add yourself to the `docker` group.
- **macOS:** Colima is free and light: `brew install colima docker docker-compose && colima start`. The standalone
  `docker-compose` from Homebrew is found as is, with no change to Docker's config. OrbStack and Rancher Desktop work too.
- **Windows:** Docker Engine inside WSL 2 (`wsl --install`, then in Ubuntu `sudo apt install docker.io docker-compose-v2`).
  The tool calls it as `wsl docker …` when there is no `docker` on Windows itself. Rancher Desktop or Podman also work.

## Project setup

Add a folder, empty or with code already in it, and open **Project setup**:

- **Apps**, each in its own folder: a Laravel API (PHP 8.2–8.4, in a container), Next.js, any Node app, and a
  React Native app with Expo. Expo runs on the computer, because Metro has to reach the phone. For a new app the
  official installer fills the folder (`composer create-project laravel/laravel`, `create-next-app`,
  `create-expo-app`). For existing code the code stays as it is and its dependencies are installed.
- **A database:** PostgreSQL, PostGIS, MySQL or MariaDB, plus **Redis**, **Mailpit** (catches every e-mail) and
  **MinIO** (S3). Laravel can also get a queue worker and the scheduler.
- **The phone:** an Android phone or emulator, or the iOS Simulator on a Mac. The app reaches the API at
  `localhost`; on Android that goes through `adb reverse`, which the Phone page sets up.

Before anything happens, the page lists every file it will write and every command it will run. **Create** writes
the files, never over an existing one, then runs the commands one by one in the log. The result is plain:
`infra/compose.yaml`, `infra/.env` with random passwords (kept on a second run), a Dockerfile for PHP and a
`.edt.json`. The apps get their database, Redis and mail settings from the Compose file. On Linux the containers
run as you, so the files the installers write are yours and not root's. Without the tool, `docker compose` still
runs it all.

## Phones and emulators without Android Studio

- **Android phone on USB or Wi-Fi.** For each phone the tool can:
  - make the tunnels (`adb reverse`) so the app reaches the API and Metro as `localhost`;
  - open or stop the app;
  - show the screen on the desktop with scrcpy (downloaded from its official release and checked), or the app alone on a second, virtual screen;
  - take a screenshot, follow logcat, install an APK;
  - build and install a debug build with Gradle (Expo prebuild when needed);
  - connect over Wi-Fi.
- **Connect phone** turns on the tunnels, starts Metro in light mode and opens the app once Metro answers, all in one
  click. **Disconnect phone** closes the app, removes the tunnels and stops Metro. A project's own phone scripts
  (`.edt.json` → `mobile.connect`) replace these when it has them.
- **Emulators:**
  - **Start and stop** in light mode. The tool warns before starting when memory is short, and explains the emulator's own memory warnings.
  - **New emulator** writes the AVD files itself, so no avdmanager is needed. It recommends light images: Android 14/15 without Play Store, 2 GB.
  - **SDK tools.** The **SDK command-line tools** button downloads Google's official package (checksum checked). After
    that, `sdkmanager` installs system images and updates. A JDK is still needed for Gradle and sdkmanager:
    Android Studio's own one is used when it is there, otherwise e.g. `openjdk-17`.
- **A word on memory.** Android 15+ images raise the emulator to 4 GB on their own and the emulator wants a 16 GB
  computer, so on 8–16 GB a phone on USB stays the lightest way.

## iPhone and Xcode: what is possible

Apple ships the iOS Simulator and the iOS build tools only inside Xcode, only on macOS. No tool can get around that.

- **On a Mac:**
  - **Build and run on a connected iPhone or a booted Simulator.** This covers Expo (`expo run:ios --device`), bare React Native, Flutter and native Xcode projects (`xcodebuild` + `devicectl`).
  - **Requirements:** Xcode must be **installed**, but it never has to be opened. The iPhone needs Developer Mode, and the build needs a signing team (a free Apple ID works; such builds run for 7 days).
  - **Simulators:** list, boot, shut down, open a URL, install an app, take a screenshot.
- **On Linux and Windows:**
  - **A real iPhone:** it is seen over USB (libimobiledevice), its screen shows on the desktop through UxPlay (AirPlay), its log can be followed, and Expo Go or a dev build loads the JS from this computer over Wi-Fi.
  - **The iOS app itself:** it is built on a Mac or in the cloud (EAS Build).

## .edt.json (optional)

Everything above is found without it. A project adds this file to its folder only for what can't be guessed.
Paths are relative to the folder; every part is optional.

```json
{
  "name": "Shop",
  "containers": {
    "compose_dirs": ["infra"],
    "services": ["postgres", "redis", "api", "worker"],
    "start": "scripts/up.sh",
    "stop": "scripts/down.sh",
    "stop_warning": "Stops the API and the database. Data is kept."
  },
  "mobile": {
    "app_id": "com.example.shop",
    "tunnels": [8000, 8081, 8025],
    "connect": "scripts/phone-on.sh",
    "disconnect": "scripts/phone-off.sh",
    "ios_team": "ABCDE12345"
  },
  "tasks": [
    {"name": "seed demo data", "command": "docker compose -f infra/docker-compose.yml exec -T api php artisan db:seed"}
  ],
  "links": [{"label": "Mailpit", "url": "http://localhost:8025"}]
}
```

## Presets: your projects with no setup at all

A preset holds the same settings as `.edt.json`, plus a rule to recognise the project. It lives **outside the
project**, in the tool's config folder, so a client's or a team's settings never need to go into their repo:

- Linux and macOS: `~/.config/ervin-dev-tools/presets/<name>.json`
- Windows: `%APPDATA%\ervin-dev-tools\presets\<name>.json`

```json
{
  "match": {"compose_name": "shop"},
  "name": "Shop",
  "containers": {"compose_dirs": ["${COMPOSE_DIR}"], "services": ["postgres", "redis", "api"]},
  "mobile": {"app_id": "com.example.shop", "tunnels": [8000, 8081]}
}
```

`compose_name` matches a compose file that declares `name: shop`, whatever the folders are called. `${COMPOSE_DIR}` is
that file's folder, `${FOLDER}` the project folder. On the first start, projects that match a preset are found in
the usual code folders (`~/projects`, `~/code`, `~/dev`, `~/src`…) and added on their own. A `.edt.json` in the
folder still wins, key by key.

## Safety

- The server listens on `127.0.0.1` only. Every API call needs the tool's key, which the launcher hands to the
  window as a cookie. A request must come to the tool's own address (other sites can't reach it, even by renaming
  themselves to 127.0.0.1), and a POST must come from the tool's own page.
- Database pages are read only: Postgres and MySQL sessions are read-only transactions with a time limit, SQLite
  opens read-only, and Redis allows read commands only.
- Database passwords stay in the server; the page never receives them.
- No button deletes volumes, rewrites git history or kills a process the tool didn't start. Scripts that look like
  they change data ask first.

## Where things are

| | Linux | macOS | Windows |
|---|---|---|---|
| Settings, presets and key | `~/.config/ervin-dev-tools` | `~/.config/ervin-dev-tools` | `%APPDATA%\ervin-dev-tools` |
| Logs of started jobs | `~/.cache/ervin-dev-tools` | `~/.cache/ervin-dev-tools` | `%LOCALAPPDATA%\ervin-dev-tools` |
| Downloaded tools (scrcpy, SDK tools) | `~/.local/share/ervin-dev-tools/tools` | same | `%LOCALAPPDATA%\ervin-dev-tools\tools` |

Nothing is written into project folders unless you ask for it.

## Command line

```
edt [folder]       open the window (and add the folder); same as ervin-dev-tools [folder]
edt --server       only the server, prints its address (open it in any browser)
edt --stop         stop the server (started servers, Metro and emulators keep running)
edt --version      the installed version
```

Closing the window hides it; the server stays up for a while so the next start is instant, then quits on its own.
Setup → "the window opens in" switches to a browser tab instead of the own window.

## Roadmap

- **0.1:** containers without Docker Desktop: the **Docker** page (the engine itself, every container, images,
  volumes with backups, networks) and **Project setup** (see above). Written in Python.
- **0.2 (this version):** the same tool as one Go program: ready-made downloads for Linux, macOS and Windows with
  checksums, its own window, no Python needed.
- **0.3:** a database studio: write mode per database (off by default, always confirmed), a SQL window with history,
  importing `.sql`, CSV, Excel and JSON files (tables made and filled for you), copying between databases, export.
- **0.4:** a local web server: `https://project.localhost` for every project with local HTTPS, new projects from
  templates, PHP, Node and database versions as one choice.

## Development

Go 1.26 or newer (`go.mod` names the exact toolchain; with `GOTOOLCHAIN=auto`, the default, Go fetches it).

```
go test ./...                              # unit tests: no Docker, phone or browser needed
go build -o edt ./cmd/edt && ./edt         # the app; this build opens the page in Chrome's app mode or a browser
EDT_BINARY=$PWD/edt python3 tests/smoke.py # starts the real server with temporary settings, calls every page
```

The own window comes with `-tags window` (Wails v3 over the system's web view):

| System | Build | Needs |
|---|---|---|
| Linux | `go build -tags window,gtk3,production ./cmd/edt` | cgo; `sudo apt install libgtk-3-dev libwebkit2gtk-4.1-dev` |
| macOS | `go build -tags window,production ./cmd/edt` | cgo; Xcode command line tools |
| Windows | `GOOS=windows go build -tags window,production ./cmd/edt` | nothing more: builds on any system |

`tools/package.sh` makes the release archives; CI runs the tests and the smoke test on Linux, macOS and Windows,
builds the window on each system and installs the packed app on each (see `.github/workflows/`). A tag `v*` makes
a release.

Code layout:

- `cmd/edt`: the program: command line, server start, the own window;
- `internal/…`: one package per part: `plat` (what differs between systems), `detect` (the folder scan), `jobs`,
  `compose`, `dockerctl`, `db`, `mobile`, `blueprint` (project setup), `routes` (the smaller JSON routes);
- `web/`: the page, plain JS and CSS with no build step, built into the program.

Contributions are welcome: see [CONTRIBUTING.md](CONTRIBUTING.md).

## License

[MIT](LICENSE) © 2026 Ervin Cajic
