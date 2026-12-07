"""Android without Android Studio: phones and emulators over adb, the USB tunnels, the app, screenshots, logcat,
adb over Wi-Fi, the phone's screen on the desktop (scrcpy), emulators and their AVDs, and the SDK command-line tools.

Everything goes through the SDK's own `adb`, so there is one adb server: the tunnels a project script made stay
up when scrcpy or the panel talk to the phone. Downloads (scrcpy, the command-line tools) and the debug build run
as panel jobs through this module's command line (`python -m ervin_dev_tools.core.android …`), so their progress shows in
the log drawer and a slow network never blocks the page.

AVDs are plain files (NAME.ini and NAME.avd/config.ini), so an emulator can be made from an installed system image
without avdmanager. Nothing here writes outside the AVD folder, the SDK's cmdline-tools folder and the panel's tools
folder.
"""

from __future__ import annotations

import base64
import glob
import hashlib
import json
import os
import re
import shutil
import socket
import subprocess
import sys
import tarfile
import tempfile
import time
import ssl
import urllib.error
import urllib.request
import xml.etree.ElementTree as ET
import zipfile

from . import plat

EXE = ".exe" if plat.WINDOWS else ""
REPOSITORY_URLS = ("https://dl.google.com/android/repository/repository2-3.xml",
                   "https://dl.google.com/android/repository/repository2-1.xml")
REPOSITORY_BASE = "https://dl.google.com/android/repository/"
SCRCPY_RELEASE = "https://api.github.com/repos/Genymobile/scrcpy/releases/latest"
USER_AGENT = "android-tools-fetch"
AVD_NAME = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$")
SCREENS = {
    "phone": {"width": 1080, "height": 2400, "density": 420, "label": "Phone 1080×2400"},
    "light": {"width": 720, "height": 1600, "density": 320, "label": "Light 720×1600 (less memory and GPU)"},
}
STATE_HINTS = {
    "unauthorized": "Unlock the phone and tap Allow on “Allow USB debugging?”.",
    "offline": "The phone stopped answering: unplug it and plug it in again.",
    "no permissions": "No permission for this USB device: add a udev rule for Android phones (Linux) and plug it in again.",
    "authorizing": "Unlock the phone and tap Allow.",
    "connecting": "Connecting…",
    "recovery": "The phone is in recovery mode.",
    "bootloader": "The phone is in bootloader mode.",
}


# Tools ------------------------------------------------------------------------------------------------------------

def sdk() -> str:
    return plat.android_home()


def adb_path() -> str | None:
    """The SDK's adb first: one adb version for the tunnels, scrcpy and the panel."""
    own = os.path.join(sdk(), "platform-tools", "adb" + EXE)
    return own if os.path.isfile(own) else plat.which("adb")


def emulator_path() -> str | None:
    own = os.path.join(sdk(), "emulator", "emulator" + EXE)
    return own if os.path.isfile(own) else plat.which("emulator")


def sdkmanager_path() -> str | None:
    own = os.path.join(sdk(), "cmdline-tools", "latest", "bin", "sdkmanager" + (".bat" if plat.WINDOWS else ""))
    return own if os.path.isfile(own) else plat.which("sdkmanager")


def java_home() -> str | None:
    """The JDK for Gradle and sdkmanager: JAVA_HOME, Android Studio's own JDK, or a JDK installed the usual way on
    this system (Homebrew on macOS, Temurin or Microsoft's build on Windows)."""
    if os.environ.get("JAVA_HOME") and os.path.isdir(os.environ["JAVA_HOME"]):
        return os.environ["JAVA_HOME"]
    studio = plat.studio_jdk()
    if studio:
        return studio
    for candidate in jdk_candidates():
        if os.path.isfile(os.path.join(candidate, "bin", "java" + EXE)):
            return candidate
    return None


def jdk_candidates() -> list[str]:
    if plat.MAC:
        found = []
        for prefix in ("/opt/homebrew/opt", "/usr/local/opt"):
            for name in ("openjdk@17", "openjdk@21", "openjdk"):
                found.append(f"{prefix}/{name}/libexec/openjdk.jdk/Contents/Home")
        # macOS's own lookup of an installed JDK (Temurin, Zulu, Oracle).
        result = plat.run(["/usr/libexec/java_home"], timeout=5) if os.path.exists("/usr/libexec/java_home") else None
        if result is not None and result.ok and result.out.strip():
            found.append(result.out.strip())
        return found
    if plat.WINDOWS:
        roots = [os.environ.get("PROGRAMFILES", r"C:\Program Files")]
        found = []
        for root in roots:
            for vendor in ("Eclipse Adoptium", "Microsoft", "Java", "Zulu", "Amazon Corretto"):
                found += sorted(glob.glob(os.path.join(root, vendor, "jdk-*")), reverse=True)
        return found
    return sorted(glob.glob("/usr/lib/jvm/*"), reverse=True)


def java_path() -> str | None:
    home = java_home()
    if home and os.path.isfile(os.path.join(home, "bin", "java" + EXE)):
        return os.path.join(home, "bin", "java" + EXE)
    return plat.java_on_path()


def avd_home() -> str:
    if os.environ.get("ANDROID_AVD_HOME"):
        return os.environ["ANDROID_AVD_HOME"]
    if os.environ.get("ANDROID_USER_HOME"):
        return os.path.join(os.environ["ANDROID_USER_HOME"], "avd")
    if os.environ.get("ANDROID_EMULATOR_HOME"):
        return os.path.join(os.environ["ANDROID_EMULATOR_HOME"], "avd")
    return os.path.join(plat.HOME, ".android", "avd")


