"""Project-specific additions. A plugin is a Python module here (its API routes) plus a JS file next to it (its page),
turned on for a project by naming it under "plugins" in that project's .edt.json."""

from __future__ import annotations

import importlib
import os
import pkgutil

HERE = os.path.dirname(os.path.abspath(__file__))


def load_plugins() -> list[str]:
    names = []
    for module in pkgutil.iter_modules([HERE]):
        importlib.import_module(f"{__name__}.{module.name}")
        names.append(module.name)
    return names


def scripts() -> str:
    """Every plugin's page script, served together as /plugins.js."""
    parts = []
    for name in sorted(os.listdir(HERE)):
        if name.endswith(".js"):
            with open(os.path.join(HERE, name), encoding="utf-8") as file:
                parts.append(f"/* {name} */\n" + file.read())
    return "\n".join(parts)
