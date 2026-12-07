"""Phone & emulator page: Android phones and emulators over adb, Metro, the debug build, the project's own phone
scripts (.edt.json "mobile"), iPhones and the iOS Simulator, and the tools all of that needs.

Long things (Metro, an emulator, scrcpy, a build, a download, logcat) run as project jobs, so they show in the log
drawer; Metro, emulators and screen windows keep running when the panel closes, logcat and syslog stop with it.
"""

from __future__ import annotations

import glob
import os
import re
import sys
import threading
import time
import urllib.request

from ..core import android, compose, config, ios, plat
from . import ApiError, route

REPO = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
PACKAGE = re.compile(r"^(system-images;android-[\w.-]+;[\w-]+;[\w-]+|emulator|platform-tools|platforms;android-[\w.-]+|build-tools;[\d.]+(-rc\d+)?)$")
SMTP_PORTS = {25, 465, 587, 1025, 2525}
_cache: dict[str, tuple[float, object]] = {}
_cache_lock = threading.Lock()


def cached(key: str, seconds: float, make):
    """A slow answer (tool versions, the emulator's AVD name) kept for a while."""
    with _cache_lock:
        hit = _cache.get(key)
        if hit and time.time() - hit[0] < seconds:
            return hit[1]
    value = make()
    with _cache_lock:
        _cache[key] = (time.time(), value)
    return value


def avd_name(serial: str) -> str:
    """The AVD an emulator serial runs; kept once known (it can't change), asked again while still empty."""
    with _cache_lock:
        hit = _cache.get(f"avd:{serial}")
    if hit and hit[1]:
        return hit[1]
    name = android.emulator_name(serial)
    with _cache_lock:
        _cache[f"avd:{serial}"] = (time.time(), name)
    return name


def light() -> bool:
    return bool(config.load().get("light_mode", True))


# The project's apps and settings ----------------------------------------------------------------------------------

def settings(project) -> dict:
    return project.section("mobile")


def apps(project) -> list[dict]:
    return list(project.facts.get("mobile") or [])


def pick_app(project, rel: str | None = None) -> dict | None:
    found = apps(project)
    if rel:
        for app in found:
            if app["rel"] == rel:
                return app
    return next((a for a in found if a["framework"] in ("expo", "react-native") and a.get("android_id")), None) or (found[0] if found else None)


def app_id(project, app: dict | None) -> str:
    return settings(project).get("app_id") or (app or {}).get("android_id") or ""


def manager_of(project, app: dict) -> str:
    for package in project.facts.get("node") or []:
        if os.path.normcase(package["dir"]) == os.path.normcase(app["dir"]):
            return package["manager"]
    return "npm"


def runner(manager: str) -> list[str]:
    """How to run a package's own CLI (expo, react-native) with its package manager."""
    if manager == "bun":
        found = plat.which("bunx") or plat.which("bun")
        return [found] if found and os.path.basename(found).startswith("bunx") else ([found, "x"] if found else ["bunx"])
    if manager == "pnpm":
        return [plat.which("pnpm") or "pnpm", "exec"]
    if manager == "yarn":
        return [plat.which("yarn") or "yarn"]
    return [plat.which("npx") or "npx"]


def tunnel_ports(project) -> list[dict]:
    """The ports the phone reaches as its own localhost: the project's list, else Metro and what the stacks publish."""
    own = settings(project).get("tunnels")
    known = {8081: "Metro"}
    try:
        for item in compose.published_ports(project.compose_dirs()):
            known.setdefault(item["port"], item["service"])
    except Exception:  # noqa: BLE001 - no Docker must not break the phone page
        pass
    if own:
        return [{"port": int(port), "label": known.get(int(port), "")} for port in own]
    ports = []
    if any(a["framework"] in ("expo", "react-native") for a in apps(project)):
        ports.append({"port": 8081, "label": "Metro"})
    try:
        for item in compose.published_ports(project.compose_dirs()):
            # Ports under 1024 can't be opened on the phone's side, and mail-sending ports are of no use to an app.
            if item["port"] < 1024 or item["port"] in SMTP_PORTS:
                continue
            if item["port"] not in {p["port"] for p in ports}:
                ports.append({"port": item["port"], "label": item["service"]})
    except Exception:  # noqa: BLE001 - no Docker must not break the phone page
        pass
    return ports


def metro_url(project) -> str:
    return settings(project).get("metro_status") or "http://localhost:8081/status"


def metro_running(project) -> bool:
    try:
        with urllib.request.urlopen(metro_url(project), timeout=1) as response:
            return b"packager-status:running" in response.read(200)
    except (OSError, ValueError):
        return False


def script_argv(path: str) -> list[str]:
    if plat.WINDOWS and path.endswith(".sh"):
        bash = plat.which("bash")
        if not bash:
            raise ApiError("This project's phone script is a bash script; on Windows it needs Git Bash or WSL.")
        return [bash, path]
    return [path]


