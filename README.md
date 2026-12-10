# Ervin Dev Tools

[![CI](https://github.com/ahmedturbe/ervin-dev-tools/actions/workflows/ci.yml/badge.svg)](https://github.com/ahmedturbe/ervin-dev-tools/actions/workflows/ci.yml)

One light window for the local side of any project: its containers, databases, phones and emulators, scripts, git
repos and ports. It runs on **Linux, macOS and Windows** as one program with nothing else to install: no Python or
Node, no Electron, no Docker Desktop and no Android Studio. Xcode is needed only where Apple gives no other way.

Pick a folder, either one repo or a folder holding several, and the tool finds what is in it. It is meant for
developers who run their projects locally (a Compose stack, a database, maybe a phone app) and would rather not keep
Docker Desktop, Android Studio and a database GUI open all day, especially on a laptop with 8 to 16 GB of memory.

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
short for `ervin-dev-tools`; both commands work.

You can also download the archive for your system from the [releases page](https://github.com/ahmedturbe/ervin-dev-tools/releases),
unpack it and run `./install.sh` (Windows: double-click `install.cmd`).

**Release builds:** Linux on x64 and Arm64 (Ubuntu 22.04+, Debian 12+, Fedora 36+ and the like), macOS 11 or newer
on Apple silicon and Intel, Windows 10 and 11 on x64 and Arm. Elsewhere, [build it from source](#build-from-source).

**Linux:** the app's own window needs WebKitGTK 4.1, which desktop Ubuntu, Mint, Debian 12+ and Fedora already
have (`sudo apt install libwebkit2gtk-4.1-0` otherwise). Without it the installer takes the build that opens the
page in your browser instead, which also suits servers and WSL.

### Update or remove

Run the install command again to update; it stops the running app first. Containers, dev servers, Metro and
emulators keep running.

To remove the app, its launchers and the commands:

```
curl -fsSL https://github.com/ahmedturbe/ervin-dev-tools/releases/latest/download/install.sh | sh -s -- --remove
```

On Windows, in PowerShell:

```
& ([scriptblock]::Create((irm https://github.com/ahmedturbe/ervin-dev-tools/releases/latest/download/install.ps1))) -Remove
```

Your settings stay (see [Where things are](#where-things-are)); delete that folder too for a clean slate.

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

## First steps

1. Open **Ervin Dev Tools** and add a project folder with **+**: one repo, or a folder that holds several. From a
   terminal, `edt ~/projects/shop` opens the window with that folder.
2. **Overview** shows what it found: Compose stacks, databases, apps, scripts, git repos and the local pages to open.
3. Start the stack, look into the database, connect a phone. **Setup** lists the tools this computer has and how to
   get the missing ones.

Nothing is written into the project folder unless you ask for it.

## What the app needs

The app itself needs nothing else. Each part drives the standard tool for its job, so it needs that tool:

| For | You need |
|---|---|
| Containers, the Docker page, Project setup | A container engine: Docker Engine, Colima, Docker inside WSL 2 or Podman (see [Containers without Docker Desktop](#containers-without-docker-desktop)). |
| Databases | Nothing more. Clients run inside the project's containers; SQLite files and databases from `.env` go through drivers built into the app. |
| Android phones and emulators | The Android SDK. The app downloads Google's command-line tools, and `sdkmanager` adds the rest. Gradle builds and `sdkmanager` need a JDK. |
| Showing a phone's screen | scrcpy, which the app downloads from its official release. |
| iOS Simulator and iOS builds | A Mac with Xcode installed (Apple ships them nowhere else). |
| Scripts | The project's own tools: node, bun, npm, pnpm or yarn, composer, make, python… |

## How it works

- One Go program (`edt`, about 35 MB) holds a small local web server and the page. The window is the system's own
  web view (WebKitGTK on Linux, WebView2 on Windows, WKWebView on macOS) through [Wails](https://wails.io), so no
  Electron, Node or Python runtime is involved.
- Everything goes through the standard commands: `docker compose`, `adb`, `emulator`, `xcodebuild`, the database
  clients in the containers. The log shows each command as you would type it, and nothing the tool sets up needs
  the tool afterwards.
- It runs as you and never asks for administrator rights.

## What it can do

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
| **Docker** | The whole engine, not one project: start and stop it (Colima, a Podman machine, Docker in WSL, Docker Engine), disk use, every container grouped by its Compose project, images, volumes and networks. Start, stop, restart, log, shell, inspect with passwords hidden, pull an image. Removes only what nothing uses, a volume only after you type its name. Volume backups to `.tar.gz` and restore into a new volume. |
| **Setup** | The memory saver, the window, the tools this computer has and how to get the missing ones. |

The **log** at the bottom shows the output of everything started from the window. Servers, Metro and emulators
keep running when the window closes and are found again when it opens. Followers such as a container's log or
logcat stop with it.

**Memory saver** (light mode) is on by default. Dev servers, Metro, Gradle and emulators run at a lower priority and, on Linux,
with a memory cap. Metro gets 4 workers and Gradle 4 GB. A laptop with little memory then slows down instead of
freezing.

## What it can't do (yet)

- **Databases are read only.** You can browse tables, structure and data and run read queries. Editing rows,
  importing and exporting, and creating databases or users are planned for 0.3. Connections come from the project
  (Compose, `.env`, SQLite files); there are no saved connections to other servers and no SSH tunnels yet.
- **It doesn't install a container engine, and it isn't Docker Desktop.** It drives the engine you have, and the
  Setup page says how to get one. There is no Kubernetes, no extensions and no registry sign-in.
- **It isn't an IDE or a replacement for Android Studio's editors.** There is no code editor, layout editor,
  debugger or profiler. It runs, connects and watches what you build in your own editor.
- **iOS needs a Mac.** The iOS Simulator and iOS builds come only with Xcode on macOS. On Linux and Windows, a real
  iPhone can run Expo Go or a dev build that loads its JS from this computer, and its screen and log can be watched.
- **Git is look-and-update only:** the state of every repo, fetch, and a fast-forward pull. Commits, branches,
  merges and history stay with your git client.
- **There is no local web server yet:** no `https://project.localhost` and no switching of PHP or Node versions as
  in Laragon. Both are planned for 0.4. Apps run in their containers or as dev servers.
- **It is local only.** The server listens on 127.0.0.1 and can't be reached from other computers. There is no
  account, team or cloud part.
- **It is not signed** by Apple or Microsoft ([why that is fine](#why-macos-and-windows-may-warn-and-why-it-is-safe-to-go-on)).
- **The interface is in English only.**
- **It is young.** CI tests every change on Linux, macOS (Apple silicon and Intel) and Windows, and installs the
  packed app on each. Day-to-day use so far has mostly been on Linux, so reports from macOS and Windows are
  especially welcome.

## Containers without Docker Desktop

Any engine that answers the `docker` command works, and Podman too:

- **Linux:** Docker Engine (`sudo apt install docker.io docker-compose-v2`, or docker-ce), then add yourself to the `docker` group.
- **macOS:** Colima is free and light: `brew install colima docker docker-compose && colima start`. The standalone
  `docker-compose` from Homebrew is found as is, with no change to Docker's config. OrbStack and Rancher Desktop work too.
- **Windows:** Docker Engine inside WSL 2 (`wsl --install`, then in Ubuntu `sudo apt install docker.io docker-compose-v2`).
  The tool calls it as `wsl docker …` when there is no `docker` on Windows itself. Rancher Desktop or Podman also work.

## Project setup

Add a folder, empty or with code already in it, and open **Project setup**:

- **Apps**, each in its own folder: a Laravel API (PHP 8.2–8.5, in a container), a PHP site on Apache (plain PHP,
  WordPress, Symfony: what XAMPP serves), Next.js, any Node app, and a
  React Native app (Expo or bare). Expo runs on the computer, because Metro has to reach the phone. For a new app the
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

### A project that already exists

For a folder with code, the form starts from what the apps' own files say, and the page lists what it read:

- **Laravel:** the PHP version from `composer.json`, extra PHP extensions from `composer.lock`, and from `.env`
  the database, Redis (only if the cache, queue or sessions use it), Mailpit (only for SMTP to this computer), a
  queue worker and the scheduler.
- **The database:** the same kind and close version as the one in `.env`. With **Copy the data** ticked, Create
  copies that database into the stack's: `mysqldump`, `mariadb-dump` or `pg_dump` from the database's official
  image, loaded with the client in the container. It runs only while the stack's database has no tables, and the
  original is only read. SQLite stays in the project, with no database container.
- **Node.js and Next.js:** the Node version from `.nvmrc`, `.node-version` or `engines`, the port from `PORT` or the
  dev script's `-p`/`--port`, and from `.env.development.local`, `.env.local`, `.env.development` and `.env` (the
  order Next.js reads them) `DATABASE_URL` and `REDIS_URL`. A `DATABASE_URL` to this computer is copied like
  Laravel's (its password is read from the URL when the copy runs); `file:` (SQLite) stays in the project. Only
  an app whose env names a database gets one: a front end next to an API doesn't. Vite and Next.js are told to
  listen on `0.0.0.0`, so the computer reaches them, and npm scripts run in the app's container.
- **PHP sites, instead of XAMPP:** plain PHP, WordPress, Symfony and other frameworks run on Apache with PHP
  (`.htaccess` and mod_rewrite work), served from `public/` or `web/` when the front controller is there, as the
  user who owns the files. PHP comes from `composer.json`; MariaDB is next to it, as in XAMPP.
  - A site from XAMPP also answers at its old path (`localhost:8080/blog/` for `htdocs/blog`), so its `.htaccess`
    and links keep working.
  - **WordPress:** the database comes from `wp-config.php` and is copied. `wp-config.php` then reads the database
    and the address from the container, with its own values as the fallback, so XAMPP still works; the old file
    is kept as `wp-config.php.bak`. WP-CLI gives the copied site its new address everywhere in the database.
  - **Symfony:** `DATABASE_URL` from `.env.dev.local`, `.env.dev`, `.env.local` and `.env`, with its own options
    (`charset`, `serverVersion` set to the stack's). Doctrine's `_test` database is made for the tests.
- **Ports** taken on this computer (by your own MySQL, say) are moved to the next free one.
- **A bare React Native app** keeps its app id from `android/app/build.gradle`.
- The app's own `.env` is not changed. The container gets only what `.env` can't know (the hosts, the ports, the
  stack's user), and the stack's database takes the name `.env` asks for. Migrations of existing code stay your
  call.
- **Tests keep their own database.** A setting in the container's environment would win over `phpunit.xml` and point
  the tests at the development database, so only the settings above are there. A test database that `phpunit.xml`
  names on the same server (MySQL for FULLTEXT search, say) is made in the stack; Laravel's default, SQLite in
  memory, needs nothing. A new Laravel app gets the stack's settings in its own `.env` for the same reason.
- **Vite** runs in a Node container of its own (the Node version from `.nvmrc` or `engines`), the way Laravel Sail
  runs it: `public/hot` points the pages to `localhost:5173`, and CSS and JS change live without Node on the
  computer. A `public/hot` left by a Vite that no longer runs is named on the page.
- **Scripts** from `composer.json` run in the app's container, and those from `package.json` in the Vite container
  (Scripts page), so they use the stack's PHP, Node and database. `composer dev` and `npm run dev` are not needed
  there: the stack runs the app, its queue worker and Vite.
- **Writing the stack's files again:** for a stack made by an earlier version, tick it on the page.
  `compose.yaml` and the Dockerfiles get the new form, and the old ones stay as `.bak`. `infra/.env` keeps the
  passwords.

## Phones and emulators without Android Studio

- **Android phone on USB or Wi-Fi.** For each phone the tool can:
  - make the tunnels (`adb reverse`) so the app reaches the API and Metro as `localhost`;
  - open or stop the app;
  - show the screen on the desktop with scrcpy (downloaded from its official release and checked), or the app alone on a second, virtual screen;
  - take a screenshot, follow logcat, install an APK;
  - build and install a debug build with Gradle (Expo prebuild when needed);
  - connect over Wi-Fi.
- **Connect phone** turns on the tunnels, starts Metro with the memory saver and opens the app once Metro answers, all in one
  click. **Disconnect phone** closes the app, removes the tunnels and stops Metro. A project's own phone scripts
  (`.edt.json` → `mobile.connect`) replace these when it has them.
- **Emulators:**
  - **Start and stop** with the memory saver. The tool warns before starting when memory is short, and explains the emulator's own memory warnings.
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
| The app | `~/.local/share/ervin-dev-tools/app` | `~/Applications/Ervin Dev Tools.app` | `%LOCALAPPDATA%\ervin-dev-tools\app` |
| Settings, presets and key | `~/.config/ervin-dev-tools` | `~/.config/ervin-dev-tools` | `%APPDATA%\ervin-dev-tools` |
| Logs of started jobs | `~/.cache/ervin-dev-tools` | `~/.cache/ervin-dev-tools` | `%LOCALAPPDATA%\ervin-dev-tools` |
| Downloaded tools (scrcpy, SDK tools) | `~/.local/share/ervin-dev-tools/tools` | same | `%LOCALAPPDATA%\ervin-dev-tools\tools` |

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
  volumes with backups, networks) and **Project setup**. Written in Python (tag `v0.1.0`).
- **0.2 (this version):** the same tool as one Go program: ready-made downloads for Linux, macOS and Windows with
  checksums, its own window, no Python needed.
- **0.3:** a database studio: write mode per database (off by default, always confirmed), a SQL window with history,
  importing `.sql`, CSV, Excel and JSON files (tables made and filled for you), copying between databases, export.
- **0.4:** a local web server: `https://project.localhost` for every project with local HTTPS, new projects from
  templates, PHP, Node and database versions as one choice.

## Build from source

Go 1.26 or newer (`go.mod` names the exact toolchain; with `GOTOOLCHAIN=auto`, the default, Go fetches it).

```
git clone https://github.com/ahmedturbe/ervin-dev-tools && cd ervin-dev-tools
go build -o edt ./cmd/edt && ./edt         # opens the page in Chrome's app mode or a browser tab
```

The own window comes with `-tags window` (Wails v3 over the system's web view):

| System | Build | Needs |
|---|---|---|
| Linux | `go build -tags window,gtk3,production ./cmd/edt` | cgo; `sudo apt install libgtk-3-dev libwebkit2gtk-4.1-dev` |
| macOS | `go build -tags window,production ./cmd/edt` | cgo; Xcode command line tools |
| Windows | `GOOS=windows go build -tags window,production ./cmd/edt` | nothing more: builds on any system |

## Development

```
go test ./...                              # unit tests: no Docker, phone or browser needed
EDT_BINARY=$PWD/edt python3 tests/smoke.py # starts the real server with temporary settings, calls every page
```

`tools/package.sh` makes the release archives. CI runs the tests and the smoke test on Linux, macOS and Windows,
builds the window on each system and installs the packed app on each (see `.github/workflows/`). A tag `v*` makes
a release.

Code layout:

- `cmd/edt`: the program: command line, server start, the own window;
- `internal/…`: one package per part: `plat` (what differs between systems), `detect` (the folder scan), `jobs`,
  `compose`, `dockerctl`, `db`, `mobile`, `blueprint` (project setup), `routes` (the smaller JSON routes);
- `web/`: the page, plain JS and CSS with no build step, built into the program.

Contributions and bug reports are welcome: see [CONTRIBUTING.md](CONTRIBUTING.md).

## License

[MIT](LICENSE) © 2026 Ervin Cajic
