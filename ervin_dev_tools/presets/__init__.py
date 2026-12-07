"""Settings for known projects, so a project only needs to be picked and nothing set up.

A preset is a JSON file with a "match" rule and the same keys as a project's own `.edt.json`. Presets come from two
places: the ones shipped in this folder, and the user's own in the config folder (~/.config/ervin-dev-tools/presets,
%APPDATA%\\ervin-dev-tools\\presets on Windows), so a team's or a client's settings never have to live in this repo.
A user's preset with the same file name replaces a shipped one. When a scanned folder matches, the preset is used;
a `.edt.json` in the folder still wins key by key.

Match rules (all given ones must hold):
    "compose_name": "shop"     a compose file in the folder declares `name: shop`
    "files": ["a/b.json"]      these paths exist (relative to the folder)
${FOLDER} is the project folder, ${COMPOSE_DIR} the folder of the matching compose file.
"""

from __future__ import annotations

import glob
import json
import os
import re

from ..core import config, detect, plat

HERE = os.path.dirname(os.path.abspath(__file__))


def preset_dirs() -> list[str]:
    """Shipped presets first, the user's own after them (and over them, by file name)."""
    return [HERE, os.path.join(plat.CONFIG, "presets")]


def presets() -> list[dict]:
    by_name: dict[str, dict] = {}
    for folder in preset_dirs():
        for path in sorted(glob.glob(os.path.join(folder, "*.json"))):
            try:
                with open(path, encoding="utf-8") as file:
                    data = json.load(file)
            except (OSError, ValueError):
                continue
            if not isinstance(data, dict):
                continue
            name = os.path.splitext(os.path.basename(path))[0]
            data["_preset"] = name
            by_name[name] = data
    return list(by_name.values())


def compose_name(compose: dict) -> str | None:
    """The top-level `name:` of a compose folder's files, read as text (no Docker needed)."""
    for name in compose.get("files", []):
        try:
            with open(os.path.join(compose["dir"], name), encoding="utf-8", errors="replace") as file:
                match = re.search(r"^name:\s*[\"']?([A-Za-z0-9_.-]+)[\"']?\s*$", file.read(20_000), re.M)
        except OSError:
            continue
        if match:
            return match.group(1)
    return None


def matches(preset: dict, folder: str, facts: dict) -> dict | None:
    """The variables of a match ({"FOLDER", "COMPOSE_DIR"}), or None."""
    rule = preset.get("match") or {}
    if not rule:
        return None
    variables = {"FOLDER": folder}
    if rule.get("compose_name"):
        compose = next((c for c in facts.get("compose", []) if compose_name(c) == rule["compose_name"]), None)
        if not compose:
            return None
        variables["COMPOSE_DIR"] = compose["dir"]
    for path in rule.get("files", []):
        if not os.path.exists(os.path.join(folder, path)):
            return None
    return variables


def merge(base: dict, own: dict) -> dict:
    """`own` over `base`, key by key inside sections, so a project file can change one setting of a preset."""
    merged = dict(base)
    for key, value in own.items():
        if isinstance(value, dict) and isinstance(merged.get(key), dict):
            merged[key] = merge(merged[key], value)
        else:
            merged[key] = value
    return merged


def apply(folder: str, facts: dict, own: dict) -> dict:
    """The project's settings: the first matching preset with the folder's own file over it."""
    for preset in presets():
        variables = matches(preset, folder, facts)
        if variables is not None:
            filled = config.expand({k: v for k, v in preset.items() if k != "match"}, variables)
            return merge(filled, own)
    return own


# Finding known projects on a new computer -------------------------------------------------------------------------

SEARCH_FOLDERS = ("projects", "Projects", "code", "Code", "dev", "Dev", "src", "workspace", "workspaces", "work", "repos",
                  "git", "GitHub", "Developer", "Documents", "Desktop", os.path.join("source", "repos"), "")
SKIP_IN_HOME = ("Library", "AppData", "Applications", "Music", "Pictures", "Videos", "Movies", "snap")
# macOS asks the user before any app reads these ("… would like to access files in your Documents folder"): a scan
# on the first start would raise three prompts. They are looked at only when this tool itself lives in one of them.
MAC_PRIVATE = ("Desktop", "Documents", "Downloads")
TOOL_HOME = os.path.dirname(os.path.dirname(HERE))


def _private_on_mac(path: str) -> bool:
    if not plat.MAC:
        return False
    for name in MAC_PRIVATE:
        private = os.path.join(plat.HOME, name)
        if plat.inside(path, private) and not plat.inside(TOOL_HOME, private):
            return True
    return False


def _workspace_for(compose_dir: str, roots: set) -> str:
    """The folder to add for a matching compose folder: its parent when the parent holds the project's other repos
    (an infra repo next to the backend and the app), else the compose folder itself."""
    parent = os.path.dirname(compose_dir)
    if plat.folder_key(parent) in roots or plat.folder_key(parent) == plat.folder_key(plat.HOME):
        return compose_dir
    try:
        siblings = [e for e in os.scandir(parent) if e.is_dir() and e.path != compose_dir and not e.name.startswith(".")]
    except OSError:
        return compose_dir
    projects = [e for e in siblings if any(os.path.exists(os.path.join(e.path, m)) for m in ("package.json", "composer.json", ".git", "pubspec.yaml"))]
    return parent if projects else compose_dir


def discover(max_dirs: int = 6000) -> list[dict]:
    """Known projects (those with a preset) in the usual code folders, a few levels deep: on the first start the panel
    opens with them already added. Bounded, so a big home folder costs a second at most.

    A folder is visited once however it is reached: on macOS and Windows `projects` and `Projects` are the same
    folder, and a symlink can lead back into a folder already seen."""
    wanted = {p["match"]["compose_name"]: p for p in presets() if (p.get("match") or {}).get("compose_name")}
    if not wanted:
        return []
    home = os.path.normpath(plat.HOME)
    starts = [os.path.normpath(os.path.join(home, name)) for name in SEARCH_FOLDERS]
    starts += [os.path.dirname(TOOL_HOME), os.path.dirname(os.path.dirname(TOOL_HOME))]
    roots = {plat.folder_key(p) for p in starts if os.path.isdir(p)}
    found, visited, seen = [], set(), set()
    for start in starts:
        if not os.path.isdir(start) or _private_on_mac(start):
            continue
        queue = [(start, 0)]
        depth_limit = 1 if os.path.normpath(start) == home else 3
        while queue and len(visited) < max_dirs:
            folder, depth = queue.pop(0)
            key = plat.folder_key(folder)
            if key in visited:
                continue
            visited.add(key)
            try:
                entries = list(os.scandir(folder))
            except OSError:
                continue
            names = [e.name for e in entries]
            files = [n for n in detect.COMPOSE_NAMES if n in names]
            if files:
                name = compose_name({"dir": folder, "files": files})
                if name in wanted:
                    workspace = _workspace_for(folder, roots)
                    workspace_key = plat.folder_key(workspace)
                    if workspace_key not in seen:
                        seen.add(workspace_key)
                        found.append({"path": workspace, "preset": wanted[name]["_preset"], "name": wanted[name].get("name", name)})
            if depth >= depth_limit:
                continue
            for entry in entries:
                if entry.is_dir(follow_symlinks=False) and not entry.name.startswith(".") and entry.name not in detect.SKIP \
                        and entry.name not in SKIP_IN_HOME and not _private_on_mac(entry.path):
                    queue.append((entry.path, depth + 1))
    return found
