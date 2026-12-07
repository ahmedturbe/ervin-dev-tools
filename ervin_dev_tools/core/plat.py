"""Everything that differs between Linux, macOS and Windows: where files go, how a command runs without a console
window popping up, finding tools that are not on PATH when the panel starts from a launcher, opening a link, a
folder or a terminal, and checking or stopping a process.

Only the Python standard library is used, so the panel runs on any Python 3.9+ without installing packages.
"""

from __future__ import annotations

import glob
import os
import platform
import re
import shlex
import shutil
import signal
import subprocess
import sys
import webbrowser
from typing import NamedTuple

SYSTEM = platform.system()
LINUX = SYSTEM == "Linux"
MAC = SYSTEM == "Darwin"
WINDOWS = SYSTEM == "Windows"
HOME = os.path.expanduser("~")


def _dir(windows_env: str, xdg_env: str, xdg_default: str) -> str:
    if WINDOWS:
        base = os.environ.get(windows_env) or os.path.join(HOME, "AppData", "Local")
        return os.path.join(base, "ervin-dev-tools")
    return os.path.join(os.environ.get(xdg_env) or os.path.join(HOME, xdg_default), "ervin-dev-tools")


CONFIG = _dir("APPDATA", "XDG_CONFIG_HOME", ".config")
CACHE = _dir("LOCALAPPDATA", "XDG_CACHE_HOME", ".cache")
DATA = _dir("LOCALAPPDATA", "XDG_DATA_HOME", os.path.join(".local", "share"))
TOOLS = os.path.join(DATA, "tools")

# On Windows every console program started from pythonw would flash a black window without this.
NO_WINDOW = getattr(subprocess, "CREATE_NO_WINDOW", 0)
NEW_GROUP = getattr(subprocess, "CREATE_NEW_PROCESS_GROUP", 0)
DETACHED = getattr(subprocess, "DETACHED_PROCESS", 0)
BELOW_NORMAL = getattr(subprocess, "BELOW_NORMAL_PRIORITY_CLASS", 0)


class Result(NamedTuple):
    code: int
    out: str
    err: str

    @property
    def ok(self) -> bool:
        return self.code == 0

    @property
    def text(self) -> str:
        return (self.out + ("\n" if self.out and self.err else "") + self.err).strip()


def run(argv, cwd=None, timeout=10, input_text=None, env=None) -> Result:
    """A short command: exit code, stdout and stderr. A command that can't start or runs too long gives code 127
    or 124 instead of an exception, so a missing tool shows as "not installed" rather than a crash."""
    try:
        done = subprocess.run(
            argv, cwd=cwd, capture_output=True, timeout=timeout, input=input_text, env=env,
            text=True, encoding="utf-8", errors="replace", creationflags=NO_WINDOW,
            stdin=None if input_text is not None else subprocess.DEVNULL,
        )
        return Result(done.returncode, done.stdout or "", done.stderr or "")
    except subprocess.TimeoutExpired:
        return Result(124, "", f"{os.path.basename(str(argv[0]))} did not answer within {timeout} s")
    except OSError as error:
        return Result(127, "", str(error))


# Finding tools ----------------------------------------------------------------------------------------------------

def android_home() -> str:
    """The Android SDK: ANDROID_HOME / ANDROID_SDK_ROOT, or where Android Studio and the command-line tools put it."""
    for name in ("ANDROID_HOME", "ANDROID_SDK_ROOT"):
        if os.environ.get(name) and os.path.isdir(os.environ[name]):
            return os.environ[name]
    if WINDOWS:
        return os.path.join(os.environ.get("LOCALAPPDATA", os.path.join(HOME, "AppData", "Local")), "Android", "Sdk")
    if MAC:
        return os.path.join(HOME, "Library", "Android", "sdk")
    return os.path.join(HOME, "Android", "Sdk")


def studio_jdk() -> str | None:
    """Android Studio's own JDK, the only Java on many laptops. Used for Gradle and sdkmanager when JAVA_HOME is unset."""
    candidates = {
        "Linux": [os.path.join(HOME, "android-studio", "jbr"), "/opt/android-studio/jbr", "/snap/android-studio/current/jbr"],
        "Darwin": ["/Applications/Android Studio.app/Contents/jbr/Contents/Home"],
        "Windows": [r"C:\Program Files\Android\Android Studio\jbr"],
    }.get(SYSTEM, [])
    return next((path for path in candidates if os.path.isdir(path)), None)