def job_view(project, key: str) -> dict | None:
    job = project.jobs.get(key)
    return {"key": key, "running": job["running"], "url": job.get("url")} if job else None


# Reading ----------------------------------------------------------------------------------------------------------

def device_state(project, device: dict, wanted_app: str, avd_names: dict) -> dict:
    item = dict(device)
    if device["state"] != "device":
        return item
    serial = device["serial"]
    info = android.device_info(serial)
    item.update(info)
    if device["kind"] == "emulator":
        item["avd"] = avd_names.get(serial) or avd_name(serial)
    item["tunnels"] = android.reverse_list(serial)
    if wanted_app:
        pid = android.app_pid(serial, wanted_app)
        item["app"] = {"id": wanted_app, "running": bool(pid), "pid": pid,
                       "installed": True if pid else cached(f"installed:{serial}:{wanted_app}", 15, lambda: android.app_installed(serial, wanted_app))}
    item["jobs"] = {name: job_view(project, f"mobile:{name}:{serial}") for name in ("logcat", "screen", "install", "build")}
    item["jobs"]["app_screen"] = job_view(project, f"mobile:app_screen:{serial}")
    return item


def emulator_memory(job: dict | None, avd: dict) -> dict:
    """What the emulator's own log said about memory at its last start, in plain words; the RAM an image really runs
    with is remembered, so the next start (and New emulator) can warn before it happens."""
    found = {"ram_used": None, "memory_notes": []}
    if job and job.get("log") and os.path.exists(job["log"]):
        with open(job["log"], encoding="utf-8", errors="replace") as file:
            said = android.parse_emulator_log(file.read(256 * 1024))
        if said["ram"]:
            android.remember_ram(avd.get("image", ""), said["ram"])
        found = {"ram_used": said["ram"], "memory_notes": said["notes"]}
    if not found["ram_used"]:
        found["ram_used"] = android.forced_ram(avd.get("image", ""))
    return found


def tools_status(refresh: bool = False, scrcpy_setting: str | None = None) -> list[dict]:
    def make():
        found = []
        adb = android.adb_path()
        found.append({"key": "adb", "name": "adb (platform-tools)", "ok": bool(adb),
                      "detail": (plat.run([adb, "version"], timeout=6).out.splitlines() or [""])[0] if adb else "",
                      "hint": None if adb else ("Download Android platform-tools (developer.android.com/tools/releases/platform-tools)"
                                                + (", or sudo apt install adb" if plat.LINUX else ", or brew install android-platform-tools" if plat.MAC else ""))})
        emulator = android.emulator_path()
        found.append({"key": "emulator", "name": "Android emulator", "ok": bool(emulator),
                      "detail": (plat.run([emulator, "-version"], timeout=10).out.splitlines() or [""])[0] if emulator else "",
                      "hint": None if emulator else "With the command-line tools: Install → emulator (below)."})
        sdkmanager = android.sdkmanager_path()
        found.append({"key": "cmdline-tools", "name": "SDK command-line tools", "ok": bool(sdkmanager), "detail": sdkmanager or "",
                      "hint": None if sdkmanager else "sdkmanager and avdmanager, to install and update SDK parts without Android Studio.",
                      "action": "get-cmdline-tools", "action_label": "Update" if sdkmanager else "Download"})
        java = android.java_path()
        version = plat.run([java, "-version"], timeout=8).text.splitlines() if java else []
        found.append({"key": "java", "name": "Java (for Gradle and sdkmanager)", "ok": bool(java), "detail": version[0] if version else "",
                      "hint": None if java else ("sudo apt install openjdk-21-jdk-headless" if plat.LINUX else
                                                 "brew install openjdk@21" if plat.MAC else "Install Temurin 21 (adoptium.net)")})
        scrcpy = android.scrcpy_path(scrcpy_setting)
        downloadable = android.scrcpy_asset_name(["scrcpy-linux-x86_64-v1.0.tar.gz", "scrcpy-win64-v1.0.zip", "scrcpy-winarm64-v1.0.zip"]) is not None
        found.append({"key": "scrcpy", "name": "scrcpy (phone screen on the desktop)", "ok": bool(scrcpy),
                      "detail": (plat.run([scrcpy, "--version"], timeout=6, env={**os.environ, **android.scrcpy_env()}).out.splitlines() or [""])[0] if scrcpy else "",
                      "hint": None if scrcpy else android.scrcpy_install_hint(),
                      "action": "get-scrcpy" if downloadable else None, "action_label": "Update" if scrcpy else "Download"})
        acceleration = android.hypervisor()
        found.append({"key": "hypervisor", "name": "Emulator acceleration", "ok": acceleration["ok"], "detail": acceleration["detail"],
                      "hint": acceleration.get("hint")})
        if plat.MAC:
            xcode = ios.xcode_ready()
            found.append({"key": "xcode", "name": "iOS Simulator (Xcode installed, stays closed)", "ok": xcode["ok"], "detail": xcode["detail"],
                          "hint": None if xcode["ok"] else xcode["detail"]})
        else:
            found.append({"key": "idevice", "name": "libimobiledevice (iPhone on USB)", "ok": ios.idevice_tools(), "detail": "",
                          "hint": None if ios.idevice_tools() else ios.idevice_hint()})
            found.append({"key": "uxplay", "name": "UxPlay (iPhone screen on the desktop)", "ok": bool(ios.uxplay_path()),
                          "detail": ios.uxplay_path() or "", "hint": None if ios.uxplay_path() else ios.uxplay_hint()})
        return found

    key = f"tools:{scrcpy_setting or ''}"
    if refresh:
        with _cache_lock:
            _cache.pop(key, None)
    return cached(key, 60, make)


