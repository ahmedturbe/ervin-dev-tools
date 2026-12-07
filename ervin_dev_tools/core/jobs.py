"""Long commands the panel starts: dev servers, Metro, the emulator, `docker compose up`, a container's log.

Each job writes its output to its own log file, which the page reads as it grows. Jobs started with keep=True
(servers, Metro, the emulator) keep running when the panel closes and are found again when it opens; followers
(a container's log, logcat) stop with the panel. In light mode a job can get a memory cap (Linux, systemd) and a
lower priority (everywhere), so a laptop with little memory slows down instead of freezing.
"""

from __future__ import annotations

import json
import os
import re
import subprocess
import threading
import time

from . import plat

ANSI = re.compile(r"\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07]*(\x07|\x1b\\)|\x1b[()][A-Z0-9]")
LOCAL_URL = re.compile(r"https?://(?:localhost|127\.0\.0\.1|0\.0\.0\.0|\[::1?\]|(?:\d{1,3}\.){3}\d{1,3}):\d{2,5}[^\s'\"<>)\]]*")
READ_LIMIT = 256 * 1024
_systemd: bool | None = None


def systemd_scope_available() -> bool:
    global _systemd
    if _systemd is None:
        _systemd = bool(plat.LINUX and plat.which("systemd-run") and plat.run(["systemctl", "--user", "show-environment"], timeout=3).ok)
    return _systemd


def clean(text: str) -> str:
    """Terminal colours removed, and a line redrawn with \\r (progress bars) kept only as last drawn."""
    text = ANSI.sub("", text)
    if "\r" in text:
        text = "\n".join(line.rsplit("\r", 1)[-1] if line.rstrip("\r") else line for line in text.replace("\r\n", "\n").split("\n"))
    return text


def complete_utf8(data: bytes) -> int:
    """How much of `data` ends on a whole UTF-8 character; the cut-off rest is read next time."""
    for back in range(1, min(4, len(data)) + 1):
        byte = data[-back]
        if byte & 0xC0 == 0x80:
            continue
        if byte >= 0xC0:
            need = 2 if byte < 0xE0 else 3 if byte < 0xF0 else 4
            return len(data) - back if need > back else len(data)
        return len(data)
    return len(data)


