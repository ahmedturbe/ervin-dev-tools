"""iPhone and iOS Simulator, as far as each system allows.

- macOS: the iOS Simulator through `xcrun simctl`. Apple ships the Simulator only inside Xcode, so Xcode must be
  installed, but it never has to be opened: the panel boots, stops and opens apps in simulators by itself. Real
  iPhones show through `xcrun devicectl` (Xcode 15+).
- Linux and Windows: no iOS Simulator exists there. A real iPhone works: it is found over USB with libimobiledevice,
  its screen shows on the desktop through UxPlay (an AirPlay receiver: Control Centre → Screen Mirroring), its log
  through idevicesyslog, and an Expo / React Native app loads its JS from this computer's Metro over Wi-Fi.
  Building the iOS app itself needs a Mac or a cloud build (EAS Build).
"""

from __future__ import annotations

import glob
import json
import os
import plistlib
import re
import socket
import subprocess
import sys
import tempfile

from . import plat

UXPLAY_WINDOWS = "https://github.com/FDH2/UxPlay#building-uxplay-on-microsoft-windows-using-msys2-with-the-mingw-64-compiler"


def xcode_ready() -> dict:
    if not plat.MAC:
        return {"ok": False, "detail": "The iOS Simulator exists only on macOS (Apple ships it inside Xcode)."}
    if not plat.which("xcrun"):
        return {"ok": False, "detail": "No xcrun: install Xcode (or at least: xcode-select --install)."}
    found = plat.run(["xcrun", "--find", "simctl"], timeout=8)
    if not found.ok:
        return {"ok": False, "detail": "Xcode is not installed or not selected: install Xcode from the App Store once (it never has to be opened), "
                                       "then sudo xcode-select -s /Applications/Xcode.app"}
    return {"ok": True, "detail": "Xcode's simctl (Xcode stays closed)"}


def runtime_label(key: str) -> str:
    """com.apple.CoreSimulator.SimRuntime.iOS-18-2 → iOS 18.2"""
    match = re.search(r"SimRuntime\.([A-Za-z]+)-([\d-]+)$", key)
    if not match:
        return key
    return f"{match.group(1)} {match.group(2).replace('-', '.')}"


def parse_simctl(text: str) -> list[dict]:
    """`xcrun simctl list devices -j`: every available simulator with its runtime and state."""
    try:
        data = json.loads(text)
    except ValueError:
        return []
    simulators = []
    for runtime, items in (data.get("devices") or {}).items():
        for item in items or []:
            if item.get("isAvailable") is False:
                continue
            simulators.append({"udid": item.get("udid"), "name": item.get("name"), "state": (item.get("state") or "").lower(),
                               "runtime": runtime_label(runtime), "booted": item.get("state") == "Booted"})
    simulators.sort(key=lambda s: (not s["booted"], s["runtime"], s["name"] or ""))
    return simulators


def simulators() -> list[dict]:
    if not xcode_ready()["ok"]:
        return []
    result = plat.run(["xcrun", "simctl", "list", "devices", "-j"], timeout=20)
    return parse_simctl(result.out) if result.ok else []


def simctl(*args: str, timeout: int = 60) -> plat.Result:
    return plat.run(["xcrun", "simctl"] + list(args), timeout=timeout)


def boot(udid: str) -> plat.Result:
    result = simctl("boot", udid, timeout=120)
    if result.ok or "current state: Booted" in result.text:
        open_simulator_app()
        return plat.Result(0, result.out, "")
    return result


def shutdown(udid: str) -> plat.Result:
    return simctl("shutdown", udid)


def open_simulator_app() -> None:
    plat.run(["open", "-a", "Simulator"], timeout=15)


def open_url(udid: str, url: str) -> plat.Result:
    return simctl("openurl", udid, url, timeout=30)


def install_app(udid: str, path: str) -> plat.Result:
    return simctl("install", udid, path, timeout=300)


def simulator_screenshot(udid: str) -> bytes:
    with tempfile.TemporaryDirectory() as folder:
        path = os.path.join(folder, "shot.png")
        result = simctl("io", udid, "screenshot", path, timeout=30)
        if not result.ok:
            raise RuntimeError(result.text[:300] or "simctl screenshot failed")
        with open(path, "rb") as file:
            return file.read()


def device_hint(device: dict) -> str | None:
    if not device.get("paired"):
        return "Unlock the iPhone, plug it in and tap Trust."
    if device.get("developer_mode") == "disabled":
        return "Turn on Developer Mode: Settings → Privacy & Security → Developer Mode (the iPhone restarts)."
    return None