def ios_state(project) -> dict:
    app = next((a for a in apps(project) if a["framework"] in ("expo", "react-native", "flutter", "ios")), None)
    ip = android.lan_ip()
    state = {"mac": plat.MAC, "lan_ip": ip, "bundle": (app or {}).get("ios_bundle", ""),
             "metro_urls": [f"exp://{ip}:8081", f"http://{ip}:8081"] if ip and app and app["framework"] in ("expo", "react-native") else []}
    state["receiver"] = ios.receiver_name()
    if plat.MAC:
        state["xcode"] = ios.xcode_ready()
        state["simulators"] = cached("simulators", 3, ios.simulators)
        state["devices"] = cached("devicectl", 15, ios.mac_devices)
        framework = (app or {}).get("framework")
        state["framework"] = framework
        state["requirements"] = cached(f"ios-requirements:{framework}:{(app or {}).get('ios_dir')}", 60,
                                       lambda: ios.requirements(framework, (app or {}).get("ios_dir"), settings(project).get("ios_team")))
        state["build_jobs"] = {d["udid"]: job_view(project, f"mobile:ios-build:{d['udid']}") for d in state["devices"] + state["simulators"]}
    else:
        state["iphones"] = ios.usb_iphones()
        state["uxplay"] = bool(ios.uxplay_path())
        state["uxplay_hint"] = ios.uxplay_hint()
        state["idevice"] = ios.idevice_tools()
        state["idevice_hint"] = ios.idevice_hint()
        state["mirror_job"] = job_view(project, "mobile:uxplay")
        for phone in state["iphones"]:
            phone["syslog_job"] = job_view(project, f"mobile:syslog:{phone['udid']}")
    return state


def apk_files(project) -> list[dict]:
    found = []
    for app in apps(project):
        base = app.get("android_dir") or (app["dir"] if app["framework"] == "android" else None)
        if not base:
            continue
        for path in glob.glob(os.path.join(base, "app", "build", "outputs", "apk", "**", "*.apk"), recursive=True):
            found.append({"path": path, "name": os.path.relpath(path, project.path).replace("\\", "/"),
                          "size": os.path.getsize(path), "modified": os.path.getmtime(path)})
    for path in settings(project).get("apks") or []:
        full = project.resolve(path)
        if full and os.path.isfile(full):
            found.append({"path": full, "name": os.path.relpath(full, project.path).replace("\\", "/"), "size": os.path.getsize(full),
                          "modified": os.path.getmtime(full)})
    return sorted(found, key=lambda a: -a["modified"])


@route("GET", "/api/mobile")
def status(request):
    project = request.project()
    own = settings(project)
    app = pick_app(project, request.get("app"))
    wanted = app_id(project, app)
    found, error = android.devices()
    avds = android.list_avds()
    avd_names = {}
    for device in found:
        if device["kind"] == "emulator" and device["state"] == "device":
            avd_names[device["serial"]] = avd_name(device["serial"])
    running_avds = {name: serial for serial, name in avd_names.items() if name}
    for avd in avds:
        avd["serial"] = running_avds.get(avd["name"])
        job = project.jobs.get(f"mobile:emulator:{avd['name']}")
        avd["job"] = bool(job and job["running"])
        avd.update(emulator_memory(job, avd))
        avd["running"] = bool(avd["serial"]) or avd["job"]
        if avd["serial"]:
            avd["booted"] = android.adb(avd["serial"], "shell", "getprop", "sys.boot_completed", timeout=5).out.strip() == "1"
    metro_job = job_view(project, "mobile:metro")
    return {
        "android": {"adb": android.adb_path(), "error": error,
                    "devices": [device_state(project, d, wanted, avd_names) for d in found]},
        "apps": [{k: a.get(k) for k in ("rel", "dir", "framework", "name", "android_id", "ios_bundle")} | {"has_android_dir": bool(a.get("android_dir"))}
                 for a in apps(project)],
        "app": app["rel"] if app else None, "app_id": wanted,
        "tunnel_ports": tunnel_ports(project),
        "metro": {"running": metro_running(project), "job": metro_job, "status_url": metro_url(project),
                  "framework": app["framework"] if app else None},
        "overrides": {"connect": bool(own.get("connect")), "disconnect": bool(own.get("disconnect")),
                      "builtin": not own.get("connect") and bool(app and app["framework"] in ("expo", "react-native")),
                      "needs_service": own.get("needs_service"),
                      "connect_job": job_view(project, "mobile:connect"), "disconnect_job": job_view(project, "mobile:disconnect")},
        "emulators": {"emulator": android.emulator_path(), "avds": avds, "images": android.system_images(),
                      "screens": android.SCREENS, "avd_home": android.avd_home(), "sdkmanager": bool(android.sdkmanager_path()),
                      "recommended_package": android.recommended_package()},
        "memory": plat.memory(),
        "ios": ios_state(project),
        "tools": tools_status(scrcpy_setting=project.resolve(own.get("scrcpy"))),
        "apks": apk_files(project),
        "light_mode": light(),
        "platform": plat.SYSTEM,
    }


