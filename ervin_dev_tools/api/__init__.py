"""The panel's JSON API. Each module registers its routes with @route; the server calls them.

A handler gets a Request and returns something JSON can hold. Raising ApiError(message) answers 400 with
{"error": message}, which the page shows as it is, so messages are written for the user.
"""

from __future__ import annotations

import re
from typing import Callable

from ..core import project as projects

ROUTES: list[tuple[str, re.Pattern, Callable]] = []
# The running server, so /api/quit can stop it.
SERVER: dict = {"instance": None}


class ApiError(Exception):
    def __init__(self, message: str, status: int = 400):
        super().__init__(message)
        self.status = status


class Request:
    def __init__(self, method: str, path: str, params: dict, body: dict, match: re.Match | None = None):
        self.method, self.path, self.params, self.body, self.match = method, path, params, body, match

    def get(self, name: str, default=None):
        if name in self.body:
            return self.body[name]
        return self.params.get(name, default)

    def need(self, name: str):
        value = self.get(name)
        if value in (None, ""):
            raise ApiError(f"Missing {name}.")
        return value

    def int(self, name: str, default: int = 0) -> int:
        try:
            return int(self.get(name, default))
        except (TypeError, ValueError):
            return default

    def project(self) -> projects.Project:
        try:
            return projects.get(str(self.need("project")))
        except KeyError as error:
            raise ApiError(str(error.args[0]), 404) from error


def route(method: str, pattern: str):
    def register(handler: Callable) -> Callable:
        ROUTES.append((method, re.compile("^" + pattern + "$"), handler))
        return handler
    return register


MODULES = ("system", "files", "jobs", "overview", "wizard", "containers", "docker", "database", "mobile", "tasks", "git", "ports")


def load_all() -> None:
    """Import every API module so their routes register, then the plugins."""
    import importlib

    for name in MODULES:
        importlib.import_module(f"{__name__}.{name}")
    from ..plugins import load_plugins
    load_plugins()
