"""Database page API: the project's databases, their tables, a table's structure and rows, and the read-only SQL box.

A source is named by an opaque id; its address and password stay here and are found again from the project, so the
page never sees a password.
"""

from __future__ import annotations

import threading

from . import ApiError, route
from ..core import db

_sources: dict[str, dict[str, db.Source]] = {}
_lock = threading.Lock()


def _all(project, fresh: bool = False) -> tuple[dict[str, db.Source], list[str]]:
    with _lock:
        cached = _sources.get(project.id)
    if cached is not None and not fresh:
        return cached, []
    found, errors = db.build_sources(project)
    by_id = {source.id: source for source in found}
    with _lock:
        # Keep what a source learned (which client name its container has, --json support) across reloads.
        old = _sources.get(project.id) or {}
        for source_id, source in by_id.items():
            if source_id in old:
                for name in ("client", "binary_as_hex", "redis_json"):
                    if hasattr(old[source_id], name) and (name != "client" or source.via == "compose"):
                        setattr(source, name, getattr(old[source_id], name))
        _sources[project.id] = by_id
    return by_id, errors


def _source(req) -> db.Source:
    project = req.project()
    source_id = str(req.need("source"))
    source = _all(project)[0].get(source_id) or _all(project, fresh=True)[0].get(source_id)
    if source is None:
        raise ApiError("That database is no longer in this project: reload the list.", 404)
    if not source.supported:
        raise ApiError(source.hint or "Not supported yet.")
    return source


def _call(work, *args, **kwargs):
    try:
        return work(*args, **kwargs)
    except db.DbError as error:
        raise ApiError(str(error)) from error


@route("GET", "/api/db/sources")
def sources(req):
    """{"sources": [{id, engine, label, where, user, database, databases, notes, supported, hint, running}], "errors"}"""
    project = req.project()
    found, errors = _all(project, fresh=True)
    running = db.running_states(found.values())
    return {"sources": [source.public(running.get(source.id)) for source in found.values()], "errors": errors}


@route("GET", "/api/db/databases")
def databases(req):
    """{"databases": [names], "default": name}"""
    return _call(db.databases, _source(req))


@route("GET", "/api/db/tables")
def tables(req):
    """{"tables": [{schema, name, kind, rows, size}], "more"}; Redis: keys matching `pattern`."""
    source = _source(req)
    return _call(db.tables, source, str(req.get("db") or source.database), str(req.get("pattern") or ""))


@route("GET", "/api/db/structure")
def structure(req):
    """{kind, columns: [{name, type, nullable, default, pk, fk}], indexes, foreign_keys, referenced_by, definition, primary_key}"""
    source = _source(req)
    return _call(db.structure, source, str(req.get("db") or source.database), str(req.get("schema") or ""), str(req.need("table")))


@route("GET", "/api/db/rows")
def rows(req):
    """{columns, rows, more, offset, limit, order, descending, elapsed}"""
    source = _source(req)
    descending = str(req.get("desc", "")).lower() in ("1", "true", "yes")
    return _call(db.rows, source, str(req.get("db") or source.database), str(req.get("schema") or ""), str(req.need("table")),
                 where=str(req.get("where") or ""), order=str(req.get("order") or ""), descending=descending,
                 limit=req.int("limit", 100), offset=req.int("offset", 0))


@route("GET", "/api/db/count")
def count(req):
    """{"count": n}"""
    source = _source(req)
    if source.engine == "redis":
        raise ApiError("Redis keys have their length under Structure.")
    return {"count": _call(db.count, source, str(req.get("db") or source.database), str(req.get("schema") or ""),
                           str(req.need("table")), str(req.get("where") or ""))}


@route("POST", "/api/db/query")
def query(req):
    """{"results": [{columns, rows, more, elapsed, statement}], "elapsed"}; read only."""
    source = _source(req)
    return _call(db.query, source, str(req.get("db") or source.database), str(req.get("sql") or ""))