@route("GET", "/api/mobile/tools")
def tools(request):
    project = request.project()
    return {"tools": tools_status(refresh=True, scrcpy_setting=project.resolve(settings(project).get("scrcpy")))}


# Android actions --------------------------------------------------------------------------------------------------

def serial_of(request) -> str:
    serial = str(request.need("serial"))
    if not re.match(r"^[\w.:\-\[\]%]+$", serial):
        raise ApiError("That is not a device serial.")
    return serial


def check(result: plat.Result, what: str) -> None:
    if not result.ok:
        raise ApiError(f"{what}: {result.text[:300] or 'adb failed'}")


@route("POST", "/api/mobile/tunnels")
def tunnels(request):
    project, serial = request.project(), serial_of(request)
    ports = [p["port"] for p in tunnel_ports(project)]
    if request.get("on", True):
        if not ports:
            raise ApiError("No ports to tunnel: set \"tunnels\" under \"mobile\" in .edt.json.")
        done = android.add_tunnels(serial, ports)
        failed = [d for d in done if not d["ok"]]
        if failed:
            raise ApiError("Some tunnels failed: " + "; ".join(f"{d['port']}: {d['error']}" for d in failed))
        return {"message": "Tunnels on: the phone reaches " + ", ".join(map(str, ports)) + " as its own localhost."}
    android.remove_tunnels(serial, ports)
    return {"message": "Tunnels removed."}


@route("POST", "/api/mobile/app")
def app_action(request):
    project, serial = request.project(), serial_of(request)
    action = request.need("action")
    wanted = request.get("app_id") or app_id(project, pick_app(project, request.get("app")))
    if action == "devmenu":
        check(android.dev_menu(serial), "Developer menu")
        return {"message": "Developer menu opened on the device."}
    if not wanted:
        raise ApiError("No app id: set \"app_id\" under \"mobile\" in .edt.json.")
    if action == "open":
        result = android.open_app(serial, wanted)
        if not result.ok or "No activities found" in result.text or "monkey aborted" in result.text:
            raise ApiError(f"Could not open {wanted}: is it installed? (Build & install puts it on the device.)")
        return {"message": f"Opened {wanted}."}
    if action == "stop":
        check(android.stop_app(serial, wanted), "Stop")
        return {"message": f"Stopped {wanted}."}
    raise ApiError(f"Unknown action {action}.")


@route("POST", "/api/mobile/screenshot")
def screenshot(request):
    serial = serial_of(request)
    try:
        if request.get("save"):
            return {"saved": android.save_screenshot(serial, request.get("name") or serial), "message": "Saved to Pictures/device-screenshots."}
        return {"image": android.screenshot_data_url(serial)}
    except RuntimeError as error:
        raise ApiError(str(error)) from error


@route("POST", "/api/mobile/install")
def install(request):
    project, serial = request.project(), serial_of(request)
    path = os.path.expanduser(str(request.need("path")).strip())
    if not path.lower().endswith(".apk") or not os.path.isfile(path):
        raise ApiError(f"No APK at {path}.")
    job = project.jobs.start(f"mobile:install:{serial}", [android.adb_path() or "adb", "-s", serial, "install", "-r", path],
                             f"Install {os.path.basename(path)}", keep=True, kind="mobile")
    return {"job": job}


@route("POST", "/api/mobile/logcat")
def logcat(request):
    project, serial = request.project(), serial_of(request)
    key = f"mobile:logcat:{serial}"
    if project.jobs.running(key):
        return {"job": project.jobs.get(key)}
    app = pick_app(project, request.get("app"))
    wanted = app_id(project, app)
    react_native = bool(app and app["framework"] in ("expo", "react-native"))
    pid = None if react_native else android.app_pid(serial, wanted)
    job = project.jobs.start(key, android.logcat_argv(serial, pid, react_native), f"Logcat {serial}", keep=False, kind="mobile")
    return {"job": job}


