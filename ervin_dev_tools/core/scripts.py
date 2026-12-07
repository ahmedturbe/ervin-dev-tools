"""Turning "a script or a command" from `.edt.json` into something that runs on this system: a .sh file goes
through bash (Git Bash or WSL's on Windows), a .ps1 through PowerShell, a .py through this Python, a plain string
through the system shell."""

from __future__ import annotations

import os
import sys

from . import plat


def argv_for(command, folder: str) -> list[str]:
    if isinstance(command, list):
        return [str(part) for part in command]
    command = str(command).strip()
    path = command if os.path.isabs(command) else os.path.join(folder, command)
    if os.path.isfile(path):
        lower = path.lower()
        if lower.endswith(".py"):
            return [sys.executable, path]
        if lower.endswith(".ps1"):
            return ["powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", path]
        if lower.endswith((".cmd", ".bat")):
            return ["cmd", "/c", path]
        if lower.endswith(".sh") or not plat.WINDOWS:
            if plat.WINDOWS:
                bash = plat.git_bash()
                if not bash:
                    raise RuntimeError(f"{os.path.basename(path)} is a bash script: install Git for Windows (it brings bash) or run the panel inside WSL.")
                return [bash, path]
            return [path] if os.access(path, os.X_OK) else ["bash", path]
        return [path]
    return ["cmd", "/c", command] if plat.WINDOWS else ["sh", "-c", command]
