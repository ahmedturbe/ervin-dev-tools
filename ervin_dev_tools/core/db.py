"""A project's databases, read only: Postgres, MySQL / MariaDB, Redis and SQLite.

Where the databases come from:
- Compose services whose image is a database. They are reached with `docker compose exec <service> psql|mysql|
  redis-cli`, the client inside the database's own container, so nothing has to be installed on the laptop and the
  password from the Compose file (or its .env) just works.
- .env files (Laravel's DB_*, DATABASE_URL, REDIS_HOST…). A connection that points at a Compose service (by its name,
  or by localhost and a port the service publishes) is the same database and is shown once; any other one is reached
  with the client installed on the laptop (psql, mysql, mariadb, redis-cli).
- SQLite files, read with Python's own sqlite3.

Nothing here ever changes data. Postgres runs every statement in a read-only transaction with a statement timeout,
MySQL sets its session read only with a time limit, SQLite opens the file read only, Redis accepts only reading
commands, and the SQL box refuses anything that isn't a reading statement before it is sent. Answers are read as
they stream and cut off after a row limit, so a `SELECT *` on a big table can't flood the panel.
"""

from __future__ import annotations

import codecs
import csv
import hashlib
import io
import json
import os
import re
import sqlite3
import subprocess
import threading
import time
import xml.etree.ElementTree as ET
from urllib.request import pathname2url

from . import compose, plat

NULL = "\\N"  # psql prints this for NULL; a real "\N" string in data is too rare to matter
STATEMENT_TIMEOUT_S = 15
CELL_LIMIT = 10_000  # characters of one value sent to the page; longer ones are cut and marked
ROW_LIMIT = 1_000  # rows of one answer in the SQL box
LOCAL_HOSTS = {"localhost", "127.0.0.1", "::1", "0.0.0.0", "host.docker.internal", ""}
DEFAULT_PORTS = {"postgres": 5432, "mysql": 3306, "redis": 6379}
ENGINE_TITLES = {"postgres": "PostgreSQL", "mysql": "MySQL", "redis": "Redis", "sqlite": "SQLite", "mongo": "MongoDB",
                 "sqlserver": "SQL Server"}
XSI_NIL = "{http://www.w3.org/2001/XMLSchema-instance}nil"


class DbError(Exception):
    """A message for the page, written for the user."""


# Sources --------------------------------------------------------------------------------------------------------

class Source:
    """One database server or file. `public()` is what the page gets: never the password."""

    def __init__(self, engine: str, via: str, **fields):
        self.engine, self.via = engine, via
        self.label = fields.get("label", "")
        self.compose_dir = fields.get("compose_dir")
        self.compose_rel = fields.get("compose_rel")
        self.service = fields.get("service")
        self.container_name = fields.get("container_name")
        self.image = fields.get("image", "")
        self.ports = fields.get("ports", [])  # published host ports
        self.user = fields.get("user", "")
        self.password = fields.get("password", "")
        self.database = fields.get("database", "")
        self.host = fields.get("host", "")
        self.port = fields.get("port")
        self.path = fields.get("path")
        self.notes: list[str] = list(fields.get("notes", []))
        self.also_databases: list[str] = []
        self.supported = fields.get("supported", engine in ("postgres", "mysql", "redis", "sqlite"))
        self.hint = fields.get("hint", "")
        self.variant = fields.get("variant") or ("mariadb" if "mariadb" in self.image.lower() else engine)
        self.client = fields.get("client")
        self.binary_as_hex = True
        key = "|".join(str(part) for part in (engine, via, self.compose_dir, self.service, self.host, self.port,
                                              self.user, self.database, self.path))
        self.id = hashlib.sha1(key.encode("utf-8")).hexdigest()[:12]

    def public(self, running: bool | None = None) -> dict:
        if self.via == "compose":
            folder = self.compose_rel if self.compose_rel not in (None, "", ".") else os.path.basename(self.compose_dir or "")
            where = f"{self.service} in {folder} (Docker Compose)"
        elif self.via == "host":
            where = f"{self.host}:{self.port or DEFAULT_PORTS.get(self.engine, '')} (client on this computer)"
        else:
            where = self.path
        return {"id": self.id, "engine": self.engine, "engine_title": ENGINE_TITLES.get(self.engine, self.engine),
                "via": self.via, "label": self.label, "where": where, "user": self.user, "database": self.database,
                "databases": [self.database] + [d for d in self.also_databases if d != self.database] if self.database else self.also_databases,
                "service": self.service, "compose_dir": self.compose_dir, "notes": self.notes, "supported": self.supported,
                "hint": self.hint, "running": running, "variant": self.variant}


def _first(environment: dict, *names: str, default: str = "") -> str:
    for name in names:
        if environment.get(name):
            return str(environment[name])
    return default


def _command_text(service: dict) -> str:
    command = service.get("command") or ""
    return " ".join(map(str, command)) if isinstance(command, list) else str(command)


def compose_sources(project) -> tuple[list[Source], list[str]]:
    sources, errors = [], []
    for compose_dir in project.compose_dirs():
        data, error = compose.config(compose_dir)
        if error:
            errors.append(f"{os.path.relpath(compose_dir, project.path)}: {error.splitlines()[0][:300]}")
            continue
        raw = (data or {}).get("services") or {}
        for service in compose.services(data):
            kind = service["kind"]
            if kind not in ("postgres", "mysql", "redis", "mongo", "sqlserver"):
                continue
            env = service["environment"]
            rel = os.path.relpath(compose_dir, project.path).replace("\\", "/")
            common = {"compose_dir": compose_dir, "compose_rel": rel, "service": service["name"], "image": service["image"],
                      "container_name": service.get("container_name"), "ports": [p["published"] for p in service["ports"]],
                      "label": f"{service['name']} · {rel if rel != '.' else os.path.basename(compose_dir)}"}
            if kind == "postgres":
                user = _first(env, "POSTGRES_USER", "POSTGRESQL_USERNAME", default="postgres")
                sources.append(Source("postgres", "compose", user=user,
                                      password=_first(env, "POSTGRES_PASSWORD", "POSTGRESQL_PASSWORD"),
                                      database=_first(env, "POSTGRES_DB", "POSTGRESQL_DATABASE", default=user), **common))
            elif kind == "mysql":
                root_password = _first(env, "MYSQL_ROOT_PASSWORD", "MARIADB_ROOT_PASSWORD")
                empty_root = _first(env, "MYSQL_ALLOW_EMPTY_PASSWORD", "MARIADB_ALLOW_EMPTY_ROOT_PASSWORD").lower() in ("1", "yes", "true")
                app_user = _first(env, "MYSQL_USER", "MARIADB_USER")
                # Root sees every database; the app's own user when root's password isn't known.
                if root_password or empty_root or not app_user:
                    user, password = "root", root_password
                else:
                    user, password = app_user, _first(env, "MYSQL_PASSWORD", "MARIADB_PASSWORD")
                sources.append(Source("mysql", "compose", user=user, password=password,
                                      database=_first(env, "MYSQL_DATABASE", "MARIADB_DATABASE"), **common))
            elif kind == "redis":
                match = re.search(r"--requirepass[ =](\"[^\"]*\"|'[^']*'|\S+)", _command_text(raw.get(service["name"], {})))
                password = match.group(1).strip("\"'") if match else _first(env, "REDIS_PASSWORD")
                sources.append(Source("redis", "compose", password=password, database="0", **common))
            else:
                sources.append(Source(kind, "compose", supported=False,
                                      hint=f"{ENGINE_TITLES[kind]} is not supported yet: open it with its own tool.", **common))
    return sources, errors


def client_for(engine: str, variant: str = "") -> str | None:
    """The database client installed on this computer, for databases outside Docker."""
    names = {"postgres": ["psql"], "mysql": ["mariadb", "mysql"] if variant == "mariadb" else ["mysql", "mariadb"],
             "redis": ["redis-cli"]}.get(engine, [])
    for name in names:
        found = plat.which(name)
        if found:
            return found
    if plat.MAC:
        # Homebrew's libpq and mysql-client are keg-only: installed, but not on PATH.
        kegs = {"postgres": ["libpq/bin/psql"], "mysql": ["mysql-client/bin/mysql", "mariadb/bin/mariadb"],
                "redis": ["redis/bin/redis-cli"]}.get(engine, [])
        paths = [f"{prefix}/opt/{keg}" for keg in kegs for prefix in ("/opt/homebrew", "/usr/local")]
        if engine == "postgres":
            paths.append("/Applications/Postgres.app/Contents/Versions/latest/bin/psql")
        for path in paths:
            if os.path.exists(path):
                return path
    return None