def adb(serial: str | None, *args: str, timeout: int = 8) -> plat.Result:
    path = adb_path()
    if not path:
        return plat.Result(127, "", "adb is not installed")
    return plat.run([path] + (["-s", serial] if serial else []) + list(args), timeout=timeout)


def adb_bytes(serial: str, *args: str, timeout: int = 15) -> bytes:
    """Binary output (a screenshot), which plat.run would decode as text."""
    path = adb_path()
    if not path:
        raise RuntimeError("adb is not installed")
    try:
        done = subprocess.run([path, "-s", serial] + list(args), capture_output=True, timeout=timeout, creationflags=plat.NO_WINDOW,
                              stdin=subprocess.DEVNULL)
    except subprocess.TimeoutExpired as error:
        raise RuntimeError("The device did not answer in time.") from error
    except OSError as error:
        raise RuntimeError(str(error)) from error
    if done.returncode != 0:
        raise RuntimeError(done.stderr.decode("utf-8", "replace").strip() or "adb failed")
    return done.stdout


def hypervisor() -> dict:
    """Can this computer run a fast (hardware-accelerated) emulator?"""
    if plat.MAC:
        return {"ok": True, "detail": "macOS Hypervisor.framework"}
    if plat.LINUX:
        if not os.path.exists("/dev/kvm"):
            return {"ok": False, "detail": "No /dev/kvm: turn on virtualization (SVM / VT-x) in the BIOS and load the kvm module."}
        if os.access("/dev/kvm", os.R_OK | os.W_OK):
            return {"ok": True, "detail": "KVM (/dev/kvm usable)"}
        return {"ok": False, "detail": "/dev/kvm exists but you can't use it: sudo usermod -aG kvm $USER, then sign in again."}
    emulator = emulator_path()
    if not emulator:
        return {"ok": False, "detail": "Install the emulator first to check acceleration."}
    result = plat.run([emulator, "-accel-check"], timeout=20)
    text = result.text
    ok = "is installed and usable" in text.lower()
    return {"ok": ok, "detail": text.splitlines()[-1] if text else "emulator -accel-check gave no answer",
            "hint": None if ok else "Turn on “Windows Hypervisor Platform” in Windows features (or install AEHD), and virtualization in the BIOS."}


# Devices ----------------------------------------------------------------------------------------------------------

def parse_devices(text: str) -> list[dict]:
    """`adb devices -l`: USB phones, phones over Wi-Fi and emulators, with their state."""
    devices = []
    for line in text.splitlines():
        line = line.strip()
        if not line or line.startswith(("List of devices", "*", "adb server", "error:")):
            continue
        parts = line.split()
        serial = parts[0]
        if "no permissions" in line:
            state, rest = "no permissions", []
        else:
            state, rest = (parts[1] if len(parts) > 1 else "unknown"), parts[2:]
        fields = dict(item.split(":", 1) for item in rest if ":" in item)
        if serial.startswith("emulator-"):
            kind = "emulator"
        elif ":" in serial or "._adb-tls-connect." in serial or "._adb._tcp" in serial:
            kind = "wifi"
        else:
            kind = "usb"
        devices.append({"serial": serial, "state": state, "kind": kind, "model": fields.get("model", "").replace("_", " "),
                        "product": fields.get("product", ""), "device": fields.get("device", ""),
                        "transport": fields.get("transport_id", ""), "hint": STATE_HINTS.get(state)})
    return devices


def devices() -> tuple[list[dict], str]:
    result = adb(None, "devices", "-l", timeout=10)
    if result.code == 127:
        return [], "adb is not installed"
    if not result.ok:
        return [], result.text[:300]
    return parse_devices(result.out), ""


INFO_SCRIPT = ("getprop ro.product.model; getprop ro.build.version.release; getprop ro.build.version.sdk; "
               "getprop sys.boot_completed; getprop ro.product.cpu.abi; getprop ro.product.manufacturer; "
               "dumpsys battery | grep -E '^ *level:'")


def parse_info(text: str) -> dict:
    lines = [line.strip() for line in text.replace("\r", "").split("\n")]
    lines += [""] * (7 - len(lines))
    battery = re.search(r"level:\s*(\d+)", "\n".join(lines[6:]))
    return {"model": lines[0], "android": lines[1], "sdk": lines[2], "booted": lines[3] == "1", "abi": lines[4],
            "manufacturer": lines[5], "battery": int(battery.group(1)) if battery else None}


def device_info(serial: str) -> dict:
    result = adb(serial, "shell", INFO_SCRIPT, timeout=8)
    return parse_info(result.out) if result.ok else {}


def parse_reverse(text: str) -> list[int]:
    """`adb reverse --list`: the device-side ports that go to the laptop ("UsbFfs tcp:8081 tcp:8081")."""
    ports = []
    for line in text.splitlines():
        match = re.search(r"tcp:(\d+)\s+tcp:\d+", line)
        if match:
            ports.append(int(match.group(1)))
    return sorted(set(ports))


def reverse_list(serial: str) -> list[int]:
    result = adb(serial, "reverse", "--list", timeout=6)
    return parse_reverse(result.out) if result.ok else []


def add_tunnels(serial: str, ports: list[int]) -> list[dict]:
    """The phone reaches each port as its own localhost, over the cable (or Wi-Fi adb)."""
    done = []
    for port in ports:
        result = adb(serial, "reverse", f"tcp:{int(port)}", f"tcp:{int(port)}", timeout=8)
        done.append({"port": int(port), "ok": result.ok, "error": "" if result.ok else result.text[:200]})
    return done