def parse_devicectl(text: str) -> list[dict]:
    """`xcrun devicectl list devices --json-output`: iPhones and iPads paired with this Mac, by USB or Wi-Fi."""
    try:
        data = json.loads(text)
    except ValueError:
        return []
    found = []
    for device in (data.get("result") or {}).get("devices") or []:
        props, hardware = device.get("deviceProperties") or {}, device.get("hardwareProperties") or {}
        connection = device.get("connectionProperties") or {}
        if hardware.get("platform") and hardware["platform"] not in ("iOS", "iPadOS"):
            continue
        item = {"udid": hardware.get("udid") or device.get("identifier"), "name": props.get("name") or hardware.get("marketingName"),
                "model": hardware.get("marketingName") or hardware.get("productType", ""), "ios": props.get("osVersionNumber", ""),
                "connection": connection.get("transportType", ""), "paired": connection.get("pairingState") == "paired",
                "developer_mode": props.get("developerModeStatus", ""), "available": connection.get("tunnelState") != "unavailable"}
        item["hint"] = device_hint(item)
        found.append(item)
    return found


XCTRACE_LINE = re.compile(r"^(?P<name>.+?) \((?P<ios>\d+(?:\.\d+)*)\) \((?P<udid>[0-9A-Fa-f-]{20,})\)$")


def parse_xctrace(text: str) -> list[dict]:
    """`xcrun xctrace list devices` (older Xcode): the "== Devices ==" part, real iPhones only."""
    found, section = [], ""
    for line in text.splitlines():
        line = line.strip()
        if line.startswith("=="):
            section = line.strip("= ").lower()
            continue
        match = XCTRACE_LINE.match(line)
        if match and section.startswith("devices"):
            found.append({"udid": match.group("udid"), "name": match.group("name"), "model": "", "ios": match.group("ios"),
                          "connection": "", "paired": True, "developer_mode": "", "available": True, "hint": None})
    return found


def mac_devices() -> list[dict]:
    if not xcode_ready()["ok"]:
        return []
    with tempfile.TemporaryDirectory() as folder:
        out = os.path.join(folder, "devices.json")
        result = plat.run(["xcrun", "devicectl", "list", "devices", "--json-output", out], timeout=20)
        if result.ok and os.path.exists(out):
            with open(out, encoding="utf-8") as file:
                return parse_devicectl(file.read())
    # Xcode before 15 has no devicectl.
    return parse_xctrace(plat.run(["xcrun", "xctrace", "list", "devices"], timeout=30).out)


# Building on a Mac and running on an iPhone or a simulator ---------------------------------------------------------

def developer_dir() -> str:
    return plat.run(["xcode-select", "-p"], timeout=5).out.strip() if plat.which("xcode-select") else ""


def signing_team(ios_dir: str | None) -> str:
    for project in glob.glob(os.path.join(ios_dir or "", "*.xcodeproj", "project.pbxproj")):
        with open(project, encoding="utf-8", errors="replace") as file:
            match = re.search(r"DEVELOPMENT_TEAM\s*=\s*\"?([A-Z0-9]{10})\"?;", file.read())
        if match:
            return match.group(1)
    return ""