def install_hint(engine: str) -> str:
    client = {"postgres": "psql", "mysql": "mysql", "redis": "redis-cli"}.get(engine, engine)
    if plat.MAC:
        how = {"postgres": "brew install libpq", "mysql": "brew install mysql-client", "redis": "brew install redis"}.get(engine, "")
    elif plat.WINDOWS:
        how = {"postgres": "winget install PostgreSQL.PostgreSQL (its command line tools)", "mysql": "winget install Oracle.MySQL",
               "redis": "use Redis inside WSL or Docker"}.get(engine, "")
    else:
        how = {"postgres": "sudo apt install postgresql-client", "mysql": "sudo apt install mysql-client (or mariadb-client)",
               "redis": "sudo apt install redis-tools"}.get(engine, "")
    return f"{client} is not installed on this computer: {how}." if how else f"{client} is not installed on this computer."


def build_sources(project) -> tuple[list[Source], list[str]]:
    """Every database of the project, each once."""
    sources, errors = compose_sources(project)
    from_compose = list(sources)
    seen_hosts = set()
    for env in project.facts.get("env_dbs", []):
        engine = env.get("engine")
        if engine in ("sqlite", None):
            continue
        rel = env.get("rel", ".env")
        note = f"{rel} ({env.get('from', '')})".replace(" ()", "")
        host = str(env.get("host") or "").lower()
        port = env.get("port")
        target = None
        for source in from_compose:
            if source.engine != engine:
                continue
            if host and host in (str(source.service).lower(), str(source.container_name or "").lower()):
                target = source
            elif host in LOCAL_HOSTS and (port or DEFAULT_PORTS.get(engine)) in source.ports:
                target = source
            if target:
                break
        if target:
            if note not in target.notes:
                target.notes.append(note)
            database = str(env.get("database") or "")
            if database and database != target.database and database not in target.also_databases:
                target.also_databases.append(database)
            continue
        key = (engine, host, port, env.get("user"), env.get("database"))
        if key in seen_hosts:
            continue
        seen_hosts.add(key)
        client = client_for(engine)
        label = f"{env.get('host')}:{port or DEFAULT_PORTS.get(engine, '')}" + (f"/{env.get('database')}" if env.get("database") and engine != "redis" else "")
        sources.append(Source(engine, "host", host=env.get("host") or "127.0.0.1", port=port, user=env.get("user", ""),
                              password=env.get("password", ""), database=str(env.get("database") or ("0" if engine == "redis" else "")),
                              label=f"{label} · {rel}", notes=[note], client=client,
                              supported=engine in ("postgres", "mysql", "redis") and client is not None,
                              hint="" if client else (install_hint(engine) if engine in ("postgres", "mysql", "redis")
                                                      else f"{ENGINE_TITLES.get(engine, engine)} is not supported yet.")))
    for item in project.facts.get("sqlite", []):
        sources.append(Source("sqlite", "file", path=item["path"], database="main", label=item.get("rel") or os.path.basename(item["path"])))
    # SQL databases first (what people open most), Redis after them, what can't be opened last.
    rank = {"postgres": 0, "mysql": 1, "sqlite": 2, "redis": 3}
    sources.sort(key=lambda s: (not s.supported, rank.get(s.engine, 9), s.via != "compose", s.label))
    return sources, errors


def running_states(sources) -> dict:
    """{source id: True / False / None (engine not answering)} for Compose sources; files and hosts get None."""
    by_dir: dict[str, dict | None] = {}
    found = {}
    for source in sources:
        if source.via != "compose":
            continue
        if source.compose_dir not in by_dir:
            by_dir[source.compose_dir] = compose.ps(source.compose_dir)[0]
        states = by_dir[source.compose_dir]
        found[source.id] = None if states is None else (states.get(source.service, {}).get("state") == "running")
    return found


# Statement checks -----------------------------------------------------------------------------------------------

READ_STARTS = {
    "postgres": {"select", "with", "show", "explain", "values", "table"},
    "mysql": {"select", "with", "show", "explain", "describe", "desc", "values", "table"},
    "sqlite": {"select", "with", "explain", "values", "pragma"},
}
FORBIDDEN = re.compile(
    r"\b(read\s+write|into\s+outfile|into\s+dumpfile|"
    r"set_config|pg_terminate_backend|pg_cancel_backend|pg_reload_conf|pg_rotate_logfile|lo_import|lo_export|lo_unlink|"
    r"dblink\w*|pg_file_write|load_extension)\b", re.I)


def split_sql(sql: str, engine: str) -> list[tuple[str, str]]:
    """Statements of `sql` as (text, skeleton). In the skeleton strings and quoted names are emptied ('' "" ``) and
    comments removed, so the checks look at the code only. Knows -- and /* */ comments, MySQL's # comments and
    backslash escapes, Postgres E'' strings and dollar quoting ($$…$$, $tag$…$tag$)."""
    statements, text, skeleton = [], [], []
    i, n = 0, len(sql)
    quote, escapes = None, False
    mysql = engine == "mysql"
    while i < n:
        c = sql[i]
        if quote in ("'", '"', "`"):
            if c == "\\" and escapes and i + 1 < n:
                text.append(sql[i:i + 2])
                i += 2
                continue
            text.append(c)
            if c == quote:
                if i + 1 < n and sql[i + 1] == quote:
                    text.append(quote)
                    i += 2
                    continue
                quote = None
                skeleton.append(c)
            i += 1
            continue
        if quote == "--":
            text.append(c)
            if c == "\n":
                quote = None
                skeleton.append(" ")
            i += 1
            continue
        if quote == "/*":
            if sql.startswith("*/", i):
                text.append("*/")
                i += 2
                quote = None
                skeleton.append(" ")
                continue
            text.append(c)
            i += 1
            continue
        if quote:  # a dollar-quoted string
            if sql.startswith(quote, i):
                text.append(quote)
                skeleton.append("''")
                i += len(quote)
                quote = None
                continue
            text.append(c)
            i += 1
            continue
        if c in ("'", '"', "`"):
            quote = c
            # Backslash escapes: MySQL strings, and Postgres E'…' strings.
            escape_string = engine == "postgres" and c == "'" and i > 0 and sql[i - 1] in "eE" and (i < 2 or not (sql[i - 2].isalnum() or sql[i - 2] == "_"))
            escapes = (mysql and c != "`") or escape_string
            text.append(c)
            skeleton.append(c)
        elif sql.startswith("--", i) or (mysql and c == "#"):
            quote = "--"
            text.append(c)
        elif sql.startswith("/*", i):
            quote = "/*"
            text.append("/*")
            i += 2
            continue
        elif c == "$" and engine == "postgres" and re.match(r"\$([A-Za-z_][A-Za-z0-9_]*)?\$", sql[i:]):
            tag = re.match(r"\$([A-Za-z_][A-Za-z0-9_]*)?\$", sql[i:]).group(0)
            quote = tag
            text.append(tag)
            i += len(tag)
            continue
        elif c == ";":
            statements.append(("".join(text), "".join(skeleton)))
            text, skeleton = [], []
        else:
            text.append(c)
            skeleton.append(c)
        i += 1
    if quote in ("'", '"', "`") or (quote and quote not in ("--", "/*")):
        raise DbError("A quote is not closed.")
    statements.append(("".join(text), "".join(skeleton)))
    return [(t.strip(), k.strip()) for t, k in statements if k.strip()]