def _extra_path() -> list[str]:
    sdk = android_home()
    paths = [
        os.path.join(sdk, "platform-tools"),
        os.path.join(sdk, "emulator"),
        os.path.join(sdk, "cmdline-tools", "latest", "bin"),
        os.path.join(HOME, ".bun", "bin"),
        os.path.join(HOME, ".local", "bin"),
        os.path.join(HOME, ".cargo", "bin"),
        os.path.join(HOME, ".volta", "bin"),
        os.path.join(HOME, ".config", "composer", "vendor", "bin"),
    ]
    paths += sorted(glob.glob(os.path.join(TOOLS, "*")))
    # nvm's default Node: a launcher doesn't read ~/.bashrc, where nvm puts it on PATH.
    paths += nvm_default_bin()
    if MAC:
        # A launcher from Finder or the Dock gets only /usr/bin:/bin:/usr/sbin:/sbin.
        paths += ["/opt/homebrew/bin", "/opt/homebrew/sbin", "/usr/local/bin", os.path.join(HOME, ".docker", "bin"),
                  os.path.join(HOME, ".orbstack", "bin"), os.path.join(HOME, ".rd", "bin"), "/opt/podman/bin",
                  "/Applications/Docker.app/Contents/Resources/bin"]
    if LINUX:
        paths += [os.path.join(HOME, ".rd", "bin"), "/home/linuxbrew/.linuxbrew/bin"]
    if WINDOWS:
        appdata = os.environ.get("APPDATA", "")
        paths += [os.path.join(appdata, "npm"), r"C:\Program Files\Docker\Docker\resources\bin",
                  r"C:\Program Files\RedHat\Podman", r"C:\Program Files\Git\cmd"]
    return [path for path in paths if os.path.isdir(path)]


def _version_key(path: str) -> tuple:
    return tuple(int(part) for part in re.findall(r"\d+", os.path.basename(os.path.dirname(path))))


def nvm_default_bin() -> list[str]:
    """The bin folder of nvm's default Node. The alias may name a version ("22", "v22.11.0"), the newest one
    ("node", "stable") or another alias ("lts/*", "lts/jod"), which nvm keeps as files next to it."""
    root = os.path.join(HOME, ".nvm")
    alias_dir = os.path.join(root, "alias")
    wanted, hops = "default", 0
    while hops < 6 and os.path.isfile(os.path.join(alias_dir, wanted)):
        try:
            with open(os.path.join(alias_dir, wanted), encoding="utf-8") as file:
                wanted = file.read().strip()
        except OSError:
            return []
        hops += 1
    if hops == 0 or not wanted:
        return []
    versions = os.path.join(root, "versions", "node")
    if wanted in ("node", "stable", "current"):
        pattern = "v*"
    else:
        pattern = "v" + wanted.lstrip("v")
        pattern += "*" if pattern.count(".") < 2 else ""
    found = sorted(glob.glob(os.path.join(versions, pattern, "bin")), key=_version_key)
    if pattern.endswith("*") and pattern != "v*":
        # "v2*" must not pick v20 for "2": only the same major (and minor) count
        prefix = pattern[:-1]
        found = [p for p in found if re.match(re.escape(prefix) + r"(\.|$)", os.path.basename(os.path.dirname(p)))]
    return found[-1:]


def prepare_environment() -> None:
    """Called once at start: PATH gets the SDK, bun, nvm's Node and Homebrew, so everything the panel starts finds
    them too. JAVA_HOME falls back to Android Studio's JDK, ANDROID_HOME to the default SDK folder."""
    if WINDOWS:
        os.environ.setdefault("WSL_UTF8", "1")  # wsl.exe's own messages are UTF-16 otherwise
    current = os.environ.get("PATH", "").split(os.pathsep)
    os.environ["PATH"] = os.pathsep.join([p for p in _extra_path() if p not in current] + current)
    if not os.environ.get("ANDROID_HOME") and os.path.isdir(android_home()):
        os.environ["ANDROID_HOME"] = android_home()
    if not os.environ.get("JAVA_HOME") and not java_on_path():
        jdk = studio_jdk()
        if jdk:
            os.environ["JAVA_HOME"] = jdk
            os.environ["PATH"] = os.path.join(jdk, "bin") + os.pathsep + os.environ["PATH"]


def which(name: str) -> str | None:
    return shutil.which(name)