@route("POST", "/api/mobile/wifi")
def wifi(request):
    request.project()
    serial = serial_of(request)
    if request.need("action") == "connect":
        try:
            target = android.wifi_connect(serial)["target"]
        except RuntimeError as error:
            raise ApiError(str(error)) from error
        return {"message": f"Connected over Wi-Fi as {target}. The cable can go; tunnels work over Wi-Fi too."}
    check(android.wifi_disconnect(serial), "Disconnect")
    return {"message": f"{serial} disconnected."}


@route("POST", "/api/mobile/screen")
def screen(request):
    project, serial = request.project(), serial_of(request)
    mode = "app" if request.get("mode") == "app" else "mirror"
    path = android.scrcpy_path(project.resolve(settings(project).get("scrcpy")))
    if not path:
        raise ApiError("scrcpy is not installed. " + android.scrcpy_install_hint() + " (Tools, below.)")
    devices = {d["serial"]: d for d in android.devices()[0]}
    device = devices.get(serial) or {"kind": "usb", "model": serial}
    wanted = app_id(project, pick_app(project, request.get("app")))
    if mode == "app" and not wanted:
        raise ApiError("No app id for the app-only screen.")
    title = device.get("model") or serial
    argv = android.scrcpy_argv(path, serial, device["kind"], mode, wanted, title)
    key = f"mobile:{'app_screen' if mode == 'app' else 'screen'}:{serial}"
    job = project.jobs.start(key, argv, f"Screen {title}" + (" (app)" if mode == "app" else ""), env=android.scrcpy_env(), keep=True, kind="mobile")
    return {"job": job, "message": "The screen opens in its own window: the mouse is a finger, right click is Back."}


@route("POST", "/api/mobile/metro")
def metro(request):
    project = request.project()
    key = "mobile:metro"
    if request.need("action") == "stop":
        if not project.jobs.stop(key):
            raise ApiError("Metro was not started from the panel (stop it where it was started).")
        return {"message": "Stopping Metro."}
    app = pick_app(project, request.get("app"))
    if metro_running(project):
        raise ApiError("Metro already answers on 8081 (started somewhere else). Stop that one first.")
    return {"job": start_metro(project, app)}


def start_metro(project, app: dict | None) -> dict:
    if not app or app["framework"] not in ("expo", "react-native"):
        if app and app["framework"] == "flutter":
            raise ApiError("Flutter has no Metro: run `flutter run` in the app folder (Scripts or a terminal).")
        raise ApiError("No Expo or React Native app in this folder.")
    key = "mobile:metro"
    argv = runner(manager_of(project, app)) + (["expo", "start"] if app["framework"] == "expo" else ["react-native", "start"])
    cache = os.path.join(plat.CACHE, "metro", project.id)
    os.makedirs(cache, exist_ok=True)
    # Metro's cache lives in the temp folder; here it survives a reboot (many systems wipe /tmp), so only the first start is cold.
    env = {"TMPDIR": cache, "TMP": cache, "TEMP": cache}
    capped = light()
    if capped:
        # One worker per CPU thread freezes a small laptop on the first bundle.
        argv += ["--max-workers", "4"]
    try:
        return project.jobs.start(key, argv, f"Metro ({app['name']})", cwd=app["dir"], env=env, keep=True,
                                  memory_cap=("4G", "6G") if capped else None, lower_priority=capped, kind="metro")
    except RuntimeError as error:
        raise ApiError(str(error)) from error


@route("POST", "/api/mobile/build")
def build(request):
    project = request.project()
    serial = request.get("serial") or None
    if serial:
        serial = serial_of(request)
    app = pick_app(project, request.get("app"))
    if not app or app["framework"] not in ("expo", "react-native", "android"):
        if app and app["framework"] == "flutter":
            raise ApiError("For Flutter use `flutter install` / `flutter run` in the app folder.")
        raise ApiError("No Android app to build here.")
    if not android.java_path():
        raise ApiError("Gradle needs Java 17+: see Tools below.")
    argv = [sys.executable, "-m", "ervin_dev_tools.core.android", "build", "--dir", app["dir"], "--framework", app["framework"]]
    if serial:
        argv += ["--serial", serial]
    capped = light()
    if capped:
        argv.append("--light")
    if app["framework"] in ("expo", "react-native"):
        argv += ["--"] + runner(manager_of(project, app))
    job = project.jobs.start(f"mobile:build:{serial or 'all'}", argv, f"Build & install {app['name']}", cwd=REPO, keep=True,
                             memory_cap=("6G", "8G") if capped else None, lower_priority=capped, kind="build")
    return {"job": job, "message": "Building: the first build takes several minutes."}