def check_read_only(sql: str, engine: str) -> list[str]:
    """The statements of `sql`, or DbError when one of them isn't a reading statement."""
    statements = split_sql(sql, engine)
    if not statements:
        raise DbError("Write a query first.")
    allowed = READ_STARTS[engine]
    for text, skeleton in statements:
        first = re.match(r"\(*\s*([A-Za-z]+)", skeleton)
        word = first.group(1).lower() if first else ""
        if word not in allowed:
            raise DbError(f"Read only: “{(word or text[:20]).upper()}” is not run here. Only "
                          + ", ".join(sorted(w.upper() for w in allowed)) + " statements are.")
        if "\\" in skeleton:
            raise DbError("Read only: client commands (a backslash outside a string) are not run here.")
        bad = FORBIDDEN.search(skeleton)
        if bad:
            raise DbError(f"Read only: “{bad.group(0)}” is not run here.")
        if engine == "sqlite" and word == "pragma" and "=" in skeleton:
            raise DbError("Read only: a PRAGMA that sets a value is not run here.")
    return [text for text, _ in statements]


def check_where(where: str, engine: str) -> str:
    """A WHERE condition from the Data tab: one expression, no second statement, nothing the SQL box would refuse."""
    where = (where or "").strip()
    if not where:
        return ""
    statements = split_sql(where, engine)
    if len(statements) != 1:
        raise DbError("The filter is one condition, without ;")
    text, skeleton = statements[0]
    if "\\" in skeleton or FORBIDDEN.search(skeleton):
        raise DbError("Read only: that filter is not run here.")
    return text


# Quoting --------------------------------------------------------------------------------------------------------

def ident(name: str, engine: str) -> str:
    if engine == "mysql":
        return "`" + str(name).replace("`", "``") + "`"
    return '"' + str(name).replace('"', '""') + '"'


def literal(value: str, engine: str) -> str:
    value = str(value)
    if engine == "mysql":
        value = value.replace("\\", "\\\\")
    return "'" + value.replace("'", "''") + "'"


def qualified(schema: str | None, table: str, engine: str) -> str:
    if engine == "sqlite" or not schema:
        return ident(table, engine)
    return ident(schema, engine) + "." + ident(table, engine)


# Running clients ------------------------------------------------------------------------------------------------