def git_bash() -> str | None:
    """bash on Windows: Git for Windows' own. C:\\Windows\\System32\\bash.exe is WSL's, which can't open a C:\\ path."""
    roots = [os.environ.get(name, "") for name in ("PROGRAMFILES", "PROGRAMW6432", "LOCALAPPDATA")]
    for root in roots:
        for parts in (("Git", "bin", "bash.exe"), ("Programs", "Git", "bin", "bash.exe")):
            candidate = os.path.join(root, *parts) if root else ""
            if candidate and os.path.isfile(candidate):
                return candidate
    git = which("git")
    if git:  # ...\\Git\\cmd\\git.exe → ...\\Git\\bin\\bash.exe
        candidate = os.path.join(os.path.dirname(os.path.dirname(git)), "bin", "bash.exe")
        if os.path.isfile(candidate):
            return candidate
    found = which("bash")
    if found and "system32" not in found.lower():
        return found
    return None


MAC_JAVA_STUB = "/usr/bin/java"


def java_on_path() -> str | None:
    """`java` from PATH, but not macOS's own /usr/bin/java when no JDK is installed: that one only opens a "you need
    a JDK" dialog and exits with "Unable to locate a Java Runtime"."""
    found = shutil.which("java")
    if found and MAC and os.path.realpath(found) == MAC_JAVA_STUB:
        if not (os.path.exists("/usr/libexec/java_home") and run(["/usr/libexec/java_home"], timeout=5).ok):
            return None
    return found


# Paths ------------------------------------------------------------------------------------------------------------

def _fold(path: str) -> str:
    """A path as the file system compares it: macOS and Windows ignore letter case by default."""
    path = os.path.normcase(os.path.realpath(path))
    return path.lower() if MAC else path


def folder_key(path: str):
    """One key per folder however it is spelled: `projects` and `Projects` (the same folder on macOS and Windows),
    a symlink and its target all give the same key."""
    try:
        info = os.stat(path)
        if info.st_ino:  # some Windows file systems give 0
            return (info.st_dev, info.st_ino)
    except OSError:
        pass
    return _fold(path)


def same_folder(a: str, b: str) -> bool:
    return folder_key(a) == folder_key(b)


def inside(path: str, folder: str) -> bool:
    """Whether `path` is `folder` or somewhere below it."""
    path, folder = _fold(path), _fold(folder)
    try:
        return os.path.commonpath([path, folder]) == folder
    except ValueError:  # different drives on Windows
        return False


# Opening things ---------------------------------------------------------------------------------------------------

def _detach(argv, cwd=None) -> bool:
    """Start and forget. `argv` is a list, or on Windows also a ready command line."""
    try:
        subprocess.Popen(argv, cwd=cwd, stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                         start_new_session=not WINDOWS, creationflags=(DETACHED | NEW_GROUP) if WINDOWS else 0)
        return True
    except OSError:
        return False


def open_url(url: str) -> bool:
    return webbrowser.open(url)


def open_folder(path: str) -> bool:
    if WINDOWS:
        os.startfile(path)  # noqa: S606 - a folder the user picked
        return True
    return _detach(["open" if MAC else "xdg-open", path])


def open_editor(path: str) -> bool:
    """VS Code (or another editor on PATH) on the folder; the file manager when none is installed."""
    for editor in ("code", "codium", "cursor", "zed", "subl"):
        found = which(editor)
        if found:
            return _detach([found, path])
    return open_folder(path)


def open_terminal(cwd: str, argv: list[str] | None = None, title: str = "Ervin Dev Tools") -> bool:
    """A terminal window in `cwd`, running `argv` when given (a container shell, a script). It stays open after the
    command ends so its last lines can be read."""
    if WINDOWS:
        return _open_terminal_windows(cwd, argv, title)
    command = shlex.join(argv) if argv else ""
    if MAC:
        script = f"cd {shlex.quote(cwd)}" + (f"; {command}" if command else "")
        escaped = script.replace("\\", "\\\\").replace('"', '\\"')
        # Run, not detached: the first time macOS asks whether this tool may control Terminal, and a "Don't Allow"
        # must show as an error instead of a terminal that never comes.
        result = run(["osascript", "-e", f'tell application "Terminal" to do script "{escaped}"',
                      "-e", 'tell application "Terminal" to activate'], timeout=120)
        return result.ok
    inner = ["bash", "-c", f"{command}; echo; read -rp 'Finished. Press Enter to close. ' _"] if command else None
    for terminal, before in (
        ("x-terminal-emulator", ["-e"]), ("gnome-terminal", ["--"]), ("konsole", ["-e"]), ("xfce4-terminal", ["-x"]),
        ("mate-terminal", ["-x"]), ("tilix", ["-e"]), ("kitty", []), ("alacritty", ["-e"]), ("wezterm", ["start", "--"]),
        ("xterm", ["-e"]),
    ):
        found = which(terminal)
        if found:
            return _detach([found] + (before + inner if inner else []), cwd)
    return False