@route("POST", "/api/mobile/connect")
def connect(request):
    """Connect phone / Disconnect phone. A project's own scripts (.edt.json mobile.connect / disconnect) run as
    they are; without them the panel does it itself: tunnels, Metro in light mode, then the app once Metro answers."""
    project = request.project()
    action = request.need("action")
    if action not in ("connect", "disconnect"):
        raise ApiError(f"Unknown action {action}.")
    own = settings(project)
    script = project.resolve(own.get(action))
    if script:
        if not os.path.isfile(script):
            raise ApiError(f"The {action} script {script} is missing.")
        title = "Connect phone" if action == "connect" else "Disconnect phone"
        job = project.jobs.start(f"mobile:{action}", script_argv(script), title, cwd=os.path.dirname(script), keep=True, kind="mobile")
        return {"job": job}
    return connect_builtin(project, request) if action == "connect" else disconnect_builtin(project, request)


def ready_devices(serial: str | None = None) -> list[str]:
    found, _ = android.devices()
    ready = [d["serial"] for d in found if d["state"] == "device"]
    return [serial] if serial and serial in ready else ([] if serial else ready)


def require_service(project) -> None:
    """A project can name the service its app talks to (e.g. backend); connecting before it runs only shows errors."""
    service = settings(project).get("needs_service")
    if not service:
        return
    for compose_dir in project.compose_dirs():
        states, _ = compose.ps(compose_dir)
        if states and (states.get(service) or {}).get("state") == "running":
            return
    raise ApiError(f"Start the containers first ({service} is not running): Containers → Start all.")


def open_when_metro_answers(project, serial: str, wanted: str) -> None:
    def wait():
        for _ in range(240):
            if metro_running(project):
                android.open_app(serial, wanted)
                return
            time.sleep(1)
    threading.Thread(target=wait, daemon=True).start()


def connect_builtin(project, request) -> dict:
    serial = request.get("serial") or None
    if serial:
        serial = serial_of(request)
    devices = ready_devices(serial)
    if not devices:
        raise ApiError("No phone ready: plug it in, unlock it and allow USB debugging (or start an emulator).")
    if len(devices) > 1:
        raise ApiError("More than one device is connected: connect one from its own row (Tunnels on, Start Metro, Open app).")
    serial = devices[0]
    require_service(project)
    app = pick_app(project, request.get("app"))
    wanted = app_id(project, app)
    ports = [p["port"] for p in tunnel_ports(project)]
    failed = [d for d in android.add_tunnels(serial, ports) if not d["ok"]]
    if failed:
        raise ApiError("Some tunnels failed: " + "; ".join(f"{d['port']}: {d['error']}" for d in failed))
    job = None
    if not metro_running(project) and not project.jobs.running("mobile:metro"):
        job = start_metro(project, app)
    if wanted:
        open_when_metro_answers(project, serial, wanted)
    message = f"Tunnels on ({', '.join(map(str, ports))}); " + ("Metro is starting, the app opens when it answers." if job else "Metro already runs; the app opens now.")
    return {"job": job, "message": message} if job else {"message": message}


def disconnect_builtin(project, request) -> dict:
    serial = request.get("serial") or None
    if serial:
        serial = serial_of(request)
    wanted = app_id(project, pick_app(project, request.get("app")))
    ports = [p["port"] for p in tunnel_ports(project)]
    for device in ready_devices(serial):
        if wanted:
            android.stop_app(device, wanted)
        android.remove_tunnels(device, ports)
    stopped = project.jobs.stop("mobile:metro", wait=True)
    return {"message": "Phone disconnected: app closed, tunnels removed" + (", Metro stopped." if stopped else ".") + " The containers keep running."}


# Emulators --------------------------------------------------------------------------------------------------------

def memory_check(avd: dict, ram: int) -> dict:
    """Is there room for this emulator now? It needs its RAM (or what its image raises it to) plus about 1.5 GB for
    qemu and the GPU; below about 5 GB free the laptop starts swapping, so the user confirms with the numbers."""
    effective = max(ram, android.forced_ram(avd.get("image", "")) or 0)
    needed = effective + 1536
    memory = plat.memory() or {}
    available = memory.get("available")
    warn = available is not None and (available < android.LOW_MEMORY_FREE_MB or available < needed + 1024)
    text = ""
    if available is not None:
        text = (f"{available / 1024:.1f} GB of memory is free now; {avd['display']} will take about {needed / 1024:.1f} GB "
                f"(it runs with {effective} MB" + (", raised by its Android image" if effective > ram else "") + ").")
        if warn:
            text += " The computer may slow down and swap until you close it."
    return {"available": available, "total": memory.get("total"), "ram": effective, "needed": needed, "warn": warn, "text": text}


def avd_by_name(name: str) -> dict:
    avd = next((a for a in android.list_avds() if a["name"] == name), None)
    if not avd:
        raise ApiError(f"No emulator called {name}.")
    return avd


