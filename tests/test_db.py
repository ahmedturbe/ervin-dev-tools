"""Tests for the Database part: statement checks, quoting, the client output readers, finding a project's databases,
and SQLite end to end. No container is needed.

The live test at the bottom runs against real Postgres, MySQL and Redis containers only when EDT_DB_SELFTEST
names a folder with a running Compose stack made for it (services pg, my, cache; see its docstring).
"""

from __future__ import annotations

import io
import os
import sqlite3
import sys
import tempfile
import unittest
from unittest import mock

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

from ervin_dev_tools.core import db  # noqa: E402


class FakeProject:
    def __init__(self, path, compose_dirs=(), facts=None):
        self.path = path
        self.id = "fake" + str(abs(hash(path)))[:8]
        self._dirs = list(compose_dirs)
        self.facts = {"env_dbs": [], "sqlite": [], **(facts or {})}

    def compose_dirs(self):
        return self._dirs


class SplitAndCheck(unittest.TestCase):
    def test_semicolons_inside_strings_comments_and_dollar_quotes_do_not_split(self):
        sql = "SELECT 'a;b', \"c;d\" -- e;f\n; SELECT $$g;h$$, $x$i;j$x$ /* k;l */; SELECT 1"
        statements = db.split_sql(sql, "postgres")
        self.assertEqual(len(statements), 3)
        self.assertEqual(statements[1][0], "SELECT $$g;h$$, $x$i;j$x$ /* k;l */")
        self.assertNotIn("g;h", statements[1][1])

    def test_doubled_quotes_and_backslashes(self):
        self.assertEqual(len(db.split_sql("SELECT 'it''s; fine'", "postgres")), 1)
        # MySQL: a backslash escapes the quote; Postgres plain strings don't, its E'' strings do.
        self.assertEqual(len(db.split_sql(r"SELECT 'a\'; b'", "mysql")), 1)
        self.assertEqual(len(db.split_sql(r"SELECT 'a\'; SELECT 2", "postgres")), 2)
        self.assertEqual(len(db.split_sql(r"SELECT E'a\'; b'", "postgres")), 1)
        self.assertEqual(len(db.split_sql("SELECT 1 # c;d\n", "mysql")), 1)

    def test_unclosed_quote_is_refused(self):
        with self.assertRaises(db.DbError):
            db.split_sql("SELECT 'open", "postgres")

    def test_reading_statements_pass(self):
        for engine, sql in [("postgres", "with x as (select 1) select * from x"), ("postgres", "EXPLAIN SELECT 1"),
                            ("postgres", "(SELECT 1) UNION (SELECT 2)"), ("mysql", "SHOW TABLES"), ("mysql", "DESCRIBE t"),
                            ("sqlite", "PRAGMA table_info(t)"), ("postgres", "SELECT 'DROP TABLE x; DELETE'"),
                            ("mysql", "SELECT @@session.transaction_read_only")]:
            self.assertTrue(db.check_read_only(sql, engine), sql)

    def test_writing_statements_are_refused(self):
        for engine, sql in [("postgres", "DELETE FROM t"), ("postgres", "SELECT 1; DROP TABLE t"), ("postgres", "UPDATE t SET a = 1"),
                            ("postgres", "BEGIN READ WRITE"), ("postgres", "SELECT set_config('default_transaction_read_only', 'off', false)"),
                            ("mysql", "SELECT * FROM t INTO OUTFILE '/tmp/x'"), ("mysql", "select 1 \\! rm -rf /"),
                            ("mysql", "system ls"), ("postgres", "COPY t TO '/tmp/x'"), ("sqlite", "PRAGMA journal_mode = WAL"),
                            ("sqlite", "ATTACH DATABASE 'x' AS y"), ("postgres", "SET search_path = x"), ("postgres", "   ")]:
            with self.assertRaises(db.DbError, msg=sql):
                db.check_read_only(sql, engine)

    def test_where_filter(self):
        self.assertEqual(db.check_where(" email LIKE '%;%' ", "postgres"), "email LIKE '%;%'")
        self.assertEqual(db.check_where("", "mysql"), "")
        for bad in ["1=1; DROP TABLE t", "1=1 \\! ls"]:
            with self.assertRaises(db.DbError):
                db.check_where(bad, "mysql")