class Jobs:
    def __init__(self, project_key: str):
        self.folder = os.path.join(plat.CACHE, "projects", project_key)
        os.makedirs(self.folder, exist_ok=True)
        self.registry_path = os.path.join(self.folder, "jobs.json")
        self.lock = threading.RLock()
        self.processes: dict[str, subprocess.Popen] = {}
        self.jobs: dict[str, dict] = {}
        try:
            with open(self.registry_path, encoding="utf-8") as file:
                self.jobs = json.load(file)
        except (OSError, ValueError):
            self.jobs = {}
        for job in self.jobs.values():
            if job.get("running") and not self._alive(job):
                job["running"] = False

    # Registry

    def _save(self) -> None:
        temporary = self.registry_path + ".tmp"
        with open(temporary, "w", encoding="utf-8") as file:
            json.dump(self.jobs, file, indent=1)
        os.replace(temporary, self.registry_path)

    def _alive(self, job: dict) -> bool:
        process = self.processes.get(job["key"])
        if process is not None:
            return process.poll() is None
        pid = job.get("pid") or 0
        if not plat.process_alive(pid):
            return False
        if job.get("checked_pid") == pid:
            return True
        # The same number may belong to a new process by now: it must still be running our command. Asked once per
        # process (on Windows the question costs a PowerShell start).
        command = plat.process_command(pid)
        ours = not command or os.path.basename(job["argv"][0]) in command or any(part in command for part in job["argv"][-2:])
        if ours:
            job["checked_pid"] = pid
        return ours

    def _refresh(self, job: dict) -> dict:
        if job.get("running") and not self._alive(job):
            job["running"] = False
            process = self.processes.pop(job["key"], None)
            job["exit"] = process.returncode if process is not None else None
            job["ended"] = time.time()
            if job.get("stopping"):
                ending, job["exit"] = "stopped", None
            else:
                ending = "finished" if job["exit"] is None else f"finished (exit code {job['exit']})"
            try:
                with open(job["log"], "a", encoding="utf-8") as log:
                    log.write(f"\n── {ending} ──\n")
            except OSError:
                pass
            self._save()
        if job.get("running") and not job.get("url"):
            job["url"] = self._find_url(job)
        return job

    def _find_url(self, job: dict) -> str | None:
        try:
            with open(job["log"], "rb") as log:
                # After the "$ command" header: an address in the command itself is not where the job listens.
                log.seek(job.get("output_from", 0))
                match = LOCAL_URL.search(clean(log.read(64 * 1024).decode("utf-8", "replace")))
            return match.group(0).replace("0.0.0.0", "localhost").rstrip(".,;") if match else None
        except OSError:
            return None

    # Starting and stopping

    def start(self, key: str, argv: list[str], title: str, cwd: str | None = None, env: dict | None = None,
              keep: bool = True, memory_cap: tuple[str, str] | None = None, lower_priority: bool = False, kind: str = "task") -> dict:
        with self.lock:
            current = self.jobs.get(key)
            if current and self._refresh(current).get("running"):
                raise RuntimeError(f"“{current['title']}” is already running.")
            command = list(argv)
            if lower_priority and not plat.WINDOWS and plat.which("nice"):
                command = ["nice", "-n", "10"] + command
            if memory_cap and systemd_scope_available():
                command = ["systemd-run", "--user", "--scope", "--quiet", "-p", f"MemoryHigh={memory_cap[0]}",
                           "-p", f"MemoryMax={memory_cap[1]}", "--"] + command
            log_path = os.path.join(self.folder, re.sub(r"[^A-Za-z0-9_.-]+", "-", key)[:80] + ".log")
            full_env = {**os.environ, **(env or {})}
            if plat.WINDOWS:
                # Python writes to a file in the old code page (cp1252), and its first ž, đ or ─ would end the job.
                full_env.setdefault("PYTHONIOENCODING", "utf-8")
            with open(log_path, "w", encoding="utf-8") as log:
                shown = subprocess.list2cmdline(argv) if plat.WINDOWS else " ".join(argv)
                log.write(f"$ {shown}\n" + (f"  (in {cwd})\n" if cwd else "") + "\n")
                log.flush()
                output_from = log.tell()
                flags = (plat.NEW_GROUP | plat.NO_WINDOW | (plat.BELOW_NORMAL if lower_priority else 0)) if plat.WINDOWS else 0
                try:
                    process = subprocess.Popen(command, cwd=cwd, env=full_env, stdin=subprocess.DEVNULL, stdout=log,
                                               stderr=subprocess.STDOUT, start_new_session=not plat.WINDOWS, creationflags=flags)
                except OSError as error:
                    raise RuntimeError(f"Could not start {argv[0]}: {error}") from error
            self.processes[key] = process
            job = {"key": key, "title": title, "argv": argv, "cwd": cwd, "log": log_path, "pid": process.pid, "kind": kind, "stopping": False,
                   "started": time.time(), "keep": keep, "running": True, "exit": None, "url": None,
                   "capped": bool(memory_cap and systemd_scope_available()), "output_from": output_from}
            self.jobs[key] = job
            self._save()
            return dict(job)

    def stop(self, key: str, wait: bool = False) -> bool:
        """Ctrl+C first (Metro and dev servers shut down cleanly on it), then terminate, then kill."""
        with self.lock:
            job = self.jobs.get(key)
            if not job or not self._refresh(job).get("running"):
                return False
        pid = job["pid"]
        job["stopping"] = True

        def stopping():
            steps = [(plat.interrupt_group, 6), (plat.terminate_group, 5), (lambda p: plat.terminate_group(p, force=True), 2)]
            if plat.WINDOWS:
                steps = steps[1:]
            for action, seconds in steps:
                action(pid)
                deadline = time.time() + seconds
                while time.time() < deadline:
                    if not self._alive(job):
                        break
                    time.sleep(0.2)
                with self.lock:
                    if not self._refresh(job).get("running"):
                        return

        if wait:
            stopping()
        else:
            threading.Thread(target=stopping, daemon=True).start()
        return True

    def stop_followers(self) -> None:
        for job in list(self.jobs.values()):
            if not job.get("keep") and job.get("running"):
                self.stop(job["key"], wait=True)

    # Reading

    def running(self, key: str) -> bool:
        with self.lock:
            job = self.jobs.get(key)
            return bool(job and self._refresh(job).get("running"))

    def get(self, key: str) -> dict | None:
        with self.lock:
            job = self.jobs.get(key)
            return dict(self._refresh(job)) if job else None

    def list(self) -> list[dict]:
        with self.lock:
            return [dict(self._refresh(job)) for job in sorted(self.jobs.values(), key=lambda j: -j.get("started", 0))]

    def forget(self, key: str) -> None:
        with self.lock:
            job = self.jobs.get(key)
            if job and not self._refresh(job).get("running"):
                self.jobs.pop(key, None)
                self._save()

    def read_log(self, key: str, offset: int = 0) -> dict:
        """New log text from `offset` on. A first read of a long log starts at its last 256 KB."""
        job = self.get(key)
        if not job:
            return {"text": "", "offset": 0, "reset": True}
        try:
            size = os.path.getsize(job["log"])
        except OSError:
            return {"text": "", "offset": 0, "reset": True, "running": job["running"]}
        reset = offset <= 0 or offset > size
        start = max(0, size - READ_LIMIT) if reset else offset
        with open(job["log"], "rb") as log:
            log.seek(start)
            data = log.read(READ_LIMIT)
        cut = complete_utf8(data)
        return {"text": clean(data[:cut].decode("utf-8", "replace")), "offset": start + cut, "reset": reset,
                "running": job["running"], "url": job.get("url"), "exit": job.get("exit")}