def running_serial(name: str) -> str | None:
    for device in android.devices()[0]:
        if device["kind"] == "emulator" and device["state"] in ("device", "offline"):
            if avd_name(device["serial"]) == name:
                return device["serial"]
    return None


@route("POST", "/api/mobile/emulator")
def emulator(request):
    project = request.project()
    action = request.need("action")
    name = str(request.get("name") or "")
    if action == "create":
        try:
            made = android.create_avd(name, str(request.need("image")), request.int("ram", 2048), str(request.get("screen") or "phone"))
        except (ValueError, OSError) as error:
            raise ApiError(str(error)) from error
        return {"message": f"Emulator {made['name']} made. Start it from the list."}
    avd = avd_by_name(name)
    key = f"mobile:emulator:{name}"
    capped = light()
    ram = request.int("ram", 0) or (min(avd["ram"] or 2048, 2048) if capped else avd["ram"] or 2048)
    if action in ("check", "start"):
        memory = memory_check(avd, ram)
        if action == "check":
            return memory
    if action == "start":
        if running_serial(name) or project.jobs.running(key):
            raise ApiError(f"{name} is already running.")
        if memory["warn"] and not request.get("confirm_memory"):
            raise ApiError(memory["text"] + " Press Start again and confirm to start it anyway.", 409)
        wipe = bool(request.get("wipe"))
        if wipe and request.get("confirm") != name:
            raise ApiError("Wiping deletes everything on the emulator; confirm with its name.")
        try:
            argv = android.emulator_argv(name, capped, ram, bool(request.get("cold")), wipe)
        except RuntimeError as error:
            raise ApiError(str(error)) from error
        # An image that raises its RAM (Android 16+ to 4 GB) gets its cap from what it really uses.
        job = project.jobs.start(key, argv, f"Emulator {avd['display']}", keep=True, kind="emulator",
                                 memory_cap=android.emulator_memory_cap(memory["ram"]) if capped else None, lower_priority=capped)
        raised = f" (this image raises it to {memory['ram']} MB)" if memory["ram"] > ram else ""
        return {"job": job, "message": f"Starting {avd['display']} with {ram} MB{raised}" + (", light" if capped else "") + ": its window opens in a moment."}
    if action == "stop":
        serial = running_serial(name)
        if serial:
            android.adb(serial, "emu", "kill", timeout=10)
            with _cache_lock:
                _cache.pop(f"avd:{serial}", None)
            return {"message": f"Stopping {avd['display']} (it saves its state for a quick start next time)."}
        if project.jobs.stop(key):
            return {"message": f"Stopping {avd['display']}."}
        raise ApiError(f"{name} is not running.")
    if action == "delete":
        if running_serial(name) or project.jobs.running(key):
            raise ApiError("Stop the emulator first.")
        if request.get("confirm") != name:
            raise ApiError("Confirm with the emulator's name.")
        try:
            android.delete_avd(name)
        except (ValueError, OSError) as error:
            raise ApiError(str(error)) from error
        return {"message": f"Emulator {name} deleted."}
    raise ApiError(f"Unknown action {action}.")


# SDK tools --------------------------------------------------------------------------------------------------------

@route("POST", "/api/mobile/tools")
def tool_action(request):
    project = request.project()
    action = request.need("action")
    if action in ("get-scrcpy", "get-cmdline-tools"):
        argv = [sys.executable, "-m", "ervin_dev_tools.core.android", action]
        title = "Download scrcpy" if action == "get-scrcpy" else "Download Android command-line tools"
        job = project.jobs.start(f"mobile:{action}", argv, title, cwd=REPO, keep=True, kind="download")
        with _cache_lock:
            for key in [k for k in _cache if k.startswith("tools:")]:
                _cache.pop(key, None)
        return {"job": job}
    sdkmanager = android.sdkmanager_path()
    if action in ("licenses", "install") and not sdkmanager:
        raise ApiError("Download the SDK command-line tools first (Tools).")
    if action == "licenses":
        # Licenses are read and accepted by the user in a terminal, never accepted silently.
        if not plat.open_terminal(plat.HOME, [sdkmanager, "--licenses"], "Android SDK licenses"):
            raise ApiError(f"No terminal found. Run this yourself: {sdkmanager} --licenses")
        return {"message": "A terminal shows the Android SDK licenses: read them and answer y to accept."}
    if action == "install":
        package = str(request.need("package")).strip()
        if not PACKAGE.match(package):
            raise ApiError("Use an SDK package name like system-images;android-36;google_apis;x86_64, emulator or platform-tools.")
        java = android.java_home()
        job = project.jobs.start("mobile:sdk-install", [sdkmanager, "--install", package], f"Install {package}", keep=True, kind="download",
                                 env={"JAVA_HOME": java} if java else None)
        return {"job": job, "message": "If it stops at a license, press Licenses, accept, and install again."}
    raise ApiError(f"Unknown action {action}.")