class Quoting(unittest.TestCase):
    def test_identifiers(self):
        self.assertEqual(db.ident('we"ird', "postgres"), '"we""ird"')
        self.assertEqual(db.ident("we`ird", "mysql"), "`we``ird`")
        self.assertEqual(db.qualified("crm", "leads", "postgres"), '"crm"."leads"')
        self.assertEqual(db.qualified("main", "users", "sqlite"), '"users"')

    def test_literals(self):
        self.assertEqual(db.literal("it's", "postgres"), "'it''s'")
        self.assertEqual(db.literal("a\\'b", "mysql"), "'a\\\\''b'")
        self.assertEqual(db.literal("a\\b", "postgres"), "'a\\b'")


class Readers(unittest.TestCase):
    def test_csv_with_nulls_quotes_and_newlines(self):
        data = 'id,name,note\n1,Ana,\\N\n2,"Šećer, Đ","multi\nline ""q"""\n'.encode("utf-8")
        columns, rows, more = db.read_csv(io.BytesIO(data), 100)
        self.assertEqual(columns, ["id", "name", "note"])
        self.assertEqual(rows, [["1", "Ana", None], ["2", "Šećer, Đ", 'multi\nline "q"']])
        self.assertFalse(more)
        _, rows, more = db.read_csv(io.BytesIO(data), 1)
        self.assertEqual(len(rows), 1)
        self.assertTrue(more)

    def test_xml_nil_entities_control_characters_and_broken_utf8(self):
        data = ('<?xml version="1.0"?>\n<resultset statement="x" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">'
                '<row><field name="a">1</field><field name="b" xsi:nil="true" /><field name="c">&lt;t&gt; &amp;</field></row>'
                '<row><field name="a">2</field><field name="b">ctrl\x01x</field><field name="c">').encode("utf-8") + b"\xff\xfe" + b"</field></row></resultset>"
        columns, rows, more = db.read_xml(io.BytesIO(data), 100)
        self.assertEqual(columns, ["a", "b", "c"])
        self.assertEqual(rows[0], ["1", None, "<t> &"])
        self.assertEqual(rows[1][1], "ctrlx")
        self.assertIn("\ufffd", rows[1][2])
        self.assertFalse(more)

    def test_empty_xml_answer(self):
        data = b'<?xml version="1.0"?>\n<resultset statement="x" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"></resultset>'
        self.assertEqual(db.read_xml(io.BytesIO(data), 10), ([], [], False))

    def test_long_values_and_bytes_are_cut(self):
        self.assertTrue(db.cell("x" * (db.CELL_LIMIT + 5)).endswith("characters in all]"))
        self.assertEqual(db.cell(b"\x00\xff"), "x'00ff'")
        self.assertIsNone(db.cell(None))
        self.assertEqual(db.cell(1.5), "1.5")

    def test_stream_stops_after_the_row_limit(self):
        script = "import sys\nsys.stdout.write('n\\n')\nfor i in range(200000): sys.stdout.write(str(i) + '\\n')\n"
        columns, rows, more, _, code = db.stream_command([sys.executable, "-c", script], None, dict(os.environ), db.read_csv, 10)
        self.assertEqual((columns, len(rows), more), (["n"], 10, True))

    def test_stream_reports_a_failing_client(self):
        script = "import sys\nsys.stderr.write('ERROR:  relation \"x\" does not exist')\nsys.exit(1)\n"
        _, rows, more, stderr, code = db.stream_command([sys.executable, "-c", script], None, dict(os.environ), db.read_csv, 10)
        self.assertEqual((rows, more, code), ([], False, 1))
        self.assertIn("does not exist", stderr)