def remove_tunnels(serial: str, ports: list[int] | None = None) -> None:
    if ports is None:
        adb(serial, "reverse", "--remove-all", timeout=8)
        return
    for port in ports:
        adb(serial, "reverse", "--remove", f"tcp:{int(port)}", timeout=8)


def app_pid(serial: str, app_id: str) -> str | None:
    if not app_id:
        return None
    result = adb(serial, "shell", "pidof", app_id, timeout=6)
    pid = result.out.strip().split()[0] if result.ok and result.out.strip() else ""
    return pid if pid.isdigit() else None


def app_installed(serial: str, app_id: str) -> bool:
    if not app_id:
        return False
    result = adb(serial, "shell", "pm", "path", app_id, timeout=8)
    return result.ok and "package:" in result.out


def open_app(serial: str, app_id: str) -> plat.Result:
    """The app's launcher activity, whatever it is called (MainActivity is only Expo's and React Native's name)."""
    return adb(serial, "shell", "monkey", "-p", app_id, "-c", "android.intent.category.LAUNCHER", "1", timeout=15)


def stop_app(serial: str, app_id: str) -> plat.Result:
    return adb(serial, "shell", "am", "force-stop", app_id, timeout=8)


def dev_menu(serial: str) -> plat.Result:
    """KEYCODE_MENU: React Native's developer menu (Reload, Inspector…), same as shaking the phone."""
    return adb(serial, "shell", "input", "keyevent", "82", timeout=6)


def screenshot(serial: str) -> bytes:
    data = adb_bytes(serial, "exec-out", "screencap", "-p", timeout=20)
    if not data.startswith(b"\x89PNG"):
        raise RuntimeError("The device sent no picture (is the screen on?).")
    return data


def screenshot_data_url(serial: str) -> str:
    return "data:image/png;base64," + base64.b64encode(screenshot(serial)).decode("ascii")


def pictures_folder() -> str:
    """The user's Pictures folder (XDG on Linux), with a subfolder for screenshots taken from here."""
    base = os.path.join(plat.HOME, "Pictures")
    if plat.LINUX:
        found = plat.run(["xdg-user-dir", "PICTURES"], timeout=3).out.strip() if plat.which("xdg-user-dir") else ""
        if found and found != plat.HOME:
            base = found
    return os.path.join(base, "device-screenshots")


def save_screenshot(serial: str, name: str) -> str:
    folder = pictures_folder()
    os.makedirs(folder, exist_ok=True)
    safe = re.sub(r"[^A-Za-z0-9_.-]+", "-", name).strip("-") or "device"
    path = os.path.join(folder, f"{safe}-{time.strftime('%Y-%m-%d-%H%M%S')}.png")
    with open(path, "wb") as file:
        file.write(screenshot(serial))
    return path


def logcat_argv(serial: str, pid: str | None = None, react_native: bool = False) -> list[str]:
    """React Native apps: their JS log and crashes by tag, which keeps working when the app restarts. Others: the
    app's own process when it runs, else every warning."""
    argv = [adb_path() or "adb", "-s", serial, "logcat", "-v", "time"]
    if react_native:
        return argv + ["ReactNativeJS:V", "ReactNative:W", "Expo:V", "AndroidRuntime:E", "*:S"]
    if pid:
        return argv + [f"--pid={pid}"]
    return argv + ["*:W"]


def wifi_ip(serial: str) -> str | None:
    result = adb(serial, "shell", "ip", "-f", "inet", "addr", "show", "wlan0", timeout=6)
    match = re.search(r"inet (\d+\.\d+\.\d+\.\d+)/", result.out)
    if match:
        return match.group(1)
    result = adb(serial, "shell", "ip", "route", timeout=6)
    match = re.search(r"wlan\d.*src (\d+\.\d+\.\d+\.\d+)", result.out)
    return match.group(1) if match else None


def wifi_connect(serial: str) -> dict:
    """adb over Wi-Fi: the cable can go once this works. The phone and the laptop must be on the same network."""
    ip = wifi_ip(serial)
    if not ip:
        raise RuntimeError("The phone has no Wi-Fi address: turn Wi-Fi on, on the same network as this computer.")
    result = adb(serial, "tcpip", "5555", timeout=10)
    if not result.ok:
        raise RuntimeError(result.text[:300] or "adb tcpip failed")
    time.sleep(2)
    target = f"{ip}:5555"
    connected = adb(None, "connect", target, timeout=12)
    if "connected" not in connected.out:
        raise RuntimeError(connected.text[:300] or f"Could not connect to {target}")
    return {"target": target}


def wifi_disconnect(target: str) -> plat.Result:
    return adb(None, "disconnect", target, timeout=8)


# scrcpy -----------------------------------------------------------------------------------------------------------

def scrcpy_path(extra: str | None = None) -> str | None:
    """scrcpy from the project's setting (a file or its folder), the panel's tools folder or PATH."""
    name = "scrcpy" + EXE
    candidates = []
    if extra:
        candidates.append(extra if os.path.isfile(extra) else os.path.join(extra, name))
    candidates += sorted(glob.glob(os.path.join(plat.TOOLS, "scrcpy*", name)), reverse=True)
    for candidate in candidates:
        if os.path.isfile(candidate) and (plat.WINDOWS or os.access(candidate, os.X_OK)):
            return candidate
    return plat.which("scrcpy")