def requirements(framework: str | None, ios_dir: str | None = None, team: str | None = None) -> list[dict]:
    """What building for an iPhone needs, each with what to do when it's missing. Xcode must be installed, but it
    never has to be opened."""
    if not plat.MAC:
        return []
    found = []
    path = developer_dir()
    xcode = os.path.isdir("/Applications/Xcode.app") or ("Xcode" in path and path.endswith("Developer"))
    found.append({"key": "xcode", "name": "Xcode installed (stays closed)", "ok": xcode, "detail": path,
                  "hint": None if xcode else "Install Xcode from the App Store once; it never has to be opened."})
    selected = bool(path) and "CommandLineTools" not in path
    found.append({"key": "xcode-select", "name": "xcode-select points at Xcode", "ok": selected, "detail": path,
                  "hint": None if selected else "sudo xcode-select -s /Applications/Xcode.app/Contents/Developer"})
    if selected:
        version = plat.run(["xcodebuild", "-version"], timeout=20)
        license_ok = version.ok
        found.append({"key": "xcodebuild", "name": "xcodebuild (license accepted)", "ok": license_ok,
                      "detail": version.out.splitlines()[0] if version.ok and version.out else "",
                      "hint": None if license_ok else "sudo xcodebuild -license accept, then: xcodebuild -runFirstLaunch"})
    if framework in ("expo", "react-native"):
        pod = plat.which("pod")
        found.append({"key": "cocoapods", "name": "CocoaPods", "ok": bool(pod), "detail": pod or "",
                      "hint": None if pod else ("Expo installs it on the first run:ios, or: brew install cocoapods"
                                                 if framework == "expo" else "brew install cocoapods")})
    if framework == "flutter":
        flutter = plat.which("flutter")
        found.append({"key": "flutter", "name": "Flutter", "ok": bool(flutter), "detail": flutter or "",
                      "hint": None if flutter else "Install Flutter (brew install --cask flutter)."})
    team = team or signing_team(ios_dir)
    found.append({"key": "team", "name": "Signing team (for a real iPhone)", "ok": bool(team), "detail": team,
                  "hint": None if team else "Add your Apple ID once in Xcode → Settings → Accounts (a free Apple ID works: its builds "
                                            "run for 7 days) and pick it as the team; simulators need no team."})
    return found


def run_argv(framework: str, runner: list[str], udid: str, metro_running: bool = False) -> list[str]:
    """Build, install and open the app on an iPhone or a simulator with the app's own tool. Its Metro is reused when
    one already runs, instead of a second one fighting over port 8081."""
    if framework == "expo":
        return runner + ["expo", "run:ios", "--device", udid] + (["--no-bundler"] if metro_running else [])
    if framework == "react-native":
        return runner + ["react-native", "run-ios", "--udid", udid] + (["--no-packager"] if metro_running else [])
    if framework == "flutter":
        return [plat.which("flutter") or "flutter", "run", "-d", udid]
    raise ValueError(f"No iOS run command for {framework}")


def container(ios_dir: str) -> tuple[str, str]:
    """The workspace (CocoaPods projects) or else the project to build."""
    workspaces = sorted(glob.glob(os.path.join(ios_dir, "*.xcworkspace")))
    if workspaces:
        return "-workspace", workspaces[0]
    projects = sorted(glob.glob(os.path.join(ios_dir, "*.xcodeproj")))
    if projects:
        return "-project", projects[0]
    raise FileNotFoundError(f"No .xcworkspace or .xcodeproj in {ios_dir}")


def first_scheme(flag: str, path: str) -> str:
    result = plat.run(["xcodebuild", "-list", "-json", flag, path], timeout=60)
    try:
        data = json.loads(result.out)
    except ValueError:
        return ""
    info = data.get("workspace") or data.get("project") or {}
    schemes = info.get("schemes") or []
    name = os.path.splitext(os.path.basename(path))[0]
    return name if name in schemes else (schemes[0] if schemes else "")


def xcodebuild_argv(flag: str, path: str, scheme: str, udid: str, derived: str, simulator: bool) -> list[str]:
    argv = ["xcodebuild", flag, path, "-scheme", scheme, "-configuration", "Debug", "-destination", f"id={udid}",
            "-derivedDataPath", derived]
    if not simulator:
        # Lets Xcode make or renew the development certificate and profile for the signing team.
        argv.append("-allowProvisioningUpdates")
    return argv + ["build"]


def built_app(derived: str, simulator: bool) -> str | None:
    folder = "Debug-iphonesimulator" if simulator else "Debug-iphoneos"
    apps = sorted(glob.glob(os.path.join(derived, "Build", "Products", folder, "*.app")), key=os.path.getmtime, reverse=True)
    return apps[0] if apps else None


def bundle_id(app: str) -> str:
    with open(os.path.join(app, "Info.plist"), "rb") as file:
        return plistlib.load(file).get("CFBundleIdentifier", "")


def install_launch_argv(app: str, bundle: str, udid: str, simulator: bool) -> list[list[str]]:
    if simulator:
        return [["xcrun", "simctl", "install", udid, app], ["xcrun", "simctl", "launch", udid, bundle]]
    return [["xcrun", "devicectl", "device", "install", "app", "--device", udid, app],
            ["xcrun", "devicectl", "device", "process", "launch", "--device", udid, bundle]]