class Redis(unittest.TestCase):
    def test_split_like_redis_cli(self):
        self.assertEqual(db.redis_split('HGET "user:1" \'city name\''), ["HGET", "user:1", "city name"])
        self.assertEqual(db.redis_split('GET "a\\nb\\x41"'), ["GET", "a\nbA"])
        with self.assertRaises(db.DbError):
            db.redis_split('GET "open')

    def test_quote_round_trip(self):
        for value in ["plain", "with space", 'q"uote', "back\\slash", "new\nline", "tab\t", "šećer", "\x01"]:
            self.assertEqual(db.redis_split(db.redis_quote(value)), [value])

    def test_only_reading_commands(self):
        for ok in (["GET", "k"], ["hgetall", "k"], ["MEMORY", "USAGE", "k"], ["CONFIG", "GET", "maxmemory"]):
            db.check_redis(ok)
        for bad in (["SET", "k", "v"], ["DEL", "k"], ["FLUSHALL"], ["CONFIG", "SET", "x", "y"], ["EVAL", "x", "0"], []):
            with self.assertRaises(db.DbError):
                db.check_redis(bad)

    def test_no_raw_answers(self):
        self.assertEqual(db.parse_noraw('1) "name"\n2) "Sarajevo\\ntwo"'), ["name", "Sarajevo\ntwo"])
        self.assertEqual(db.parse_noraw("(integer) 42"), 42)
        self.assertIsNone(db.parse_noraw("(nil)"))
        self.assertEqual(db.parse_noraw('"hello"'), "hello")
        self.assertEqual(db.parse_noraw("zset"), "zset")

    def test_answers_as_tables(self):
        self.assertEqual(db._redis_table({"a": "1"})["rows"], [["a", "1"]])
        self.assertEqual(db._redis_table([["m", 1.5]])["columns"], ["#1", "#2"])
        self.assertEqual(db._redis_table("# Keyspace\ndb0:keys=1")["columns"], ["line"])


COMPOSE = {"services": {
    "pg": {"image": "postgis/postgis:18-3.6", "environment": {"POSTGRES_PASSWORD": "pw"}, "ports": [{"published": "54321", "target": 5432}]},
    "app_db": {"image": "mysql:8.0", "environment": {"MYSQL_USER": "app", "MYSQL_PASSWORD": "apw", "MYSQL_DATABASE": "shop"}},
    "maria": {"image": "mariadb:11", "environment": {"MARIADB_ROOT_PASSWORD": "maria-pw", "MARIADB_DATABASE": "m"}},
    "cache": {"image": "redis:7-alpine", "command": ["redis-server", "--requirepass", "rpw"], "ports": [{"published": "6380", "target": 6379}]},
    "docs": {"image": "mongo:7"},
    "web": {"image": "nginx"},
}}


class Sources(unittest.TestCase):
    def build(self, env_dbs=(), sqlite_files=(), client="/usr/bin/psql"):
        project = FakeProject("/p", ["/p/infra"], {"env_dbs": list(env_dbs), "sqlite": list(sqlite_files)})
        with mock.patch.object(db.compose, "config", return_value=(COMPOSE, "")), mock.patch.object(db, "client_for", return_value=client):
            return db.build_sources(project)

    def test_compose_databases_and_their_credentials(self):
        sources, errors = self.build()
        self.assertEqual(errors, [])
        by_service = {s.service: s for s in sources}
        self.assertEqual(set(by_service), {"pg", "app_db", "maria", "cache", "docs"})
        pg = by_service["pg"]
        self.assertEqual((pg.engine, pg.user, pg.database, pg.password), ("postgres", "postgres", "postgres", "pw"))
        app = by_service["app_db"]
        self.assertEqual((app.user, app.password, app.database), ("app", "apw", "shop"))
        maria = by_service["maria"]
        self.assertEqual((maria.user, maria.password, maria.variant), ("root", "maria-pw", "mariadb"))
        self.assertEqual(by_service["cache"].password, "rpw")
        self.assertFalse(by_service["docs"].supported)

    def test_env_connections_join_the_compose_service_they_point_at(self):
        env = [{"engine": "postgres", "host": "pg", "port": 5432, "user": "u", "password": "p", "database": "app", "rel": "api/.env", "from": "DB_CONNECTION"},
               {"engine": "redis", "host": "127.0.0.1", "port": 6380, "password": "", "database": "0", "rel": "api/.env", "from": "REDIS_HOST"}]
        sources, _ = self.build(env)
        pg = next(s for s in sources if s.service == "pg")
        self.assertIn("api/.env (DB_CONNECTION)", pg.notes)
        self.assertIn("app", pg.public()["databases"])
        self.assertIn("api/.env (REDIS_HOST)", next(s for s in sources if s.service == "cache").notes)
        self.assertFalse([s for s in sources if s.via == "host"])

    def test_other_env_connections_use_the_local_client(self):
        env = [{"engine": "postgres", "host": "db.example.test", "port": 5433, "user": "u", "password": "secret", "database": "x", "rel": ".env", "from": "DATABASE_URL"}]
        sources, _ = self.build(env)
        host = next(s for s in sources if s.via == "host")
        self.assertTrue(host.supported)
        sources, _ = self.build(env, client=None)
        host = next(s for s in sources if s.via == "host")
        self.assertFalse(host.supported)
        self.assertIn("psql", host.hint)

    def test_passwords_never_reach_the_page(self):
        env = [{"engine": "mysql", "host": "elsewhere", "port": 3306, "user": "u", "password": "topsecret", "database": "x", "rel": ".env", "from": "DB_CONNECTION"}]
        sources, _ = self.build(env, [{"path": "/p/app.db", "rel": "app.db"}])
        text = repr([s.public(True) for s in sources])
        for secret in ("topsecret", "rpw", "apw", "'pw'", "maria-pw"):
            self.assertNotIn(secret, text)
        self.assertIn("sqlite", {s.engine for s in sources})
        self.assertEqual(len({s.id for s in sources}), len(sources))