def scrcpy_argv(path: str, serial: str, kind: str, mode: str = "mirror", app_id: str = "", title: str = "Phone") -> list[str]:
    argv = [path, "-s", serial, "--no-audio", f"--window-title={title}"]
    if kind == "usb":
        # Only works while the phone is powered over USB.
        argv.append("--stay-awake")
    if mode == "app" and app_id:
        # The app alone on a second, virtual screen of the phone; the phone's own screen stays free.
        argv += ["--new-display", "--no-vd-system-decorations", f"--start-app={app_id}"]
    return argv


def scrcpy_env() -> dict:
    """scrcpy brings its own adb; the SDK's keeps one adb server, so the tunnels stay up."""
    path = adb_path()
    return {"ADB": path} if path else {}


def scrcpy_asset_name(assets: list[str]) -> str | None:
    """The release file for this computer: Linux x86_64 tarball, Windows 64-bit zip. macOS uses Homebrew."""
    machine = os.uname().machine.lower() if hasattr(os, "uname") else os.environ.get("PROCESSOR_ARCHITECTURE", "").lower()
    if plat.LINUX and machine in ("x86_64", "amd64"):
        pattern = r"^scrcpy-linux-x86_64-v[\d.]+\.tar\.gz$"
    elif plat.WINDOWS:
        pattern = r"^scrcpy-winarm64-v[\d.]+\.zip$" if "arm" in machine else r"^scrcpy-win64-v[\d.]+\.zip$"
    else:
        return None
    return next((name for name in assets if re.match(pattern, name)), None)


def scrcpy_install_hint() -> str:
    if plat.MAC:
        return "brew install scrcpy"
    if plat.LINUX:
        return "Download it here (official release, checked), or sudo apt install scrcpy"
    return "Download it here (official release, checked)."


# Emulators and AVDs -----------------------------------------------------------------------------------------------

def read_ini(path: str) -> dict:
    values = {}
    try:
        with open(path, encoding="utf-8", errors="replace") as file:
            for line in file:
                key, sep, value = line.partition("=")
                if sep and not line.lstrip().startswith("#"):
                    values[key.strip()] = value.strip()
    except OSError:
        pass
    return values


def write_ini(path: str, values: dict) -> None:
    with open(path, "w", encoding="utf-8") as file:
        for key, value in values.items():
            file.write(f"{key}={value}\n")


def list_avds() -> list[dict]:
    """Every AVD in the AVD folder, read from its files (no avdmanager)."""
    home = avd_home()
    avds = []
    for ini in sorted(glob.glob(os.path.join(home, "*.ini"))):
        name = os.path.basename(ini)[:-4]
        top = read_ini(ini)
        folder = top.get("path") or os.path.join(home, f"{name}.avd")
        if not os.path.isdir(folder) and top.get("path.rel"):
            folder = os.path.join(os.path.dirname(home), top["path.rel"])
        config = read_ini(os.path.join(folder, "config.ini"))
        api = (top.get("target") or config.get("target") or "").replace("android-", "")
        width, height = config.get("hw.lcd.width"), config.get("hw.lcd.height")
        avds.append({
            "name": name, "display": config.get("avd.ini.displayname") or name.replace("_", " "), "path": folder,
            "api": api, "ram": int(config["hw.ramSize"].rstrip("MmBb")) if config.get("hw.ramSize", "").rstrip("MmBb").isdigit() else None,
            "screen": f"{width}×{height}" if width and height else "", "density": config.get("hw.lcd.density", ""),
            "image": config.get("image.sysdir.1", ""), "tag": config.get("tag.display", ""), "abi": config.get("abi.type", ""),
            "play_store": config.get("PlayStore.enabled") == "true", "ok": os.path.isdir(folder),
            "size": None,
        })
    return avds


def emulator_name(serial: str) -> str:
    result = adb(serial, "emu", "avd", "name", timeout=5)
    first = result.out.strip().splitlines()[0].strip() if result.ok and result.out.strip() else ""
    return "" if first == "OK" else first


def emulator_argv(name: str, light: bool = True, ram: int | None = None, cold: bool = False, wipe: bool = False) -> list[str]:
    path = emulator_path()
    if not path:
        raise RuntimeError("The Android emulator is not installed (sdkmanager --install emulator).")
    argv = [path, "-avd", name, "-no-boot-anim", "-gpu", "auto"]
    if light:
        argv += ["-memory", str(ram or 2048), "-cores", "2", "-no-audio"]
    elif ram:
        argv += ["-memory", str(ram)]
    if cold:
        argv.append("-no-snapshot-load")
    if wipe:
        argv.append("-wipe-data")
    return argv


def emulator_memory_cap(ram: int) -> tuple[str, str]:
    """Measured: a 2048 MB emulator uses about 3.5 GB (its RAM, qemu and the GPU). Above RAM + 2 GB it slows down,
    above RAM + 3.5 GB it is stopped, instead of the desktop."""
    return f"{ram + 2048}M", f"{ram + 3584}M"


RAM_RAISED = re.compile(r"Increasing RAM size to (\d+)\s*MB", re.I)
RAM_SUGGESTED = re.compile(r"Suggested minimum system RAM to run avd '([^']*)' is (\d+)\s*MiB \(available: (\d+)\s*MiB\)", re.I)
LOW_MEMORY_FREE_MB = 5120


def parse_emulator_log(text: str) -> dict:
    """What the emulator says about memory when it starts: an Android image may raise the RAM it was given (Android
    16+ images run with 4 GB whatever -memory says) and warn that the computer has less than it would like."""
    found = {"ram": None, "suggested": None, "available": None, "notes": []}
    raised = RAM_RAISED.search(text)
    if raised:
        found["ram"] = int(raised.group(1))
        found["notes"].append(f"Runs with {found['ram']} MB: this Android image raises the memory it was given.")
    suggested = RAM_SUGGESTED.search(text)
    if suggested:
        found["suggested"], found["available"] = int(suggested.group(2)), int(suggested.group(3))
        found["notes"].append(f"The emulator suggests a computer with {found['suggested'] / 1024:.0f} GB of memory for this image; "
                              f"this one has {found['available'] / 1024:.1f} GB. It runs, but slower and with more swap.")
    return found


