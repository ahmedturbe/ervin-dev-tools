"""The panel's own settings (which folders it knows, light mode) and a project's optional `.edt.json`.

User settings live outside every project, in the config folder (~/.config/ervin-dev-tools, %APPDATA%\\ervin-dev-tools on
Windows), so sharing a project shares no paths or tokens. A project can add a `.edt.json` in its folder for
what the panel can't guess: its own start and stop scripts, extra links, the phone tunnels, a plugin.
"""

from __future__ import annotations

import json
import os
import re
import threading

from . import plat

USER_FILE = os.path.join(plat.CONFIG, "workspaces.json")
PROJECT_FILE = ".edt.json"
_lock = threading.Lock()

DEFAULTS = {
    "workspaces": [],
    "last": None,
    # Light mode: dev servers, Metro, Gradle and the emulator get a memory cap and a lower priority, so a laptop
    # with little memory slows down instead of freezing.
    "light_mode": True,
    "port": 47900,
}


def load() -> dict:
    try:
        with open(USER_FILE, encoding="utf-8") as file:
            data = json.load(file)
    except (OSError, json.JSONDecodeError):
        data = {}
    return {**DEFAULTS, **data}


def save(data: dict) -> None:
    with _lock:
        os.makedirs(plat.CONFIG, exist_ok=True)
        temporary = USER_FILE + ".tmp"
        with open(temporary, "w", encoding="utf-8") as file:
            json.dump(data, file, indent=2)
        os.replace(temporary, USER_FILE)


def update(**changes) -> dict:
    data = load()
    data.update(changes)
    save(data)
    return data


def add_workspace(path: str, name: str | None = None) -> dict:
    path = os.path.abspath(os.path.expanduser(path))
    if not os.path.isdir(path):
        raise ValueError(f"Not a folder: {path}")
    data = load()
    # The same folder once, however it is spelled (macOS: `projects` and `Projects` are one folder) or reached.
    known = next((w for w in data["workspaces"] if plat.same_folder(w["path"], path)), None)
    if known:
        path = known["path"]
    else:
        data["workspaces"].append({"path": path, "name": name or os.path.basename(path.rstrip("\\/")) or path})
    data["last"] = path
    save(data)
    return data


def remove_workspace(path: str) -> dict:
    data = load()
    data["workspaces"] = [w for w in data["workspaces"]
                          if os.path.normcase(w["path"]) != os.path.normcase(path) and not plat.same_folder(w["path"], path)]
    if data.get("last") == path:
        data["last"] = data["workspaces"][0]["path"] if data["workspaces"] else None
    save(data)
    return data


VARIABLE = re.compile(r"\$\{([A-Za-z_][A-Za-z0-9_]*)\}")


def expand(value, variables: dict):
    """${NAME} from the project's variables or the environment, ~ for home, in every string of the structure."""
    if isinstance(value, str):
        filled = VARIABLE.sub(lambda m: str(variables.get(m.group(1), os.environ.get(m.group(1), ""))), value)
        return os.path.expanduser(filled) if filled.startswith("~") else filled
    if isinstance(value, list):
        return [expand(item, variables) for item in value]
    if isinstance(value, dict):
        return {key: expand(item, variables) for key, item in value.items()}
    return value


def project_overrides(folder: str) -> dict:
    """The folder's `.edt.json`, ${FOLDER} and the environment filled in; {} when there is none. A broken file is
    reported in the result instead of stopping the panel."""
    path = os.path.join(folder, PROJECT_FILE)
    if not os.path.exists(path):
        return {}
    try:
        with open(path, encoding="utf-8") as file:
            data = json.load(file)
    except (OSError, json.JSONDecodeError) as error:
        return {"_error": f"{PROJECT_FILE}: {error}"}
    variables = {"FOLDER": folder, "HOME": plat.HOME, "ANDROID_HOME": plat.android_home()}
    variables.update({k: str(v) for k, v in (data.get("variables") or {}).items()})
    return expand(data, variables)


def resolve(folder: str, path: str | None) -> str | None:
    """A path from `.edt.json`: relative ones are relative to the project folder."""
    if not path:
        return None
    path = os.path.expanduser(path)
    return path if os.path.isabs(path) else os.path.normpath(os.path.join(folder, path))