class SqliteEndToEnd(unittest.TestCase):
    def setUp(self):
        self.folder = tempfile.TemporaryDirectory()
        self.path = os.path.join(self.folder.name, "app; data.sqlite")
        connection = sqlite3.connect(self.path)
        connection.executescript("""
            CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT NOT NULL, avatar BLOB, score REAL DEFAULT 0);
            CREATE TABLE posts (id INTEGER PRIMARY KEY, user_id INTEGER REFERENCES users(id), title TEXT);
            CREATE INDEX posts_user ON posts (user_id);
            CREATE VIEW titles AS SELECT title FROM posts;
            INSERT INTO users (name, avatar, score) VALUES ('Ana', x'00ff10', 1.5), ('Šećer', NULL, NULL), ('Zed', NULL, 3);
            INSERT INTO posts (user_id, title) VALUES (1, 'Hello'), (2, NULL);
        """)
        connection.commit()
        connection.close()
        self.source = db.Source("sqlite", "file", path=self.path, database="main", label="app.db")

    def tearDown(self):
        self.folder.cleanup()

    def test_tables_structure_rows_count_and_query(self):
        names = {(t["name"], t["kind"]) for t in db.tables(self.source, "main")["tables"]}
        self.assertEqual(names, {("users", "table"), ("posts", "table"), ("titles", "view")})
        users = db.structure(self.source, "main", "main", "users")
        self.assertEqual(users["primary_key"], ["id"])
        self.assertEqual([r["table"] for r in users["referenced_by"]], ["posts"])
        posts = db.structure(self.source, "main", "main", "posts")
        self.assertEqual(next(c for c in posts["columns"] if c["name"] == "user_id")["fk"], "users.id")
        self.assertEqual([i["name"] for i in posts["indexes"]], ["posts_user"])
        self.assertIn("SELECT title", db.structure(self.source, "main", "main", "titles")["definition"])

        page = db.rows(self.source, "main", "main", "users", limit=2)
        self.assertEqual(page["columns"], ["id", "name", "avatar", "score"])
        self.assertEqual(page["rows"][0], ["1", "Ana", "x'00ff10'", "1.5"])
        self.assertTrue(page["more"])
        self.assertEqual(db.rows(self.source, "main", "main", "users", limit=2, offset=2)["rows"][0][1], "Zed")
        self.assertEqual(db.rows(self.source, "main", "main", "users", order="name", descending=True)["rows"][0][1], "Šećer")
        self.assertEqual(len(db.rows(self.source, "main", "main", "users", where="score IS NULL")["rows"]), 1)
        self.assertEqual(db.count(self.source, "main", "main", "users"), 3)
        self.assertEqual(db.count(self.source, "main", "main", "users", "name LIKE 'A%'"), 1)
        answer = db.query(self.source, "main", "SELECT 1 AS a; SELECT 'x;y' AS b")
        self.assertEqual([r["rows"] for r in answer["results"]], [[["1"]], [["x;y"]]])

    def test_the_file_is_never_written(self):
        with self.assertRaises(db.DbError):
            db.query(self.source, "main", "DELETE FROM users")
        # Even past the statement check, the file is open read only.
        with self.assertRaises(db.DbError):
            db.run_sqlite(self.source, "DELETE FROM users")
        self.assertEqual(db.count(self.source, "main", "main", "users"), 3)