def _ram_file() -> str:
    return os.path.join(plat.CACHE, "emulator-ram.json")


def remembered_ram() -> dict:
    """RAM each system image really ran with, learned from earlier starts: {image folder: MB}."""
    try:
        with open(_ram_file(), encoding="utf-8") as file:
            data = json.load(file)
            return data if isinstance(data, dict) else {}
    except (OSError, ValueError):
        return {}


def remember_ram(image: str, ram: int) -> None:
    if not image or not ram:
        return
    data = remembered_ram()
    key = image.replace("\\", "/").rstrip("/")
    if data.get(key) == ram:
        return
    data[key] = ram
    os.makedirs(plat.CACHE, exist_ok=True)
    with open(_ram_file(), "w", encoding="utf-8") as file:
        json.dump(data, file, indent=1)


def forced_ram(image: str) -> int | None:
    return remembered_ram().get((image or "").replace("\\", "/").rstrip("/"))


def host_abi() -> str:
    machine = (os.uname().machine if hasattr(os, "uname") else os.environ.get("PROCESSOR_ARCHITECTURE", "")).lower()
    return "arm64-v8a" if machine in ("arm64", "aarch64") else "x86_64"


def recommended_package() -> str:
    """A light image: Android 15 with Google APIs but no Play Store, for this computer's CPU. It runs in 2 GB."""
    return f"system-images;android-35;google_apis;{host_abi()}"


def api_number(api: str) -> float:
    try:
        return float(str(api).split("-")[0])
    except ValueError:
        return 0.0


def image_notes(image: dict) -> dict:
    """Light or heavy, and why, for the New emulator list."""
    api = api_number(image["api"])
    forced = forced_ram(image["relative"])
    light = 34 <= api < 36 and image["tag"] == "google_apis" and image["abi"] == host_abi() and not (forced and forced > 2048)
    notes = []
    if forced and forced > 2048:
        notes.append(f"runs with {forced} MB")
    elif api >= 36:
        notes.append("newer images may raise RAM to 4 GB")
    if "playstore" in image["tag"]:
        notes.append("Play Store: heavier")
    if image["abi"] != host_abi() and not image["abi"].startswith(host_abi().split("-")[0]):
        notes.append("other CPU type: very slow")
    return {"light": light, "forced_ram": forced, "notes": notes}


def system_images() -> list[dict]:
    images = []
    for folder in sorted(glob.glob(os.path.join(sdk(), "system-images", "*", "*", "*"))):
        props = read_ini(os.path.join(folder, "source.properties"))
        if not props and not os.path.exists(os.path.join(folder, "system.img")):
            continue
        parts = folder.replace("\\", "/").split("/")[-3:]
        api = props.get("AndroidVersion.ApiLevel") or parts[0].replace("android-", "")
        images.append({
            "dir": folder, "relative": os.path.join("system-images", *parts) + os.sep, "api": api,
            "tag": props.get("SystemImage.TagId") or parts[1], "tag_display": props.get("SystemImage.TagDisplay") or parts[1],
            "abi": props.get("SystemImage.Abi") or parts[2], "package": "system-images;" + ";".join(parts),
            "label": f"Android API {api} · {props.get('SystemImage.TagDisplay') or parts[1]} · {props.get('SystemImage.Abi') or parts[2]}",
        })
    for image in images:
        image.update(image_notes(image))
    # Light ones first, then the newest.
    images.sort(key=lambda i: (not i["light"], -api_number(i["api"])))
    return images


def avd_config(name: str, image: dict, ram: int = 2048, screen: str = "phone", cores: int = 2) -> tuple[dict, dict]:
    """The two files avdmanager would write, with light defaults."""
    size = SCREENS.get(screen, SCREENS["phone"])
    home = avd_home()
    folder = os.path.join(home, f"{name}.avd")
    target = f"android-{image['api']}"
    top = {"avd.ini.encoding": "UTF-8", "path": folder, "path.rel": f"avd{os.sep}{name}.avd", "target": target}
    play = "playstore" in image["tag"]
    config = {
        "AvdId": name, "avd.ini.displayname": name.replace("_", " "), "avd.ini.encoding": "UTF-8",
        "PlayStore.enabled": "true" if play else "false", "abi.type": image["abi"],
        "hw.cpu.arch": "arm64" if image["abi"].startswith("arm64") else ("x86_64" if image["abi"] == "x86_64" else image["abi"]),
        "hw.cpu.ncore": str(cores), "hw.ramSize": str(ram), "vm.heapSize": "256",
        "hw.lcd.width": str(size["width"]), "hw.lcd.height": str(size["height"]), "hw.lcd.density": str(size["density"]),
        "hw.gpu.enabled": "yes", "hw.gpu.mode": "auto", "hw.keyboard": "yes", "hw.mainKeys": "no", "hw.dPad": "no",
        "hw.trackBall": "no", "hw.battery": "yes", "hw.accelerometer": "yes", "hw.gps": "yes", "hw.audioInput": "no",
        "hw.camera.back": "emulated", "hw.camera.front": "none", "hw.sdCard": "no", "hw.initialOrientation": "portrait",
        "disk.dataPartition.size": "6G", "fastboot.forceColdBoot": "no", "fastboot.forceFastBoot": "yes",
        "image.sysdir.1": image["relative"], "tag.id": image["tag"], "tag.ids": image["tag"],
        "tag.display": image["tag_display"], "tag.displaynames": image["tag_display"], "target": target,
        "showDeviceFrame": "no", "runtime.network.latency": "none", "runtime.network.speed": "full",
    }
    return top, config