# iOS --------------------------------------------------------------------------------------------------------------

def udid_of(request) -> str:
    udid = str(request.need("udid"))
    if not re.match(r"^[A-Za-z0-9-]+$", udid):
        raise ApiError("That is not a device id.")
    return udid


@route("POST", "/api/mobile/ios")
def ios_action(request):
    project = request.project()
    action = request.need("action")
    if action == "mirror":
        if not ios.uxplay_path():
            raise ApiError("UxPlay is not installed: " + ios.uxplay_hint())
        job = project.jobs.start("mobile:uxplay", ios.uxplay_argv(), "iPhone screen (UxPlay)", keep=True, kind="mobile")
        return {"job": job, "message": f"On the iPhone: Control Centre → Screen Mirroring → {ios.receiver_name()} (same Wi-Fi)."}
    if action == "syslog":
        udid = udid_of(request)
        key = f"mobile:syslog:{udid}"
        if project.jobs.running(key):
            return {"job": project.jobs.get(key)}
        job = project.jobs.start(key, ios.syslog_argv(udid, settings(project).get("ios_process")), "iPhone log", keep=False, kind="mobile")
        return {"job": job}
    if not plat.MAC:
        if action == "build":
            raise ApiError("Building the iOS app needs a Mac (Xcode), or a cloud build: EAS Build for Expo apps.")
        raise ApiError("The iOS Simulator runs only on macOS.")
    if not ios.xcode_ready()["ok"]:
        raise ApiError(ios.xcode_ready()["detail"])
    if action == "open-simulator":
        ios.open_simulator_app()
        return {"message": "Simulator opened."}
    udid = udid_of(request)
    if action == "build":
        return ios_build(project, request, udid)
    if action == "boot":
        result = ios.boot(udid)
    elif action == "shutdown":
        result = ios.shutdown(udid)
    elif action == "openurl":
        url = str(request.need("url"))
        if not re.match(r"^[a-z][a-z0-9+.-]*://", url):
            raise ApiError("Use a full URL like exp://127.0.0.1:8081.")
        result = ios.open_url(udid, url)
    elif action == "install":
        path = os.path.expanduser(str(request.need("path")))
        if not path.endswith(".app") or not os.path.isdir(path):
            raise ApiError("Pick a simulator build: a folder ending in .app.")
        result = ios.install_app(udid, path)
    elif action == "screenshot":
        import base64
        try:
            return {"image": "data:image/png;base64," + base64.b64encode(ios.simulator_screenshot(udid)).decode("ascii")}
        except RuntimeError as error:
            raise ApiError(str(error)) from error
    else:
        raise ApiError(f"Unknown action {action}.")
    with _cache_lock:
        _cache.pop("simulators", None)
    if not result.ok:
        raise ApiError(result.text[:300] or f"simctl {action} failed")
    return {"message": "Done."}


def ios_build(project, request, udid: str) -> dict:
    """Build the project's app on this Mac and run it on an iPhone or a booted simulator, with the app's own tool
    (expo run:ios, react-native run-ios, flutter run) or xcodebuild + devicectl for a native Xcode app."""
    app = pick_app(project, request.get("app"))
    if not app or app["framework"] not in ("expo", "react-native", "flutter", "ios"):
        raise ApiError("No iOS app in this folder.")
    simulator = request.get("target") == "simulator"
    missing = [r for r in ios.requirements(app["framework"], app.get("ios_dir"), settings(project).get("ios_team"))
               if not r["ok"] and r["key"] in ("xcode", "xcode-select", "xcodebuild", "flutter") or (not r["ok"] and r["key"] == "team" and not simulator)]
    if missing:
        raise ApiError("Missing first: " + "; ".join(f"{r['name']}: {r['hint']}" for r in missing))
    capped = light()
    key = f"mobile:ios-build:{udid}"
    title = f"Build & run on {'simulator' if simulator else 'iPhone'} ({app['name']})"
    if app["framework"] == "ios":
        ios_dir = app.get("ios_dir") or app["dir"]
        derived = os.path.join(plat.CACHE, "xcode", project.id)
        argv = [sys.executable, "-m", "ervin_dev_tools.core.ios", "build-native", "--dir", ios_dir, "--udid", udid, "--derived", derived]
        if settings(project).get("ios_scheme"):
            argv += ["--scheme", str(settings(project)["ios_scheme"])]
        if simulator:
            argv.append("--simulator")
        job = project.jobs.start(key, argv, title, cwd=REPO, keep=True, lower_priority=capped, kind="build")
    else:
        argv = ios.run_argv(app["framework"], runner(manager_of(project, app)), udid, metro_running(project))
        job = project.jobs.start(key, argv, title, cwd=app["dir"], keep=True, lower_priority=capped, kind="build")
    return {"job": job, "message": "Building with Xcode's tools: the first build takes several minutes."}