def build_native(ios_dir: str, udid: str, simulator: bool, derived: str, scheme: str | None = None) -> int:
    """A native Xcode app: xcodebuild, then install and open it with devicectl (iPhone) or simctl (simulator)."""
    flag, path = container(ios_dir)
    scheme = scheme or first_scheme(flag, path)
    if not scheme:
        print("No scheme found: set \"ios_scheme\" under \"mobile\" in the project's settings file.", flush=True)
        return 1
    argv = xcodebuild_argv(flag, path, scheme, udid, derived, simulator)
    print("== " + " ".join(argv), flush=True)
    code = subprocess.call(argv)
    if code != 0:
        return code
    app = built_app(derived, simulator)
    if not app:
        print("Built, but no .app was found in the build folder.", flush=True)
        return 1
    bundle = bundle_id(app)
    for step in install_launch_argv(app, bundle, udid, simulator):
        print("== " + " ".join(step), flush=True)
        code = subprocess.call(step)
        if code != 0:
            return code
    print(f"{bundle} is running on the {'simulator' if simulator else 'iPhone'}.", flush=True)
    return 0


# Real iPhones with libimobiledevice (Linux, Windows; also works on macOS) -----------------------------------------

def idevice_tools() -> bool:
    return bool(plat.which("idevice_id") and plat.which("ideviceinfo"))


def usb_iphones() -> list[dict]:
    """iPhones and iPads on USB. An untrusted one shows with a hint instead of its details."""
    if not idevice_tools():
        return []
    result = plat.run(["idevice_id", "-l"], timeout=8)
    phones = []
    for udid in (line.strip() for line in result.out.splitlines()):
        if not udid:
            continue
        info = plat.run(["ideviceinfo", "-u", udid, "-s"], timeout=8)
        values = dict(line.split(": ", 1) for line in info.out.splitlines() if ": " in line)
        details = plat.run(["ideviceinfo", "-u", udid, "-k", "DeviceName"], timeout=8)
        trusted = details.ok and bool(details.out.strip())
        phones.append({"udid": udid, "name": details.out.strip() if trusted else values.get("DeviceName", "iPhone"),
                       "model": values.get("ProductType", ""), "ios": values.get("ProductVersion", ""), "trusted": trusted,
                       "hint": None if trusted else "Unlock the iPhone and tap Trust (or run idevicepair pair)."})
    return phones


def uxplay_path() -> str | None:
    return plat.which("uxplay")


def receiver_name() -> str:
    """The name the iPhone's Screen Mirroring list shows: this computer's own name."""
    return (socket.gethostname().split(".")[0] or "This computer")[:40]


def uxplay_argv(name: str | None = None) -> list[str]:
    # -nh: the name without "@hostname", so it's easy to find in the iPhone's Screen Mirroring list.
    return [uxplay_path() or "uxplay", "-n", name or receiver_name(), "-nh"]


def uxplay_hint() -> str:
    if plat.LINUX:
        return f"sudo apt install uxplay (Debian, Ubuntu, Mint) — then the iPhone's Screen Mirroring shows “{receiver_name()}”."
    if plat.WINDOWS:
        return f"Build or download UxPlay for Windows and install Bonjour: {UXPLAY_WINDOWS}"
    return "On a Mac, use QuickTime (File → New Movie Recording → iPhone) or the Simulator."


def syslog_argv(udid: str, process: str | None = None) -> list[str]:
    argv = [plat.which("idevicesyslog") or "idevicesyslog", "-u", udid]
    if process:
        argv += ["-p", process]
    return argv


def idevice_hint() -> str:
    if plat.LINUX:
        return "sudo apt install libimobiledevice-utils usbmuxd"
    if plat.MAC:
        return "brew install libimobiledevice (optional: Xcode already sees iPhones)"
    return "Install Apple Devices (or iTunes) for the USB driver, then a libimobiledevice build for Windows."


def main(argv: list[str] | None = None) -> int:
    import argparse

    parser = argparse.ArgumentParser(prog="ervin_dev_tools.core.ios")
    sub = parser.add_subparsers(dest="command", required=True)
    native = sub.add_parser("build-native")
    native.add_argument("--dir", required=True)
    native.add_argument("--udid", required=True)
    native.add_argument("--derived", required=True)
    native.add_argument("--scheme", default=None)
    native.add_argument("--simulator", action="store_true")
    args = parser.parse_args(argv)
    plat.prepare_environment()
    try:
        return build_native(args.dir, args.udid, args.simulator, args.derived, args.scheme)
    except (OSError, ValueError) as error:
        print(f"Stopped: {error}", flush=True)
        return 1


if __name__ == "__main__":
    sys.exit(main())