def create_avd(name: str, image_dir: str, ram: int = 2048, screen: str = "phone") -> dict:
    if not AVD_NAME.match(name or ""):
        raise ValueError("Use letters, digits, dot, dash or underscore for the name (no spaces).")
    home = avd_home()
    if os.path.exists(os.path.join(home, f"{name}.ini")) or os.path.exists(os.path.join(home, f"{name}.avd")):
        raise ValueError(f"An emulator called {name} already exists.")
    image = next((i for i in system_images() if os.path.normcase(i["dir"]) == os.path.normcase(image_dir)), None)
    if not image:
        raise ValueError("That system image is not installed.")
    if not 1024 <= int(ram) <= 16384:
        raise ValueError("Memory must be between 1024 and 16384 MB.")
    top, config = avd_config(name, image, int(ram), screen)
    os.makedirs(os.path.join(home, f"{name}.avd"), exist_ok=False)
    write_ini(os.path.join(home, f"{name}.avd", "config.ini"), config)
    write_ini(os.path.join(home, f"{name}.ini"), top)
    return {"name": name, "path": top["path"]}


def delete_avd(name: str) -> None:
    home = avd_home()
    if not AVD_NAME.match(name or "") or not os.path.exists(os.path.join(home, f"{name}.ini")):
        raise ValueError(f"No emulator called {name}.")
    folder = read_ini(os.path.join(home, f"{name}.ini")).get("path") or os.path.join(home, f"{name}.avd")
    # Only ever inside the AVD folder, whatever the .ini says.
    if os.path.isdir(folder) and os.path.normcase(os.path.realpath(folder)).startswith(os.path.normcase(os.path.realpath(home)) + os.sep):
        shutil.rmtree(folder)
    elif os.path.isdir(os.path.join(home, f"{name}.avd")):
        shutil.rmtree(os.path.join(home, f"{name}.avd"))
    os.remove(os.path.join(home, f"{name}.ini"))


# Downloads (run as jobs: python -m ervin_dev_tools.core.android …) -------------------------------------------------------

def _open(request, timeout: int):
    """urlopen that also works on python.org's macOS Python before its "Install Certificates" step: that Python has
    no certificates of its own, so a failed check is tried once more with macOS's own list."""
    try:
        return urllib.request.urlopen(request, timeout=timeout)
    except urllib.error.URLError as error:
        if not (plat.MAC and isinstance(error.reason, ssl.SSLCertVerificationError) and os.path.exists("/etc/ssl/cert.pem")):
            raise
        return urllib.request.urlopen(request, timeout=timeout, context=ssl.create_default_context(cafile="/etc/ssl/cert.pem"))


def http_get(url: str, timeout: int = 60) -> bytes:
    request = urllib.request.Request(url, headers={"User-Agent": USER_AGENT})
    with _open(request, timeout) as response:
        return response.read()


def download(url: str, target: str, label: str) -> None:
    """A file with progress lines for the log drawer."""
    request = urllib.request.Request(url, headers={"User-Agent": USER_AGENT})
    with _open(request, 60) as response, open(target, "wb") as file:
        total = int(response.headers.get("Content-Length") or 0)
        done, shown = 0, -10
        while True:
            chunk = response.read(256 * 1024)
            if not chunk:
                break
            file.write(chunk)
            done += len(chunk)
            if total and done * 100 // total >= shown + 10:
                shown = done * 100 // total
                print(f"  {label}: {shown}% of {total / 1048576:.0f} MB", flush=True)
    print(f"  {label}: downloaded ({done / 1048576:.1f} MB)", flush=True)