def cell(value) -> str | None:
    if value is None:
        return None
    if isinstance(value, (bytes, bytearray, memoryview)):
        data = bytes(value)
        text = "x'" + data[:CELL_LIMIT // 2].hex() + "'"
        return text + (f"… ({len(data):,} bytes)" if len(data) > CELL_LIMIT // 2 else "")
    text = value if isinstance(value, str) else str(value)
    if len(text) > CELL_LIMIT:
        return text[:CELL_LIMIT] + f"… [cut: {len(text):,} characters in all]"
    return text


class XmlSafe:
    """MySQL's --xml passes control characters and broken UTF-8 through as they are, which no XML parser accepts:
    decode with replacement, drop the control characters XML can't hold, encode again, as the parser reads."""

    BAD = dict.fromkeys(list(range(0, 9)) + [11, 12] + list(range(14, 32)))

    def __init__(self, raw):
        self.raw = raw
        self.decoder = codecs.getincrementaldecoder("utf-8")(errors="replace")

    def read(self, size: int = -1) -> bytes:
        data = self.raw.read(size if size and size > 0 else 65536)
        text = self.decoder.decode(data, final=not data)
        return text.translate(self.BAD).encode("utf-8")


def read_csv(stream, max_rows: int):
    text = io.TextIOWrapper(stream, encoding="utf-8", errors="replace", newline="")
    try:
        reader = csv.reader(text)
        header = next(reader, None)
        if header is None:
            return [], [], False
        rows = []
        for row in reader:
            if len(rows) >= max_rows:
                return header, rows, True
            rows.append([None if value == NULL else cell(value) for value in row])
        return header, rows, False
    finally:
        text.detach()  # the pipe is closed by whoever opened it


def read_xml(stream, max_rows: int):
    columns, rows = [], []
    for _event, element in ET.iterparse(XmlSafe(stream), events=("end",)):
        if element.tag != "row":
            continue
        fields = element.findall("field")
        if not columns:
            columns = [field.get("name", "") for field in fields]
        if len(rows) >= max_rows:
            return columns, rows, True
        rows.append([None if field.get(XSI_NIL) == "true" else cell(field.text or "") for field in fields])
        element.clear()
    return columns, rows, False


def read_lines(stream, max_rows: int):
    lines = []
    text = io.TextIOWrapper(stream, encoding="utf-8", errors="replace", newline="\n")
    try:
        for raw in text:
            if len(lines) >= max_rows:
                return ["line"], lines, True
            lines.append(raw.rstrip("\r\n"))
        return ["line"], lines, False
    finally:
        text.detach()


def explain_error(stderr: str, source: Source, program: str) -> str:
    text = "\n".join(line for line in stderr.strip().splitlines()
                     if "Using a password on the command line" not in line and "[Warning]" not in line).strip()
    lower = text.lower()
    if source.via == "compose":
        if "is not running" in lower or "no container found" in lower or "no such service" in lower:
            return f"The {source.service} container is not running: start it on the Containers page."
        if "cannot connect to the docker daemon" in lower or "docker daemon" in lower or "error during connect" in lower:
            return "The container engine is not running (see Setup)."
        if "executable file not found" in lower or "no such file or directory" in lower and program in lower:
            return f"{program} is not in the {source.service} container."
    if "statement timeout" in lower or "maximum statement execution time exceeded" in lower or "max_statement_time" in lower:
        return f"The query ran longer than {STATEMENT_TIMEOUT_S} s and was stopped."
    if "read-only transaction" in lower or "read only transaction" in lower:
        return "Read only: the panel never changes data.\n" + text
    if source.via == "host" and ("connection refused" in lower or "could not connect" in lower or "can't connect" in lower):
        return f"Nothing answers at {source.host}:{source.port or DEFAULT_PORTS.get(source.engine)}." + (f"\n{text}" if text else "")
    text = re.sub(r"^psql:(<stdin>|):?\d*:?\s*", "", text, flags=re.M)
    return text[:2000] or f"{program} failed without saying why."


def stream_command(argv: list[str], cwd: str | None, env: dict, reader, max_rows: int, timeout: float = STATEMENT_TIMEOUT_S + 10,
                   input_bytes: bytes | None = None):
    """Runs a client and parses its answer while it arrives. Returns (columns, rows, more, stderr, code); stops the
    client once `max_rows` rows are read or `timeout` seconds pass."""
    try:
        process = subprocess.Popen(argv, cwd=cwd, env=env, stdin=subprocess.PIPE if input_bytes is not None else subprocess.DEVNULL,
                                   stdout=subprocess.PIPE, stderr=subprocess.PIPE, creationflags=plat.NO_WINDOW)
    except OSError as error:
        raise DbError(f"Could not start {os.path.basename(argv[0])}: {error}") from error
    if input_bytes is not None:
        def feed():
            try:
                process.stdin.write(input_bytes)
                process.stdin.close()
            except OSError:
                pass
        threading.Thread(target=feed, daemon=True).start()
    errors: list[bytes] = []
    reading = threading.Thread(target=lambda: errors.append(process.stderr.read()), daemon=True)
    reading.start()
    timed_out = []

    def stop():
        timed_out.append(True)
        process.kill()

    timer = threading.Timer(timeout, stop)
    timer.start()
    parsed, problem = None, None
    try:
        parsed = reader(process.stdout, max_rows)
    except (ET.ParseError, csv.Error, ValueError, UnicodeError) as error:
        problem = error
    finally:
        if process.poll() is None and (parsed is None or parsed[2] or problem):
            process.kill()
        code = process.wait()
        timer.cancel()
        reading.join(3)
        for pipe in (process.stdout, process.stderr):
            try:
                pipe.close()
            except OSError:
                pass
    stderr = (errors[0] if errors else b"").decode("utf-8", "replace")
    if timed_out and not (parsed and parsed[2]):
        raise DbError(f"No answer within {int(timeout)} s.")
    if parsed is not None and parsed[2]:
        return parsed[0], parsed[1], True, stderr, 0
    if parsed is None:
        if code != 0:
            return [], [], False, stderr, code
        raise DbError(f"Could not read the answer: {problem}")
    return parsed[0], parsed[1], False, stderr, code


def _environment(source: Source, extra: dict) -> dict:
    env = dict(os.environ)
    env.update({key: str(value) for key, value in extra.items()})
    # `wsl docker …` on Windows: variables reach Linux only when WSLENV names them.
    if source.via == "compose" and compose.cli()[0].lower().startswith("wsl"):
        names = ":".join(f"{key}/u" for key in extra)
        env["WSLENV"] = (env["WSLENV"] + ":" if env.get("WSLENV") else "") + names
    return env


def _prefix(source: Source, env_names: list[str], program: str) -> tuple[list[str], str | None]:
    if source.via == "compose":
        argv = compose.compose_argv("exec", "-T")
        for name in env_names:
            argv += ["-e", name]
        return argv + [source.service, program], source.compose_dir
    client = source.client or client_for(source.engine, source.variant)
    if not client:
        raise DbError(install_hint(source.engine))
    return [client], None


class Answer(dict):
    """{"columns", "rows", "more", "elapsed"}: one result, ready for the page."""


def _answer(columns, rows, more, started) -> Answer:
    return Answer(columns=columns, rows=rows, more=more, elapsed=round((time.time() - started) * 1000))


def run_postgres(source: Source, database: str, sql: str, max_rows: int = ROW_LIMIT) -> Answer:
    extra = {"PGOPTIONS": f"-c default_transaction_read_only=on -c statement_timeout={STATEMENT_TIMEOUT_S * 1000}",
             "PGPASSWORD": source.password or "", "PGCONNECT_TIMEOUT": "8", "PGAPPNAME": "ervin-dev-tools"}
    argv, cwd = _prefix(source, list(extra), "psql")
    if source.via == "host":
        argv += ["-h", source.host, "-p", str(source.port or 5432)]
    argv += ["-X", "-q", "-v", "ON_ERROR_STOP=1", "--csv", "-P", f"null={NULL}", "-U", source.user or "postgres",
             "-d", database or source.database or "postgres", "-c", sql]
    started = time.time()
    columns, rows, more, stderr, code = stream_command(argv, cwd, _environment(source, extra), read_csv, max_rows)
    if code != 0:
        raise DbError(explain_error(stderr, source, "psql"))
    return _answer(columns, rows, more, started)


def run_mysql(source: Source, database: str, sql: str, max_rows: int = ROW_LIMIT) -> Answer:
    limit = (f"SET SESSION max_statement_time={STATEMENT_TIMEOUT_S}" if source.variant == "mariadb"
             else f"SET SESSION MAX_EXECUTION_TIME={STATEMENT_TIMEOUT_S * 1000}")
    extra = {"MYSQL_PWD": source.password or ""}
    if source.via == "host":
        programs = ["mysql"]  # _prefix uses the client found on this computer
    elif source.client:
        programs = [source.client]
    else:
        programs = ["mariadb", "mysql"] if source.variant == "mariadb" else ["mysql", "mariadb"]
    last_error = ""
    for program in programs:
        argv, cwd = _prefix(source, list(extra), program)
        if source.via == "host":
            argv += ["-h", source.host, "-P", str(source.port or 3306), "--protocol=TCP"]
        argv += ["--xml", "--default-character-set=utf8mb4", "--connect-timeout=8",
                 f"--init-command=SET SESSION TRANSACTION READ ONLY; {limit}", "-u", source.user or "root"]
        if source.binary_as_hex:
            argv.append("--binary-as-hex")
        if database or source.database:
            argv += ["-D", database or source.database]
        argv += ["-e", sql]
        started = time.time()
        columns, rows, more, stderr, code = stream_command(argv, cwd, _environment(source, extra), read_xml, max_rows)
        if code == 0:
            if source.via == "compose":
                source.client = program  # a name inside the container, remembered for the next call
            return _answer(columns, rows, more, started)
        lower = stderr.lower()
        if "binary-as-hex" in lower and ("unknown option" in lower or "unknown variable" in lower):
            source.binary_as_hex = False
            return run_mysql(source, database, sql, max_rows)
        last_error = explain_error(stderr, source, program)
        # mariadb images from 11 on have no `mysql`, older ones no `mariadb`: try the other name once.
        if source.via == "compose" and ("executable file not found" in lower or ("not found" in lower and program in lower)):
            continue
        break
    raise DbError(last_error)


def run_sqlite(source: Source, sql: str, max_rows: int = ROW_LIMIT, params: tuple = ()) -> Answer:
    if not source.path or not os.path.exists(source.path):
        raise DbError(f"The file is gone: {source.path}")
    uri = "file:" + pathname2url(os.path.abspath(source.path)) + "?mode=ro"
    started = time.time()
    try:
        connection = sqlite3.connect(uri, uri=True, timeout=5, check_same_thread=False)
    except sqlite3.Error as error:
        raise DbError(f"Can't open {os.path.basename(source.path)}: {error}") from error
    deadline = time.time() + STATEMENT_TIMEOUT_S
    connection.set_progress_handler(lambda: 1 if time.time() > deadline else 0, 20_000)
    try:
        connection.execute("PRAGMA query_only = ON")
        cursor = connection.execute(sql, params)
        columns = [d[0] for d in cursor.description or []]
        fetched = cursor.fetchmany(max_rows + 1)
        rows = [[cell(value) for value in row] for row in fetched[:max_rows]]
        return _answer(columns, rows, len(fetched) > max_rows, started)
    except sqlite3.OperationalError as error:
        if "interrupted" in str(error):
            raise DbError(f"The query ran longer than {STATEMENT_TIMEOUT_S} s and was stopped.") from error
        raise DbError(str(error)) from error
    except sqlite3.Error as error:
        raise DbError(str(error)) from error
    finally:
        connection.close()


def run_sql(source: Source, database: str, sql: str, max_rows: int = ROW_LIMIT) -> Answer:
    if source.engine == "postgres":
        return run_postgres(source, database, sql, max_rows)
    if source.engine == "mysql":
        return run_mysql(source, database, sql, max_rows)
    if source.engine == "sqlite":
        return run_sqlite(source, sql, max_rows)
    raise DbError(f"{ENGINE_TITLES.get(source.engine, source.engine)} has no SQL.")


def column(answer: Answer, index: int = 0) -> list:
    return [row[index] for row in answer["rows"]]


def to_int(value) -> int | None:
    try:
        return int(float(value))
    except (TypeError, ValueError):
        return None


# Browsing -------------------------------------------------------------------------------------------------------

def databases(source: Source) -> dict:
    if source.engine == "postgres":
        found = column(run_postgres(source, source.database or "postgres",
                                    "SELECT datname FROM pg_database WHERE NOT datistemplate AND datallowconn ORDER BY 1", 10_000))
    elif source.engine == "mysql":
        found = column(run_mysql(source, "", "SELECT SCHEMA_NAME FROM information_schema.SCHEMATA ORDER BY SCHEMA_NAME = 'information_schema', "
                                             "SCHEMA_NAME IN ('mysql', 'performance_schema', 'sys'), SCHEMA_NAME", 10_000))
    elif source.engine == "sqlite":
        found = ["main"]
    elif source.engine == "redis":
        found = redis_databases(source)
    else:
        raise DbError(source.hint or "Not supported yet.")
    default = source.database if source.database in found else next((d for d in source.also_databases if d in found), None)
    if default is None:
        system = {"information_schema", "mysql", "performance_schema", "sys", "postgres"}
        default = next((d for d in found if d not in system), found[0] if found else "")
    return {"databases": found, "default": default}


PG_TABLES = """
SELECT n.nspname, c.relname, CASE c.relkind WHEN 'r' THEN 'table' WHEN 'p' THEN 'table' WHEN 'v' THEN 'view'
       WHEN 'm' THEN 'matview' WHEN 'f' THEN 'foreign' END,
       c.reltuples::bigint, pg_total_relation_size(c.oid)
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind IN ('r', 'p', 'v', 'm', 'f') AND NOT c.relispartition
  AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname NOT LIKE 'pg\\_toast%' AND n.nspname NOT LIKE 'pg\\_temp%'
ORDER BY n.nspname = 'public' DESC, 1, 2
"""


def tables(source: Source, database: str, pattern: str = "") -> dict:
    found = []
    if source.engine == "postgres":
        for schema, name, kind, rows, size in run_postgres(source, database, PG_TABLES, 50_000)["rows"]:
            estimate = to_int(rows)
            found.append({"schema": schema, "name": name, "kind": kind, "rows": estimate if estimate is not None and estimate >= 0 else None,
                          "size": to_int(size)})
    elif source.engine == "mysql":
        sql = ("SELECT TABLE_SCHEMA, TABLE_NAME, TABLE_TYPE, TABLE_ROWS, DATA_LENGTH + INDEX_LENGTH FROM information_schema.TABLES "
               f"WHERE TABLE_SCHEMA = {literal(database, 'mysql')} ORDER BY TABLE_NAME")
        for schema, name, kind, rows, size in run_mysql(source, database, sql, 50_000)["rows"]:
            found.append({"schema": schema, "name": name, "kind": "view" if "VIEW" in (kind or "") else "table",
                          "rows": to_int(rows), "size": to_int(size)})
    elif source.engine == "sqlite":
        estimates = {}
        try:
            for table, stat in run_sqlite(source, "SELECT tbl, stat FROM sqlite_stat1 WHERE idx IS NULL OR idx = tbl", 10_000)["rows"]:
                estimates[table] = to_int((stat or "").split(" ")[0])
        except DbError:
            pass
        answer = run_sqlite(source, "SELECT name, type FROM sqlite_master WHERE type IN ('table', 'view') AND name NOT LIKE 'sqlite\\_%' ESCAPE '\\' ORDER BY name", 50_000)
        for name, kind in answer["rows"]:
            found.append({"schema": "main", "name": name, "kind": kind, "rows": estimates.get(name), "size": None})
    elif source.engine == "redis":
        return redis_keys(source, database, pattern or "*")
    else:
        raise DbError(source.hint or "Not supported yet.")
    return {"tables": found, "more": False}


def structure(source: Source, database: str, schema: str, table: str) -> dict:
    if source.engine == "postgres":
        return _pg_structure(source, database, schema, table)
    if source.engine == "mysql":
        return _mysql_structure(source, database, schema or database, table)
    if source.engine == "sqlite":
        return _sqlite_structure(source, table)
    if source.engine == "redis":
        return redis_key_info(source, database, table)
    raise DbError(source.hint or "Not supported yet.")


PG_STRUCTURE = """
SELECT json_build_object(
  'kind', (SELECT relkind FROM pg_class WHERE oid = {rel}::regclass),
  'columns', (SELECT coalesce(json_agg(json_build_object(
      'name', a.attname, 'type', format_type(a.atttypid, a.atttypmod), 'nullable', NOT a.attnotnull,
      'default', pg_get_expr(d.adbin, d.adrelid),
      'pk', EXISTS (SELECT 1 FROM pg_index i WHERE i.indrelid = a.attrelid AND i.indisprimary AND a.attnum = ANY (i.indkey)),
      'fk', (SELECT string_agg(c.confrelid::regclass::text || '.' || quote_ident(fa.attname), ', ')
             FROM pg_constraint c JOIN pg_attribute fa ON fa.attrelid = c.confrelid AND fa.attnum = c.confkey[array_position(c.conkey, a.attnum)]
             WHERE c.conrelid = a.attrelid AND c.contype = 'f' AND a.attnum = ANY (c.conkey))
    ) ORDER BY a.attnum), '[]') FROM pg_attribute a LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
    WHERE a.attrelid = {rel}::regclass AND a.attnum > 0 AND NOT a.attisdropped),
  'indexes', (SELECT coalesce(json_agg(json_build_object('name', i.relname, 'definition', pg_get_indexdef(x.indexrelid),
      'primary', x.indisprimary, 'unique', x.indisunique) ORDER BY NOT x.indisprimary, i.relname), '[]')
    FROM pg_index x JOIN pg_class i ON i.oid = x.indexrelid WHERE x.indrelid = {rel}::regclass),
  'foreign_keys', (SELECT coalesce(json_agg(json_build_object('name', conname, 'definition', pg_get_constraintdef(oid)) ORDER BY conname), '[]')
    FROM pg_constraint WHERE conrelid = {rel}::regclass AND contype = 'f'),
  'referenced_by', (SELECT coalesce(json_agg(json_build_object('table', c.relname, 'schema', n.nspname, 'name', k.conname,
      'definition', pg_get_constraintdef(k.oid)) ORDER BY n.nspname, c.relname), '[]')
    FROM pg_constraint k JOIN pg_class c ON c.oid = k.conrelid JOIN pg_namespace n ON n.oid = c.relnamespace
    WHERE k.confrelid = {rel}::regclass AND k.contype = 'f'),
  'definition', CASE WHEN (SELECT relkind FROM pg_class WHERE oid = {rel}::regclass) IN ('v', 'm') THEN pg_get_viewdef({rel}::regclass, true) END,
  'comment', obj_description({rel}::regclass, 'pg_class')
)
"""


def _pg_structure(source: Source, database: str, schema: str, table: str) -> dict:
    rel = literal(qualified(schema or "public", table, "postgres"), "postgres")
    answer = run_postgres(source, database, PG_STRUCTURE.format(rel=rel), 10)
    data = json.loads(answer["rows"][0][0]) if answer["rows"] and answer["rows"][0][0] else {}
    kinds = {"r": "table", "p": "table", "v": "view", "m": "matview", "f": "foreign"}
    data["kind"] = kinds.get(data.get("kind"), data.get("kind"))
    for item in data.get("columns", []):
        item["fk"] = item.get("fk") or ""
    data["primary_key"] = [c["name"] for c in data.get("columns", []) if c.get("pk")]
    return data


def _mysql_structure(source: Source, database: str, schema: str, table: str) -> dict:
    s, t = literal(schema, "mysql"), literal(table, "mysql")
    columns = run_mysql(source, database, "SELECT c.COLUMN_NAME, c.COLUMN_TYPE, c.IS_NULLABLE, c.COLUMN_DEFAULT, c.COLUMN_KEY, c.EXTRA, "
                        "(SELECT GROUP_CONCAT(CONCAT(k.REFERENCED_TABLE_NAME, '.', k.REFERENCED_COLUMN_NAME) SEPARATOR ', ') "
                        " FROM information_schema.KEY_COLUMN_USAGE k WHERE k.TABLE_SCHEMA = c.TABLE_SCHEMA AND k.TABLE_NAME = c.TABLE_NAME "
                        " AND k.COLUMN_NAME = c.COLUMN_NAME AND k.REFERENCED_TABLE_NAME IS NOT NULL), c.COLUMN_COMMENT "
                        f"FROM information_schema.COLUMNS c WHERE c.TABLE_SCHEMA = {s} AND c.TABLE_NAME = {t} ORDER BY c.ORDINAL_POSITION", 5000)
    indexes = run_mysql(source, database, "SELECT INDEX_NAME, NON_UNIQUE, GROUP_CONCAT(COLUMN_NAME ORDER BY SEQ_IN_INDEX SEPARATOR ', '), INDEX_TYPE "
                        f"FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = {s} AND TABLE_NAME = {t} "
                        "GROUP BY INDEX_NAME, NON_UNIQUE, INDEX_TYPE ORDER BY INDEX_NAME <> 'PRIMARY', INDEX_NAME", 5000)
    outgoing = run_mysql(source, database, "SELECT CONSTRAINT_NAME, GROUP_CONCAT(COLUMN_NAME ORDER BY ORDINAL_POSITION SEPARATOR ', '), "
                         "REFERENCED_TABLE_SCHEMA, REFERENCED_TABLE_NAME, GROUP_CONCAT(REFERENCED_COLUMN_NAME ORDER BY ORDINAL_POSITION SEPARATOR ', ') "
                         f"FROM information_schema.KEY_COLUMN_USAGE WHERE TABLE_SCHEMA = {s} AND TABLE_NAME = {t} AND REFERENCED_TABLE_NAME IS NOT NULL "
                         "GROUP BY CONSTRAINT_NAME, REFERENCED_TABLE_SCHEMA, REFERENCED_TABLE_NAME ORDER BY CONSTRAINT_NAME", 5000)
    incoming = run_mysql(source, database, "SELECT TABLE_SCHEMA, TABLE_NAME, CONSTRAINT_NAME, GROUP_CONCAT(COLUMN_NAME ORDER BY ORDINAL_POSITION SEPARATOR ', '), "
                         "GROUP_CONCAT(REFERENCED_COLUMN_NAME ORDER BY ORDINAL_POSITION SEPARATOR ', ') FROM information_schema.KEY_COLUMN_USAGE "
                         f"WHERE REFERENCED_TABLE_SCHEMA = {s} AND REFERENCED_TABLE_NAME = {t} "
                         "GROUP BY TABLE_SCHEMA, TABLE_NAME, CONSTRAINT_NAME ORDER BY TABLE_NAME", 5000)
    kind = column(run_mysql(source, database, f"SELECT TABLE_TYPE FROM information_schema.TABLES WHERE TABLE_SCHEMA = {s} AND TABLE_NAME = {t}", 5))
    definition = None
    if kind and "VIEW" in (kind[0] or ""):
        found = column(run_mysql(source, database, f"SELECT VIEW_DEFINITION FROM information_schema.VIEWS WHERE TABLE_SCHEMA = {s} AND TABLE_NAME = {t}", 5))
        definition = found[0] if found else None
    data = {
        "kind": "view" if definition is not None or (kind and "VIEW" in (kind[0] or "")) else "table",
        "columns": [{"name": r[0], "type": r[1], "nullable": r[2] == "YES", "default": r[3], "pk": r[4] == "PRI",
                     "fk": r[6] or "", "extra": r[5] or "", "comment": r[7] or ""} for r in columns["rows"]],
        "indexes": [{"name": r[0], "primary": r[0] == "PRIMARY", "unique": r[1] == "0",
                     "definition": f"PRIMARY KEY ({r[2]})" if r[0] == "PRIMARY" else f"{'UNIQUE ' if r[1] == '0' else ''}INDEX {r[0]} USING {r[3]} ({r[2]})"}
                    for r in indexes["rows"]],
        "foreign_keys": [{"name": r[0], "definition": f"FOREIGN KEY ({r[1]}) REFERENCES {r[2]}.{r[3]}({r[4]})"} for r in outgoing["rows"]],
        "referenced_by": [{"schema": r[0], "table": r[1], "name": r[2], "definition": f"FOREIGN KEY ({r[3]}) REFERENCES {table}({r[4]})"} for r in incoming["rows"]],
        "definition": definition,
    }
    data["primary_key"] = [c["name"] for c in data["columns"] if c["pk"]]
    return data


def _sqlite_structure(source: Source, table: str) -> dict:
    info = run_sqlite(source, "SELECT name, type, \"notnull\", dflt_value, pk FROM pragma_table_info(?) ORDER BY cid", 5000, (table,))
    fks = run_sqlite(source, 'SELECT id, "from", "table", "to" FROM pragma_foreign_key_list(?) ORDER BY id, seq', 5000, (table,))
    targets: dict[str, list[str]] = {}
    grouped: dict[str, list] = {}
    for fk_id, source_column, target, target_column in fks["rows"]:
        targets.setdefault(source_column, []).append(f"{target}.{target_column}" if target_column else target)
        grouped.setdefault(fk_id, []).append((source_column, target, target_column))
    master = run_sqlite(source, "SELECT type, name, tbl_name, sql FROM sqlite_master WHERE tbl_name = ? OR name = ?", 5000, (table, table))
    kind, definition, indexes, create = "table", None, [], None
    for kind_name, name, _tbl, sql in master["rows"]:
        if name == table:
            kind = kind_name
            definition = sql if kind_name == "view" else None
            create = sql
        elif kind_name == "index":
            indexes.append({"name": name, "definition": sql or f"(made by a constraint: {name})", "primary": False,
                            "unique": "UNIQUE" in (sql or "").upper() or name.startswith("sqlite_autoindex")})
    referenced = []
    for other in column(run_sqlite(source, "SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite\\_%' ESCAPE '\\'", 50_000)):
        for row in run_sqlite(source, 'SELECT id, "from", "table", "to" FROM pragma_foreign_key_list(?)', 5000, (other,))["rows"]:
            if row[2] == table:
                referenced.append({"schema": "main", "table": other, "name": f"fk {row[0]}", "definition": f"FOREIGN KEY ({row[1]}) REFERENCES {table}({row[3] or ''})"})
    columns = [{"name": r[0], "type": r[1] or "", "nullable": r[2] in ("0", None), "default": r[3], "pk": to_int(r[4]) not in (0, None),
                "fk": ", ".join(targets.get(r[0], []))} for r in info["rows"]]
    return {
        "kind": kind, "columns": columns, "indexes": indexes, "definition": definition,
        "foreign_keys": [{"name": f"fk {key}", "definition": "FOREIGN KEY ({}) REFERENCES {}({})".format(
            ", ".join(p[0] for p in parts), parts[0][1], ", ".join(p[2] or "" for p in parts))} for key, parts in grouped.items()],
        "referenced_by": referenced,
        "primary_key": [r[0] for r in sorted((r for r in info["rows"] if to_int(r[4])), key=lambda r: to_int(r[4]))],
        "sql": create if kind == "table" else None,
    }


_primary_keys: dict[tuple, tuple[float, list[str]]] = {}


def primary_key(source: Source, database: str, schema: str, table: str) -> list[str]:
    key = (source.id, database, schema, table)
    cached = _primary_keys.get(key)
    if cached and time.time() - cached[0] < 120:
        return cached[1]
    if source.engine == "postgres":
        rel = literal(qualified(schema or "public", table, "postgres"), "postgres")
        found = column(run_postgres(source, database, "SELECT a.attname FROM pg_index i JOIN pg_attribute a ON a.attrelid = i.indrelid "
                                    f"AND a.attnum = ANY (i.indkey) WHERE i.indrelid = {rel}::regclass AND i.indisprimary "
                                    "ORDER BY array_position(i.indkey, a.attnum)", 100))
    elif source.engine == "mysql":
        found = column(run_mysql(source, database, "SELECT COLUMN_NAME FROM information_schema.KEY_COLUMN_USAGE WHERE CONSTRAINT_NAME = 'PRIMARY' "
                                 f"AND TABLE_SCHEMA = {literal(schema or database, 'mysql')} AND TABLE_NAME = {literal(table, 'mysql')} ORDER BY ORDINAL_POSITION", 100))
    elif source.engine == "sqlite":
        found = [r[0] for r in sorted(run_sqlite(source, "SELECT name, pk FROM pragma_table_info(?) WHERE pk > 0", 100, (table,))["rows"],
                                      key=lambda r: to_int(r[1]) or 0)]
    else:
        found = []
    _primary_keys[key] = (time.time(), found)
    return found


def rows(source: Source, database: str, schema: str, table: str, where: str = "", order: str = "", descending: bool = False,
         limit: int = 100, offset: int = 0) -> dict:
    if source.engine == "redis":
        return redis_value(source, database, table, limit, offset)
    engine = source.engine
    limit = max(1, min(int(limit or 100), 1000))
    offset = max(0, int(offset or 0))
    condition = check_where(where, engine)
    sql = f"SELECT * FROM {qualified(schema, table, engine)}"
    if condition:
        sql += f" WHERE ({condition})"
    order_by = [order] if order else primary_key(source, database, schema, table)
    if order_by:
        direction = " DESC" if descending else ""
        sql += " ORDER BY " + ", ".join(ident(name, engine) + direction for name in order_by)
    sql += f" LIMIT {limit + 1}" + (f" OFFSET {offset}" if offset else "")
    answer = run_sql(source, database, sql, limit)
    if not answer["columns"]:
        # MySQL says nothing about the columns of an empty answer: take them from the table.
        answer["columns"] = [c["name"] for c in structure(source, database, schema, table).get("columns", [])]
    answer.update(offset=offset, limit=limit, order=order_by, descending=descending, sql=sql)
    return answer


def count(source: Source, database: str, schema: str, table: str, where: str = "") -> int | None:
    condition = check_where(where, source.engine)
    sql = f"SELECT count(*) FROM {qualified(schema, table, source.engine)}" + (f" WHERE ({condition})" if condition else "")
    found = column(run_sql(source, database, sql, 2))
    return to_int(found[0]) if found else None


def query(source: Source, database: str, sql: str) -> dict:
    """The SQL box: each reading statement run on its own, every answer returned (Postgres would only give the last)."""
    if source.engine == "redis":
        return redis_commands(source, database, sql)
    statements = check_read_only(sql, source.engine)
    if len(statements) > 20:
        raise DbError("At most 20 statements at once.")
    started = time.time()
    results = []
    for statement in statements:
        answer = run_sql(source, database, statement, ROW_LIMIT)
        answer["statement"] = statement
        results.append(answer)
    return {"results": results, "elapsed": round((time.time() - started) * 1000)}


# Redis ----------------------------------------------------------------------------------------------------------

REDIS_READ = {
    "GET", "MGET", "STRLEN", "GETRANGE", "SUBSTR", "HGET", "HGETALL", "HKEYS", "HVALS", "HLEN", "HMGET", "HSCAN", "HEXISTS",
    "HSTRLEN", "HRANDFIELD", "LRANGE", "LLEN", "LINDEX", "LPOS", "SMEMBERS", "SCARD", "SISMEMBER", "SMISMEMBER", "SSCAN",
    "SRANDMEMBER", "SINTER", "SUNION", "SDIFF", "SINTERCARD", "ZRANGE", "ZREVRANGE", "ZRANGEBYSCORE", "ZREVRANGEBYSCORE",
    "ZRANGEBYLEX", "ZREVRANGEBYLEX", "ZSCORE", "ZMSCORE", "ZCARD", "ZCOUNT", "ZLEXCOUNT", "ZRANK", "ZREVRANK", "ZSCAN",
    "ZRANDMEMBER", "XRANGE", "XREVRANGE", "XLEN", "XINFO", "XPENDING", "TYPE", "TTL", "PTTL", "EXPIRETIME", "PEXPIRETIME",
    "EXISTS", "SCAN", "KEYS", "DBSIZE", "INFO", "PING", "ECHO", "TIME", "LASTSAVE", "RANDOMKEY", "BITCOUNT", "BITPOS",
    "GETBIT", "PFCOUNT", "GEOPOS", "GEODIST", "GEOHASH", "GEOSEARCH", "GEORADIUS_RO", "GEORADIUSBYMEMBER_RO",
    "JSON.GET", "JSON.TYPE", "JSON.MGET", "JSON.OBJKEYS", "JSON.OBJLEN", "JSON.ARRLEN", "JSON.STRLEN", "LCS",
}
REDIS_READ_SUBCOMMANDS = {"MEMORY": {"USAGE", "STATS", "DOCTOR"}, "OBJECT": {"ENCODING", "FREQ", "IDLETIME", "REFCOUNT"},
                          "CONFIG": {"GET"}, "CLIENT": {"LIST", "INFO", "GETNAME"}, "COMMAND": {"COUNT", "INFO", "DOCS", "LIST"}}
REDIS_ESCAPES = {"n": "\n", "r": "\r", "t": "\t", "b": "\b", "a": "\a", '"': '"', "\\": "\\"}


def redis_split(line: str) -> list[str]:
    """A redis-cli command line as its arguments: spaces split them, "…" with \\n \\xHH escapes and '…' quote them."""
    args, i, n = [], 0, len(line)
    while i < n:
        while i < n and line[i].isspace():
            i += 1
        if i >= n:
            break
        current = []
        if line[i] == '"':
            i += 1
            while True:
                if i >= n:
                    raise DbError("A quote is not closed.")
                c = line[i]
                if c == "\\" and i + 1 < n:
                    nxt = line[i + 1]
                    if nxt == "x" and i + 3 < n and re.match(r"[0-9a-fA-F]{2}", line[i + 2:i + 4]):
                        current.append(chr(int(line[i + 2:i + 4], 16)))
                        i += 4
                        continue
                    current.append(REDIS_ESCAPES.get(nxt, nxt))
                    i += 2
                    continue
                if c == '"':
                    i += 1
                    break
                current.append(c)
                i += 1
        elif line[i] == "'":
            i += 1
            while True:
                if i >= n:
                    raise DbError("A quote is not closed.")
                c = line[i]
                if c == "\\" and i + 1 < n and line[i + 1] == "'":
                    current.append("'")
                    i += 2
                    continue
                if c == "'":
                    i += 1
                    break
                current.append(c)
                i += 1
        else:
            while i < n and not line[i].isspace():
                current.append(line[i])
                i += 1
        args.append("".join(current))
    return args


def check_redis(args: list[str]) -> None:
    if not args:
        raise DbError("Write a command first.")
    name = args[0].upper()
    if name in REDIS_READ:
        return
    if name in REDIS_READ_SUBCOMMANDS and len(args) > 1 and args[1].upper() in REDIS_READ_SUBCOMMANDS[name]:
        return
    raise DbError(f"Read only: {name} is not run here. Reading commands such as GET, HGETALL, LRANGE, SMEMBERS, ZRANGE, "
                  "XRANGE, TYPE, TTL, SCAN and INFO are.")


def redis_call(source: Source, database: str, args: list[str], json_mode: bool = True, max_rows: int = 100_000) -> str:
    """One redis-cli command; its output. --json (redis-cli 7+) gives unambiguous answers; older clients fall back
    to their quoted --no-raw output."""
    extra = {"REDISCLI_AUTH": source.password} if source.password else {}
    argv, cwd = _prefix(source, list(extra), "redis-cli")
    if source.via == "host":
        argv += ["-h", source.host, "-p", str(source.port or 6379)]
    use_json = json_mode and getattr(source, "redis_json", True)
    argv += ["-n", str(to_int(database) or 0), "--json" if use_json else "--no-raw"] + list(args)
    _columns, lines, more, stderr, code = stream_command(argv, cwd, _environment(source, extra), read_lines, max_rows)
    output = "\n".join(lines)
    lower = (stderr + output[:200]).lower()
    if use_json and ("unrecognized option" in lower or "bad number of args" in lower) and "--json" in lower:
        source.redis_json = False
        return redis_call(source, database, args, json_mode, max_rows)
    if code != 0:
        raise DbError(explain_error(stderr or output, source, "redis-cli"))
    if output.startswith(("error:", "(error)")) or output.startswith(("NOAUTH", "WRONGPASS", "ERR ")):
        message = output.split(":", 1)[1].strip().strip('"') if output.startswith("error:") else output
        raise DbError(message)
    return output + ("\n…" if more else "")


def redis_json(text: str):
    try:
        return json.loads(text)
    except ValueError:
        return text


def parse_noraw(text: str):
    """redis-cli --no-raw output of a flat answer: `1) "a"` lines, `(integer) 3`, `(nil)`, a quoted string."""
    def unquote(value: str):
        value = value.strip()
        if value == "(nil)":
            return None
        if value.startswith("(integer) "):
            return to_int(value[10:])
        if value.startswith('"') and value.endswith('"'):
            return "".join(redis_split(value)) if value != '""' else ""
        return value

    lines = [line for line in text.splitlines() if line.strip()]
    if not lines:
        return []
    if lines == ["(empty array)"] or lines == ["(empty list or set)"]:
        return []
    if re.match(r"^\s*1\) ", lines[0]):
        return [unquote(re.sub(r"^\s*\d+\)\s?", "", line)) for line in lines]
    return unquote(text)


def redis_value_of(source: Source, database: str, args: list[str]):
    output = redis_call(source, database, args)
    return redis_json(output) if getattr(source, "redis_json", True) else parse_noraw(output)


def redis_databases(source: Source) -> list[str]:
    output = redis_call(source, "0", ["INFO", "keyspace"], json_mode=False)
    found = re.findall(r"^db(\d+):keys=(\d+)", output, re.M)
    names = [number for number, _ in found]
    default = str(to_int(source.database) or 0)
    if default not in names:
        names.insert(0, default)
    return sorted(set(names), key=int)


def redis_keys(source: Source, database: str, pattern: str = "*", cap: int = 1000) -> dict:
    extra = {"REDISCLI_AUTH": source.password} if source.password else {}
    argv, cwd = _prefix(source, list(extra), "redis-cli")
    if source.via == "host":
        argv += ["-h", source.host, "-p", str(source.port or 6379)]
    argv += ["-n", str(to_int(database) or 0), "--scan", "--pattern", pattern or "*", "--count", "1000"]
    _columns, keys, more, stderr, code = stream_command(argv, cwd, _environment(source, extra), read_lines, cap)
    if code != 0:
        raise DbError(explain_error(stderr, source, "redis-cli"))
    unique = sorted(set(keys))
    return {"tables": [{"schema": "", "name": key, "kind": "key", "rows": None, "size": None} for key in unique], "more": more}


REDIS_LENGTH = {"string": "STRLEN", "hash": "HLEN", "list": "LLEN", "set": "SCARD", "zset": "ZCARD", "stream": "XLEN"}


def redis_quote(arg: str) -> str:
    """One argument for a redis-cli line read from stdin."""
    out = []
    for c in arg:
        if c in ('"', "\\"):
            out.append("\\" + c)
        elif c == "\n":
            out.append("\\n")
        elif c == "\r":
            out.append("\\r")
        elif c == "\t":
            out.append("\\t")
        elif ord(c) < 32 or ord(c) == 127:
            out.append(f"\\x{ord(c):02x}")
        else:
            out.append(c)
    return '"' + "".join(out) + '"'


def redis_batch(source: Source, database: str, commands: list[list[str]]) -> list:
    """Several commands in one redis-cli call (one container start instead of one each), answers in order. Needs
    --json, where every answer is one line; without it each command runs on its own."""
    if not getattr(source, "redis_json", True):
        return [redis_value_of(source, database, args) for args in commands]
    extra = {"REDISCLI_AUTH": source.password} if source.password else {}
    argv, cwd = _prefix(source, list(extra), "redis-cli")
    if source.via == "host":
        argv += ["-h", source.host, "-p", str(source.port or 6379)]
    argv += ["-n", str(to_int(database) or 0), "--json"]
    lines = "".join(" ".join(redis_quote(a) for a in args) + "\n" for args in commands).encode("utf-8")
    _columns, output, _more, stderr, code = stream_command(argv, cwd, _environment(source, extra), read_lines, 10_000, input_bytes=lines)
    lower = (stderr + "\n".join(output[:2])).lower()
    if "unrecognized option" in lower and "--json" in lower:
        source.redis_json = False
        return redis_batch(source, database, commands)
    if code != 0:
        raise DbError(explain_error(stderr, source, "redis-cli"))
    answers = []
    for line in output[:len(commands)]:
        if line.startswith("error:"):
            answers.append(DbError(line[6:].strip().strip('"')))
        else:
            answers.append(redis_json(line))
    if answers and isinstance(answers[0], DbError) and ("NOAUTH" in str(answers[0]) or "WRONGPASS" in str(answers[0])):
        raise answers[0]
    return answers + [None] * (len(commands) - len(answers))


def redis_key_info(source: Source, database: str, key: str) -> dict:
    kind, ttl, memory, encoding = redis_batch(source, database, [["TYPE", key], ["TTL", key], ["MEMORY", "USAGE", key], ["OBJECT", "ENCODING", key]])
    if isinstance(kind, DbError):
        raise kind
    if kind == "none":
        raise DbError(f"The key {key} is gone.")
    info = {"kind": kind, "ttl": ttl if not isinstance(ttl, DbError) else None,
            "memory": to_int(memory) if not isinstance(memory, DbError) else None,
            "encoding": encoding if not isinstance(encoding, DbError) else None, "length": None}
    if kind in REDIS_LENGTH:
        info["length"] = to_int(redis_value_of(source, database, [REDIS_LENGTH[kind], key]))
    return {"redis": info, "columns": [], "indexes": [], "foreign_keys": [], "referenced_by": [], "primary_key": [], "kind": kind}


def redis_value(source: Source, database: str, key: str, limit: int = 100, offset: int = 0) -> dict:
    started = time.time()
    limit = max(1, min(int(limit or 100), 1000))
    offset = max(0, int(offset or 0))
    kind = redis_value_of(source, database, ["TYPE", key])
    more = False
    if kind == "string":
        value = redis_value_of(source, database, ["GET", key])
        columns, rows = ["value"], [[cell(value if isinstance(value, str) else json.dumps(value))]]
    elif kind == "hash":
        value = redis_value_of(source, database, ["HGETALL", key])
        pairs = list(value.items()) if isinstance(value, dict) else list(zip(value[::2], value[1::2])) if isinstance(value, list) else []
        columns, rows = ["field", "value"], [[cell(f), cell(v)] for f, v in pairs[offset:offset + limit]]
        more = len(pairs) > offset + limit
    elif kind == "list":
        value = redis_value_of(source, database, ["LRANGE", key, str(offset), str(offset + limit)])
        value = value if isinstance(value, list) else []
        more = len(value) > limit
        columns, rows = ["index", "value"], [[str(offset + i), cell(v)] for i, v in enumerate(value[:limit])]
    elif kind == "set":
        value = redis_value_of(source, database, ["SMEMBERS", key])
        value = sorted(value, key=str) if isinstance(value, list) else []
        columns, rows = ["member"], [[cell(v)] for v in value[offset:offset + limit]]
        more = len(value) > offset + limit
    elif kind == "zset":
        value = redis_value_of(source, database, ["ZRANGE", key, str(offset), str(offset + limit), "WITHSCORES"])
        value = value if isinstance(value, list) else []
        pairs = [tuple(v) for v in value] if value and isinstance(value[0], list) else list(zip(value[::2], value[1::2]))
        more = len(pairs) > limit
        columns, rows = ["member", "score"], [[cell(m), cell(s)] for m, s in pairs[:limit]]
    elif kind == "stream":
        if not getattr(source, "redis_json", True):
            raise DbError("Streams need redis-cli 7 or newer.")
        value = redis_value_of(source, database, ["XREVRANGE", key, "+", "-", "COUNT", str(limit)])
        columns = ["id", "fields"]
        rows = [[cell(entry[0]), cell(json.dumps(dict(zip(entry[1][::2], entry[1][1::2])), ensure_ascii=False))] for entry in (value or [])]
    elif kind == "none":
        raise DbError(f"The key {key} is gone.")
    else:
        value = redis_call(source, database, ["TYPE", key])
        columns, rows = ["note"], [[f"A {kind} key: open it with a command in the Commands tab."]]
    answer = _answer(columns, rows, more, started)
    answer.update(offset=offset, limit=limit, order=[], descending=False, kind=kind)
    return answer


def redis_commands(source: Source, database: str, text: str) -> dict:
    lines = [line.strip() for line in text.splitlines() if line.strip() and not line.strip().startswith("#")]
    if not lines:
        raise DbError("Write a command first.")
    if len(lines) > 20:
        raise DbError("At most 20 commands at once.")
    commands = [redis_split(line) for line in lines]
    for args in commands:
        check_redis(args)
    started = time.time()
    results = []
    for line, args in zip(lines, commands):
        json_mode = args[0].upper() not in ("INFO", "CLIENT", "MEMORY") or (len(args) > 1 and args[1].upper() == "USAGE")
        output = redis_call(source, database, args, json_mode=json_mode)
        value = redis_json(output) if json_mode and getattr(source, "redis_json", True) else output
        results.append({**_redis_table(value), "statement": line})
    return {"results": results, "elapsed": round((time.time() - started) * 1000)}


def _redis_table(value) -> dict:
    """A Redis answer as a small table for the page."""
    if isinstance(value, dict):
        return {"columns": ["field", "value"], "rows": [[cell(k), cell(v if isinstance(v, str) else json.dumps(v))] for k, v in value.items()], "more": False}
    if isinstance(value, list):
        if value and all(isinstance(v, list) for v in value):
            width = max(len(v) for v in value)
            return {"columns": [f"#{i + 1}" for i in range(width)],
                    "rows": [[cell(x if isinstance(x, str) or x is None else json.dumps(x)) for x in v] + [None] * (width - len(v)) for v in value], "more": False}
        return {"columns": ["value"], "rows": [[cell(v if isinstance(v, str) or v is None else json.dumps(v))] for v in value], "more": False}
    if isinstance(value, str) and "\n" in value:
        return {"columns": ["line"], "rows": [[cell(line)] for line in value.splitlines()], "more": False}
    return {"columns": ["value"], "rows": [[cell(value if isinstance(value, str) or value is None else json.dumps(value))]], "more": False}