def windows_script_line(argv: list[str]) -> str:
    """One command line for a .cmd file. list2cmdline quotes the arguments that need it; inside a batch file a % must
    be doubled, and the quotes keep cmd away from > & | in them."""
    return subprocess.list2cmdline(argv).replace("%", "%%")


def _open_terminal_windows(cwd: str, argv: list[str] | None, title: str) -> bool:
    """The command goes into a small .cmd file: passed as arguments it would go through two rounds of quoting (cmd's
    `start` and Windows Terminal's own, which also cuts the line at every ;) and arrive broken."""
    title = re.sub(r'["^&|<>%]', "", title) or "Ervin Dev Tools"
    folder = os.path.join(CACHE, "terminal")
    os.makedirs(folder, exist_ok=True)
    lines = ["@echo off", f"title {title}", f'cd /d "{cwd}"']
    if argv:
        lines.append(windows_script_line(argv))
    name = re.sub(r"[^A-Za-z0-9_-]+", "-", title)[:40] + ".cmd"
    script = os.path.join(folder, name)
    with open(script, "w", encoding="utf-8", newline="\r\n") as file:
        file.write("\n".join(["@chcp 65001 >nul"] + lines) + "\n")
    wt = which("wt")
    if wt:
        return _detach([wt, "-d", cwd, "--title", title, "cmd", "/k", script], cwd)
    # `start` takes its first quoted argument as the window title, so the title is always quoted.
    return _detach(f'cmd /c start "{title}" cmd /k "{script}"', cwd)


def pick_folder(start: str | None = None) -> tuple[str | None, bool]:
    """The system's own "choose a folder" window. (path or None, whether a dialog could be shown at all): when none
    can, the page falls back to its own folder browser."""
    start = start or HOME
    if MAC:
        script = f'POSIX path of (choose folder with prompt "Pick a project folder" default location POSIX file "{start}")'
        result = run(["osascript", "-e", script], timeout=600)
        return (result.out.strip().rstrip("/") or None, True) if result.code in (0, 1) else (None, False)
    if WINDOWS:
        ps = (
            "[Console]::OutputEncoding = [Text.Encoding]::UTF8;"
            "Add-Type -AssemblyName System.Windows.Forms;"
            "$d = New-Object System.Windows.Forms.FolderBrowserDialog;"
            "$d.Description = 'Pick a project folder'; $d.ShowNewFolderButton = $false;"
            f"$d.SelectedPath = '{start.replace(chr(39), chr(39) * 2)}';"
            "$f = New-Object System.Windows.Forms.Form -Property @{TopMost = $true};"
            "if ($d.ShowDialog($f) -eq 'OK') { $d.SelectedPath }"
        )
        result = run(["powershell", "-NoProfile", "-STA", "-Command", ps], timeout=600)
        return (result.out.strip() or None, True) if result.code != 127 else (None, False)
    for tool, argv in (
        ("zenity", ["zenity", "--file-selection", "--directory", "--title=Pick a project folder", f"--filename={start}/"]),
        ("kdialog", ["kdialog", "--getexistingdirectory", start]),
        ("yad", ["yad", "--file", "--directory", f"--filename={start}/"]),
    ):
        if which(tool):
            result = run(argv, timeout=600)
            return (result.out.strip() or None, True)
    return None, False


# Processes --------------------------------------------------------------------------------------------------------

def process_alive(pid: int) -> bool:
    if pid <= 0:
        return False
    if WINDOWS:
        import ctypes
        kernel = ctypes.windll.kernel32  # type: ignore[attr-defined]
        handle = kernel.OpenProcess(0x1000, False, pid)  # PROCESS_QUERY_LIMITED_INFORMATION
        if not handle:
            return False
        code = ctypes.c_ulong()
        kernel.GetExitCodeProcess(handle, ctypes.byref(code))
        kernel.CloseHandle(handle)
        return code.value == 259  # STILL_ACTIVE
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return False
    except PermissionError:
        return True
    # A zombie (finished, not yet reaped by its parent) still answers kill 0.
    if LINUX:
        try:
            with open(f"/proc/{pid}/stat", encoding="utf-8") as stat:
                return stat.read().rsplit(")", 1)[1].split()[0] != "Z"
        except OSError:
            return False
    return True