def file_hash(path: str, algorithm: str) -> str:
    digest = hashlib.new(algorithm)
    with open(path, "rb") as file:
        for chunk in iter(lambda: file.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def _inside(base: str, name: str) -> bool:
    target = os.path.realpath(os.path.join(base, name))
    return target == os.path.realpath(base) or target.startswith(os.path.realpath(base) + os.sep)


def extract(archive: str, target: str) -> None:
    """Unpack a .zip or .tar.gz, refusing paths that would land outside `target`, keeping executable bits."""
    if archive.endswith(".zip"):
        with zipfile.ZipFile(archive) as zipped:
            for member in zipped.infolist():
                if not _inside(target, member.filename):
                    raise RuntimeError(f"Unsafe path in the archive: {member.filename}")
                zipped.extract(member, target)
                mode = member.external_attr >> 16
                if mode and not plat.WINDOWS and not member.is_dir():
                    os.chmod(os.path.join(target, member.filename), mode & 0o777)
        return
    with tarfile.open(archive) as tarred:
        for member in tarred.getmembers():
            if not _inside(target, member.name) or member.issym() and not _inside(target, os.path.join(os.path.dirname(member.name), member.linkname)):
                raise RuntimeError(f"Unsafe path in the archive: {member.name}")
            if member.isdev():
                raise RuntimeError(f"Device file in the archive: {member.name}")
        if hasattr(tarfile, "data_filter"):
            tarred.extractall(target, filter="data")
        else:
            tarred.extractall(target)  # noqa: S202 - every member was checked above


def parse_sha256sums(text: str) -> dict:
    sums = {}
    for line in text.splitlines():
        parts = line.strip().split()
        if len(parts) == 2 and re.fullmatch(r"[0-9a-f]{64}", parts[0]):
            sums[parts[1].lstrip("*")] = parts[0]
    return sums


def get_scrcpy(tools: str | None = None) -> str:
    """The latest official scrcpy release for this computer, its SHA-256 checked against the release's own list."""
    tools = tools or plat.TOOLS
    print("Asking GitHub for the latest scrcpy release…", flush=True)
    release = json.loads(http_get(SCRCPY_RELEASE, timeout=30))
    assets = {asset["name"]: asset["browser_download_url"] for asset in release.get("assets", [])}
    name = scrcpy_asset_name(list(assets))
    if not name:
        raise RuntimeError("No official scrcpy build for this computer. " + scrcpy_install_hint())
    sums_name = next((n for n in assets if n.upper().startswith("SHA256SUMS")), None)
    if not sums_name:
        raise RuntimeError("The release has no SHA256SUMS file to check the download against.")
    sums = parse_sha256sums(http_get(assets[sums_name], timeout=30).decode("utf-8", "replace"))
    if name not in sums:
        raise RuntimeError(f"{name} is not in the release's SHA256SUMS.")
    os.makedirs(tools, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=tools) as temporary:
        archive = os.path.join(temporary, name)
        print(f"Downloading {name} ({release.get('tag_name', '')})", flush=True)
        download(assets[name], archive, name)
        got = file_hash(archive, "sha256")
        if got != sums[name]:
            raise RuntimeError(f"Checksum mismatch for {name}: expected {sums[name]}, got {got}. Nothing was installed.")
        print("  SHA-256 matches the release.", flush=True)
        unpacked = os.path.join(temporary, "unpacked")
        os.makedirs(unpacked)
        extract(archive, unpacked)
        for entry in os.listdir(unpacked):
            source, destination = os.path.join(unpacked, entry), os.path.join(tools, entry)
            if os.path.exists(destination):
                shutil.rmtree(destination) if os.path.isdir(destination) else os.remove(destination)
            shutil.move(source, destination)
    found = sorted(glob.glob(os.path.join(tools, "scrcpy*", "scrcpy" + EXE)), reverse=True)
    if not found:
        raise RuntimeError("Unpacked, but no scrcpy program was found in it.")
    print(f"scrcpy is ready: {found[0]}", flush=True)
    return found[0]


def host_os() -> str:
    return "macosx" if plat.MAC else ("windows" if plat.WINDOWS else "linux")


def _local(tag: str) -> str:
    return tag.rsplit("}", 1)[-1]


def parse_repository(xml_text: str | bytes, package: str = "cmdline-tools;latest", os_name: str | None = None) -> dict | None:
    """The archive of `package` for this computer in Google's SDK repository XML: {url, sha1, size, version}."""
    os_name = os_name or host_os()
    root = ET.fromstring(xml_text)
    for remote in root.iter():
        if _local(remote.tag) != "remotePackage" or remote.get("path") != package:
            continue
        if any(_local(child.tag) == "channelRef" and child.get("ref") not in (None, "channel-0") for child in remote):
            continue
        revision = next((child for child in remote if _local(child.tag) == "revision"), None)
        version = ".".join(part.text or "" for part in (revision if revision is not None else []) if _local(part.tag) in ("major", "minor", "micro"))
        for archive in remote.iter():
            if _local(archive.tag) != "archive":
                continue
            values = {_local(el.tag): el for el in archive.iter()}
            host = values.get("host-os")
            if host is not None and (host.text or "").strip() != os_name:
                continue
            complete = values.get("complete")
            if complete is None:
                continue
            parts = {_local(el.tag): el for el in complete}
            checksum = parts.get("checksum")
            if parts.get("url") is None or checksum is None:
                continue
            return {"url": REPOSITORY_BASE + parts["url"].text.strip(), "sha1": checksum.text.strip().lower(),
                    "type": checksum.get("type", "sha1"), "size": int(parts["size"].text) if parts.get("size") is not None else 0,
                    "version": version}
    return None


def get_cmdline_tools(sdk_dir: str | None = None) -> str:
    """Google's SDK command-line tools (sdkmanager, avdmanager) into the SDK, so Android Studio isn't needed to
    install or update system images, the emulator or platform-tools."""
    sdk_dir = sdk_dir or sdk()
    found = None
    for url in REPOSITORY_URLS:
        try:
            print(f"Reading {url}", flush=True)
            found = parse_repository(http_get(url, timeout=60))
        except (OSError, ET.ParseError) as error:
            print(f"  could not read it: {error}", flush=True)
            continue
        if found:
            break
    if not found:
        raise RuntimeError("Google's SDK list has no command-line tools for this computer.")
    os.makedirs(os.path.join(sdk_dir, "cmdline-tools"), exist_ok=True)
    with tempfile.TemporaryDirectory(dir=os.path.join(sdk_dir, "cmdline-tools")) as temporary:
        archive = os.path.join(temporary, os.path.basename(found["url"]))
        print(f"Downloading command-line tools {found['version']}", flush=True)
        download(found["url"], archive, os.path.basename(found["url"]))
        got = file_hash(archive, found["type"] if found["type"] in ("sha1", "sha256") else "sha1")
        if got != found["sha1"]:
            raise RuntimeError(f"Checksum mismatch: expected {found['sha1']}, got {got}. Nothing was installed.")
        print(f"  {found['type'].upper()} matches Google's list.", flush=True)
        unpacked = os.path.join(temporary, "unpacked")
        extract(archive, unpacked)
        source = os.path.join(unpacked, "cmdline-tools")
        if not os.path.isdir(source):
            raise RuntimeError("The archive has no cmdline-tools folder.")
        latest = os.path.join(sdk_dir, "cmdline-tools", "latest")
        if os.path.exists(latest):
            shutil.rmtree(latest)
        shutil.move(source, latest)
    tool = os.path.join(latest, "bin", "sdkmanager" + (".bat" if plat.WINDOWS else ""))
    print(f"Command-line tools are ready: {tool}", flush=True)
    if not java_path():
        print("Note: sdkmanager needs Java 17 or newer (e.g. sudo apt install openjdk-21-jdk-headless, brew install openjdk, or Temurin).", flush=True)
    return tool


# Debug build (run as a job) ---------------------------------------------------------------------------------------

def git_clean(folder: str, name: str) -> bool:
    if not plat.which("git"):
        return False
    tracked = plat.run(["git", "--no-optional-locks", "ls-files", "--error-unmatch", name], cwd=folder, timeout=8)
    return tracked.ok and plat.run(["git", "--no-optional-locks", "diff", "--quiet", "--", name], cwd=folder, timeout=8).ok


def prebuild_argv(runner: list[str]) -> list[str]:
    return runner + ["expo", "prebuild", "--platform", "android", "--no-install"]


def gradle_argv(android_dir: str, framework: str, abi: str | None, light: bool) -> list[str]:
    """gradlew (gradlew.bat on Windows) :app:installDebug, capped in light mode and built for one CPU architecture."""
    gradlew = os.path.join(android_dir, "gradlew.bat" if plat.WINDOWS else "gradlew")
    workers = max(2, min(6, plat.cpu_count() // 2)) if light else plat.cpu_count()
    argv = [gradlew, ":app:installDebug", f"--max-workers={workers}", "-Dorg.gradle.jvmargs=-Xmx4g -XX:MaxMetaspaceSize=1g"]
    if light:
        # The Gradle daemon holds a few GB; let it go after ten idle minutes instead of three hours.
        argv.append("-Dorg.gradle.daemon.idletimeout=600000")
    if framework in ("expo", "react-native") and abi:
        # One CPU architecture instead of four: a much shorter native build.
        argv.append(f"-PreactNativeArchitectures={abi}")
    return argv


def build(app_dir: str, framework: str, runner: list[str], serial: str | None, light: bool = True) -> int:
    """Prebuild when an Expo app has no android/ folder yet, then gradlew :app:installDebug on the chosen device.
    The same on Linux, macOS and Windows: only the wrapper's name and the JDK's place differ."""
    android_dir = app_dir if framework == "android" else os.path.join(app_dir, "android")
    env = dict(os.environ)
    if serial:
        env["ANDROID_SERIAL"] = serial
    if java_home():
        env["JAVA_HOME"] = java_home()
    if framework == "expo" and not os.path.isdir(android_dir):
        # Prebuild writes android.package into app.json; keep that out of a clean tracked file so pulls stay clean.
        clean = git_clean(app_dir, "app.json")
        print("== expo prebuild (first build: makes the android/ folder)", flush=True)
        code = subprocess.call(prebuild_argv(runner), cwd=app_dir, env={**env, "CI": "1"})
        if clean:
            plat.run(["git", "restore", "app.json"], cwd=app_dir, timeout=10)
        if code != 0:
            return code
    abi = adb(serial, "shell", "getprop", "ro.product.cpu.abi", timeout=6).out.strip() if serial else None
    argv = gradle_argv(android_dir, framework, abi, light)
    gradlew = argv[0]
    if not os.path.isfile(gradlew):
        print(f"No Gradle wrapper in {android_dir}", flush=True)
        return 1
    if not plat.WINDOWS and not os.access(gradlew, os.X_OK):
        os.chmod(gradlew, 0o755)
    if not java_home() and not plat.java_on_path():
        print("No Java found: install a JDK 17+ (see Tools) or set JAVA_HOME.", flush=True)
        return 1
    print("== " + " ".join(os.path.basename(a) if i == 0 else a for i, a in enumerate(argv)), flush=True)
    return subprocess.call(argv, cwd=android_dir, env=env)


def lan_ip() -> str | None:
    """This computer's address on the local network (a UDP socket is only pointed at a public address; nothing is sent)."""
    try:
        with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as sock:
            sock.connect(("192.0.2.1", 9))
            address = sock.getsockname()[0]
            return None if address.startswith("127.") else address
    except OSError:
        return None


def main(argv: list[str] | None = None) -> int:
    import argparse

    parser = argparse.ArgumentParser(prog="ervin_dev_tools.core.android")
    sub = parser.add_subparsers(dest="command", required=True)
    sub.add_parser("get-scrcpy")
    tools = sub.add_parser("get-cmdline-tools")
    tools.add_argument("--sdk", default=None)
    built = sub.add_parser("build")
    built.add_argument("--dir", required=True)
    built.add_argument("--framework", required=True)
    built.add_argument("--serial", default=None)
    built.add_argument("--light", action="store_true")
    built.add_argument("runner", nargs="*")
    args = parser.parse_args(argv)
    plat.prepare_environment()
    try:
        if args.command == "get-scrcpy":
            get_scrcpy()
        elif args.command == "get-cmdline-tools":
            get_cmdline_tools(args.sdk)
        elif args.command == "build":
            return build(args.dir, args.framework, args.runner, args.serial, args.light)
    except (RuntimeError, OSError, ValueError) as error:
        print(f"Stopped: {error}", flush=True)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