@unittest.skipUnless(os.environ.get("EDT_DB_SELFTEST"), "set EDT_DB_SELFTEST to a running self-test stack")
class LiveEngines(unittest.TestCase):
    """Every API route against real engines. The stack: a compose.yml with services pg (postgis/postgis, POSTGRES_USER
    shop, POSTGRES_DB shopdb, a customers table with 233 rows and an orders table pointing at it), my (mysql:8.0,
    database shop with customers and orders) and cache (redis with --requirepass and a hash user:1)."""

    @classmethod
    def setUpClass(cls):
        from ervin_dev_tools import api
        from ervin_dev_tools.api import database  # noqa: F401 - registers the routes
        from ervin_dev_tools.core import project as projects

        cls.api = api
        cls.project = projects.Project(os.environ["EDT_DB_SELFTEST"])
        projects._projects[cls.project.id] = cls.project
        cls.routes = {(m, p.pattern): f for m, p, f in api.ROUTES}

    def call(self, method, path, **values):
        handler = self.routes[(method, "^" + path + "$")]
        values["project"] = self.project.id
        request = self.api.Request(method, path, values if method == "GET" else {}, values if method == "POST" else {})
        return handler(request)

    def source(self, engine):
        sources = self.call("GET", "/api/db/sources")["sources"]
        return next(s for s in sources if s["engine"] == engine and s["via"] == "compose")

    def test_postgres(self):
        src = self.source("postgres")
        self.assertTrue(src["running"])
        dbs = self.call("GET", "/api/db/databases", source=src["id"])
        self.assertEqual(dbs["default"], "shopdb")
        tables = {t["name"] for t in self.call("GET", "/api/db/tables", source=src["id"], db="shopdb")["tables"]}
        self.assertTrue({"customers", "orders", "big_orders", "leads"} <= tables)
        orders = self.call("GET", "/api/db/structure", source=src["id"], db="shopdb", schema="public", table="orders")
        self.assertEqual(next(c for c in orders["columns"] if c["name"] == "customer_id")["fk"], "customers.id")
        page = self.call("GET", "/api/db/rows", source=src["id"], db="shopdb", schema="public", table="customers", limit=100, offset=200)
        self.assertEqual(len(page["rows"]), 33)
        self.assertEqual(self.call("GET", "/api/db/count", source=src["id"], db="shopdb", schema="public", table="customers")["count"], 233)
        with self.assertRaises(self.api.ApiError):
            self.call("POST", "/api/db/query", source=src["id"], db="shopdb", sql="DELETE FROM customers")
        # Past the statement check the session itself is read only.
        with self.assertRaises(db.DbError) as caught:
            db.run_postgres(next(s for s in db.build_sources(self.project)[0] if s.id == src["id"]), "shopdb", "DELETE FROM customers")
        self.assertIn("Read only", str(caught.exception))

    def test_mysql(self):
        src = self.source("mysql")
        tables = {t["name"] for t in self.call("GET", "/api/db/tables", source=src["id"], db="shop")["tables"]}
        self.assertTrue({"customers", "orders"} <= tables)
        rows = self.call("GET", "/api/db/rows", source=src["id"], db="shop", schema="shop", table="customers")
        self.assertIn(None, rows["rows"][0])
        answer = self.call("POST", "/api/db/query", source=src["id"], db="shop", sql="SELECT @@session.transaction_read_only AS ro")
        self.assertEqual(answer["results"][0]["rows"], [["1"]])

    def test_redis(self):
        src = self.source("redis")
        keys = {t["name"] for t in self.call("GET", "/api/db/tables", source=src["id"], db="0")["tables"]}
        self.assertIn("user:1", keys)
        info = self.call("GET", "/api/db/structure", source=src["id"], db="0", table="user:1")
        self.assertEqual(info["redis"]["kind"], "hash")
        with self.assertRaises(self.api.ApiError):
            self.call("POST", "/api/db/query", source=src["id"], db="0", sql="FLUSHALL")


if __name__ == "__main__":
    unittest.main()