def process_command(pid: int) -> str:
    """The command line of a running process, to tell a job of ours from a new process that got the same number."""
    if LINUX:
        try:
            with open(f"/proc/{pid}/cmdline", "rb") as file:
                return file.read().replace(b"\0", b" ").decode("utf-8", "replace").strip()
        except OSError:
            return ""
    if MAC:
        return run(["ps", "-p", str(pid), "-o", "command="], timeout=3).out.strip()
    if WINDOWS:
        result = run(["powershell", "-NoProfile", "-Command", f"(Get-CimInstance Win32_Process -Filter 'ProcessId={pid}').CommandLine"], timeout=8)
        return result.out.strip()
    return ""


def interrupt_group(pid: int) -> None:
    """Ctrl+C for the job and everything it started (Metro, a dev server and its workers)."""
    try:
        if WINDOWS:
            os.kill(pid, signal.CTRL_BREAK_EVENT)  # type: ignore[attr-defined]
        else:
            os.killpg(pid, signal.SIGINT)
    except OSError:
        pass


def terminate_group(pid: int, force: bool = False) -> None:
    try:
        if WINDOWS:
            run(["taskkill", "/PID", str(pid), "/T"] + (["/F"] if force else []), timeout=10)
        else:
            os.killpg(pid, signal.SIGKILL if force else signal.SIGTERM)
    except OSError:
        pass


# Memory -----------------------------------------------------------------------------------------------------------

def memory() -> dict | None:
    """Total and available memory and used swap, in MB; None where it can't be read."""
    try:
        if LINUX:
            values = {}
            with open("/proc/meminfo", encoding="utf-8") as info:
                for line in info:
                    key, _, rest = line.partition(":")
                    values[key] = int(rest.split()[0]) // 1024
            return {"total": values["MemTotal"], "available": values["MemAvailable"],
                    "swap_used": values.get("SwapTotal", 0) - values.get("SwapFree", 0), "swap_total": values.get("SwapTotal", 0)}
        if MAC:
            total = int(run(["sysctl", "-n", "hw.memsize"], timeout=3).out.strip()) // 1048576
            stats, page = {}, 16384
            for line in run(["vm_stat"], timeout=3).out.splitlines():
                if "page size of" in line:
                    page = int(line.split("page size of")[1].split()[0])
                key, _, value = line.partition(":")
                if value.strip().rstrip(".").isdigit():
                    stats[key.strip()] = int(value.strip().rstrip("."))
            free_pages = stats.get("Pages free", 0) + stats.get("Pages inactive", 0) + stats.get("Pages purgeable", 0)
            swap = run(["sysctl", "-n", "vm.swapusage"], timeout=3).out
            used = float(swap.split("used =")[1].split("M")[0]) if "used =" in swap else 0
            return {"total": total, "available": free_pages * page // 1048576, "swap_used": int(used), "swap_total": 0}
        if WINDOWS:
            import ctypes

            class Status(ctypes.Structure):
                _fields_ = [("length", ctypes.c_ulong), ("load", ctypes.c_ulong), ("total", ctypes.c_ulonglong),
                            ("available", ctypes.c_ulonglong), ("page_total", ctypes.c_ulonglong),
                            ("page_available", ctypes.c_ulonglong), ("virtual_total", ctypes.c_ulonglong),
                            ("virtual_available", ctypes.c_ulonglong), ("extended", ctypes.c_ulonglong)]

            status = Status()
            status.length = ctypes.sizeof(Status)
            ctypes.windll.kernel32.GlobalMemoryStatusEx(ctypes.byref(status))  # type: ignore[attr-defined]
            committed = (status.page_total - status.page_available) - (status.total - status.available)
            return {"total": status.total // 1048576, "available": status.available // 1048576,
                    "swap_used": max(0, committed // 1048576), "swap_total": max(0, (status.page_total - status.total) // 1048576)}
    except (OSError, ValueError, KeyError, IndexError):
        return None
    return None


def cpu_count() -> int:
    return os.cpu_count() or 4


def python_command() -> list[str]:
    """How to start this panel again (the launchers use it)."""
    return [sys.executable, "-m", "ervin_dev_tools"]
