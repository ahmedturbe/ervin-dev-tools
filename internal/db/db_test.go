package db

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ahmedturbe/ervin-dev-tools/internal/compose"
	"github.com/ahmedturbe/ervin-dev-tools/internal/detect"
	"github.com/ncruces/go-sqlite3"
)

// Statement checks, quoting, the client output readers, finding a project's databases and SQLite end to end. No
// container is needed.

func equal(t *testing.T, got, want any, note ...string) {
	t.Helper()
	a, _ := json.Marshal(got)
	b, _ := json.Marshal(want)
	if string(a) != string(b) {
		t.Errorf("%s\n got: %s\nwant: %s", strings.Join(note, " "), a, b)
	}
}

func refused(t *testing.T, err error, note string) {
	t.Helper()
	var pageErr *Error
	if !errors.As(err, &pageErr) {
		t.Errorf("not refused: %s (%v)", note, err)
	}
}

func p(text string) *string { return &text }

// Splitting and checking ------------------------------------------------------------------------------------------

func TestSemicolonsInsideStringsCommentsAndDollarQuotesDoNotSplit(t *testing.T) {
	sql := "SELECT 'a;b', \"c;d\" -- e;f\n; SELECT $$g;h$$, $x$i;j$x$ /* k;l */; SELECT 1"
	statements, err := SplitSQL(sql, "postgres")
	if err != nil {
		t.Fatal(err)
	}
	equal(t, len(statements), 3)
	equal(t, statements[1].Text, "SELECT $$g;h$$, $x$i;j$x$ /* k;l */")
	if strings.Contains(statements[1].Skeleton, "g;h") {
		t.Error("the skeleton keeps no string")
	}
}

func TestDoubledQuotesAndBackslashes(t *testing.T) {
	count := func(sql, engine string) int {
		statements, err := SplitSQL(sql, engine)
		if err != nil {
			t.Fatal(sql, err)
		}
		return len(statements)
	}
	equal(t, count("SELECT 'it''s; fine'", "postgres"), 1)
	// MySQL: a backslash escapes the quote; Postgres plain strings don't, its E'' strings do.
	equal(t, count(`SELECT 'a\'; b'`, "mysql"), 1)
	equal(t, count(`SELECT 'a\'; SELECT 2`, "postgres"), 2)
	equal(t, count(`SELECT E'a\'; b'`, "postgres"), 1)
	equal(t, count("SELECT 1 # c;d\n", "mysql"), 1)
}

func TestUnclosedQuoteIsRefused(t *testing.T) {
	_, err := SplitSQL("SELECT 'open", "postgres")
	refused(t, err, "an open quote")
}

func TestReadingStatementsPass(t *testing.T) {
	for _, c := range [][2]string{{"postgres", "with x as (select 1) select * from x"}, {"postgres", "EXPLAIN SELECT 1"},
		{"postgres", "(SELECT 1) UNION (SELECT 2)"}, {"mysql", "SHOW TABLES"}, {"mysql", "DESCRIBE t"},
		{"sqlite", "PRAGMA table_info(t)"}, {"postgres", "SELECT 'DROP TABLE x; DELETE'"},
		{"mysql", "SELECT @@session.transaction_read_only"}} {
		if found, err := CheckReadOnly(c[1], c[0]); err != nil || len(found) == 0 {
			t.Errorf("%s: %v", c[1], err)
		}
	}
}

func TestWritingStatementsAreRefused(t *testing.T) {
	for _, c := range [][2]string{{"postgres", "DELETE FROM t"}, {"postgres", "SELECT 1; DROP TABLE t"}, {"postgres", "UPDATE t SET a = 1"},
		{"postgres", "BEGIN READ WRITE"}, {"postgres", "SELECT set_config('default_transaction_read_only', 'off', false)"},
		{"mysql", "SELECT * FROM t INTO OUTFILE '/tmp/x'"}, {"mysql", `select 1 \! rm -rf /`},
		{"mysql", "system ls"}, {"postgres", "COPY t TO '/tmp/x'"}, {"sqlite", "PRAGMA journal_mode = WAL"},
		{"sqlite", "ATTACH DATABASE 'x' AS y"}, {"postgres", "SET search_path = x"}, {"postgres", "   "}} {
		_, err := CheckReadOnly(c[1], c[0])
		refused(t, err, c[1])
	}
}

func TestWhereFilter(t *testing.T) {
	found, err := CheckWhere(" email LIKE '%;%' ", "postgres")
	equal(t, []any{found, err}, []any{"email LIKE '%;%'", nil})
	found, _ = CheckWhere("", "mysql")
	equal(t, found, "")
	for _, bad := range []string{"1=1; DROP TABLE t", `1=1 \! ls`} {
		_, err := CheckWhere(bad, "mysql")
		refused(t, err, bad)
	}
}

// Quoting ---------------------------------------------------------------------------------------------------------

func TestIdentifiers(t *testing.T) {
	equal(t, Ident(`we"ird`, "postgres"), `"we""ird"`)
	equal(t, Ident("we`ird", "mysql"), "`we``ird`")
	equal(t, Qualified("crm", "leads", "postgres"), `"crm"."leads"`)
	equal(t, Qualified("main", "users", "sqlite"), `"users"`)
}

func TestLiterals(t *testing.T) {
	equal(t, Literal("it's", "postgres"), "'it''s'")
	equal(t, Literal(`a\'b`, "mysql"), `'a\\''b'`)
	equal(t, Literal(`a\b`, "postgres"), `'a\b'`)
}

// Readers ---------------------------------------------------------------------------------------------------------

func TestCSVWithNullsQuotesAndNewlines(t *testing.T) {
	data := "id,name,note\n1,Ana,\\N\n2,\"Šećer, Đ\",\"multi\nline \"\"q\"\"\"\n"
	columns, rows, more, err := ReadCSV(strings.NewReader(data), 100)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, columns, []string{"id", "name", "note"})
	equal(t, rows, [][]*string{{p("1"), p("Ana"), nil}, {p("2"), p("Šećer, Đ"), p("multi\nline \"q\"")}})
	equal(t, more, false)
	_, rows, more, _ = ReadCSV(strings.NewReader(data), 1)
	equal(t, []any{len(rows), more}, []any{1, true})
}

func TestXMLNilEntitiesControlCharactersAndBrokenUTF8(t *testing.T) {
	data := `<?xml version="1.0"?>` + "\n" + `<resultset statement="x" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">` +
		`<row><field name="a">1</field><field name="b" xsi:nil="true" /><field name="c">&lt;t&gt; &amp;</field></row>` +
		"<row><field name=\"a\">2</field><field name=\"b\">ctrl\x01x</field><field name=\"c\">\xff\xfe</field></row></resultset>"
	columns, rows, more, err := ReadXML(strings.NewReader(data), 100)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, columns, []string{"a", "b", "c"})
	equal(t, rows[0], []*string{p("1"), nil, p("<t> &")})
	equal(t, *rows[1][1], "ctrlx")
	if !strings.Contains(*rows[1][2], "\ufffd") {
		t.Errorf("broken UTF-8 is replaced: %q", *rows[1][2])
	}
	equal(t, more, false)
}

func TestEmptyXMLAnswer(t *testing.T) {
	data := `<?xml version="1.0"?>` + "\n" + `<resultset statement="x" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"></resultset>`
	columns, rows, more, err := ReadXML(strings.NewReader(data), 10)
	equal(t, []any{columns, rows, more, err}, []any{[]string{}, [][]*string{}, false, nil})
}

func TestLongValuesAndBytesAreCut(t *testing.T) {
	if !strings.HasSuffix(*Cell(strings.Repeat("x", CellLimit+5)), "characters in all]") {
		t.Error("a long value is cut")
	}
	equal(t, *Cell([]byte{0, 0xff}), "x'00ff'")
	equal(t, Cell(nil), (*string)(nil))
	equal(t, *Cell(1.5), "1.5")
	equal(t, []string{pyFloat(100), pyFloat(2.5e-7), pyFloat(1e20), pyFloat(1234567), pyFloat(0)},
		[]string{"100.0", "2.5e-07", "1e+20", "1234567.0", "0.0"})
}

func python(t *testing.T) string {
	for _, name := range []string{"python3", "python"} {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	t.Skip("no Python to play a client")
	return ""
}

func TestStreamStopsAfterTheRowLimit(t *testing.T) {
	script := "import sys\nsys.stdout.write('n\\n')\nfor i in range(200000): sys.stdout.write(str(i) + '\\n')\n"
	found, err := streamCommand([]string{python(t), "-c", script}, "", os.Environ(), ReadCSV, 10, clientTimeout, nil)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, []any{found.columns, len(found.rows), found.more}, []any{[]string{"n"}, 10, true})
}

func TestStreamReportsAFailingClient(t *testing.T) {
	script := "import sys\nsys.stderr.write('ERROR:  relation \"x\" does not exist')\nsys.exit(1)\n"
	found, err := streamCommand([]string{python(t), "-c", script}, "", os.Environ(), ReadCSV, 10, clientTimeout, nil)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, []any{found.rows, found.more, found.code}, []any{[][]*string{}, false, 1})
	if !strings.Contains(found.stderr, "does not exist") {
		t.Errorf("stderr %q", found.stderr)
	}
}

// Redis -----------------------------------------------------------------------------------------------------------

func TestSplitLikeRedisCLI(t *testing.T) {
	found, _ := RedisSplit(`HGET "user:1" 'city name'`)
	equal(t, found, []string{"HGET", "user:1", "city name"})
	found, _ = RedisSplit(`GET "a\nb\x41"`)
	equal(t, found, []string{"GET", "a\nbA"})
	_, err := RedisSplit(`GET "open`)
	refused(t, err, "an open quote")
}

func TestQuoteRoundTrip(t *testing.T) {
	for _, value := range []string{"plain", "with space", `q"uote`, `back\slash`, "new\nline", "tab\t", "šećer", "\x01"} {
		found, err := RedisSplit(RedisQuote(value))
		equal(t, []any{found, err}, []any{[]string{value}, nil}, value)
	}
}

func TestOnlyReadingCommands(t *testing.T) {
	for _, ok := range [][]string{{"GET", "k"}, {"hgetall", "k"}, {"MEMORY", "USAGE", "k"}, {"CONFIG", "GET", "maxmemory"}} {
		if err := CheckRedis(ok); err != nil {
			t.Errorf("%v: %v", ok, err)
		}
	}
	for _, bad := range [][]string{{"SET", "k", "v"}, {"DEL", "k"}, {"FLUSHALL"}, {"CONFIG", "SET", "x", "y"}, {"EVAL", "x", "0"}, {}} {
		refused(t, CheckRedis(bad), strings.Join(bad, " "))
	}
}

func TestNoRawAnswers(t *testing.T) {
	equal(t, ParseNoRaw("1) \"name\"\n2) \"Sarajevo\\ntwo\""), []any{"name", "Sarajevo\ntwo"})
	equal(t, ParseNoRaw("(integer) 42"), 42)
	equal(t, ParseNoRaw("(nil)"), nil)
	equal(t, ParseNoRaw(`"hello"`), "hello")
	equal(t, ParseNoRaw("zset"), "zset")
}

func TestAnswersAsTables(t *testing.T) {
	equal(t, RedisTable(map[string]any{"a": "1"})["rows"], [][]*string{{p("a"), p("1")}})
	equal(t, RedisTable([]any{[]any{"m", 1.5}})["columns"], []string{"#1", "#2"})
	equal(t, RedisTable("# Keyspace\ndb0:keys=1")["columns"], []string{"line"})
	equal(t, pyDumps(orderedPairs{{"b", "š"}, {"a", float64(1)}}, false), `{"b": "š", "a": 1}`)
	equal(t, pyDumps([]any{"š", nil, 1.5}, true), `["\u0161", null, 1.5]`)
}

// Sources ---------------------------------------------------------------------------------------------------------

var composeFile = map[string]any{"services": map[string]any{
	"pg":     map[string]any{"image": "postgis/postgis:18-3.6", "environment": map[string]any{"POSTGRES_PASSWORD": "pw"}, "ports": []any{map[string]any{"published": "54321", "target": 5432.0}}},
	"app_db": map[string]any{"image": "mysql:8.0", "environment": map[string]any{"MYSQL_USER": "app", "MYSQL_PASSWORD": "apw", "MYSQL_DATABASE": "shop"}},
	"maria":  map[string]any{"image": "mariadb:11", "environment": map[string]any{"MARIADB_ROOT_PASSWORD": "maria-pw", "MARIADB_DATABASE": "m"}},
	"cache":  map[string]any{"image": "redis:7-alpine", "command": []any{"redis-server", "--requirepass", "rpw"}, "ports": []any{map[string]any{"published": "6380", "target": 6379.0}}},
	"docs":   map[string]any{"image": "mongo:7"},
	"web":    map[string]any{"image": "nginx"},
}}

func build(t *testing.T, envs []detect.DB, files []detect.SQLiteFile) ([]*Source, []string) {
	saved := composeConfig
	composeConfig = func(string) (map[string]any, string) { return composeFile, "" }
	t.Cleanup(func() { composeConfig = saved })
	return BuildSources("/p", []string{"/p/infra"}, detect.Facts{EnvDBs: envs, SQLite: files})
}

func intp(n int) *int { return &n }

func TestComposeDatabasesAndTheirCredentials(t *testing.T) {
	sources, errs := build(t, nil, nil)
	equal(t, errs, []string{})
	by := map[string]*Source{}
	for _, s := range sources {
		by[s.Service] = s
	}
	equal(t, len(by), 5)
	if _, ok := by["web"]; ok {
		t.Error("nginx is no database")
	}
	pg := by["pg"]
	equal(t, []string{pg.Engine, pg.User, pg.Database, pg.Password}, []string{"postgres", "postgres", "postgres", "pw"})
	app := by["app_db"]
	equal(t, []string{app.User, app.Password, app.Database}, []string{"app", "apw", "shop"})
	maria := by["maria"]
	equal(t, []string{maria.User, maria.Password, maria.Variant}, []string{"root", "maria-pw", "mariadb"})
	equal(t, by["cache"].Password, "rpw")
	equal(t, by["docs"].Supported, false)
}

func TestEnvConnectionsJoinTheComposeServiceTheyPointAt(t *testing.T) {
	sources, _ := build(t, []detect.DB{
		{Engine: "postgres", Host: "pg", Port: intp(5432), User: "u", Password: "p", Database: "app", Rel: "api/.env", From: "DB_CONNECTION"},
		{Engine: "redis", Host: "127.0.0.1", Port: intp(6380), Database: "0", Rel: "api/.env", From: "REDIS_HOST"}}, nil)
	for _, s := range sources {
		switch {
		case s.Service == "pg":
			equal(t, s.Notes, []string{"api/.env (DB_CONNECTION)"})
			equal(t, s.Public(nil)["databases"], []string{"postgres", "app"})
		case s.Service == "cache":
			equal(t, s.Notes, []string{"api/.env (REDIS_HOST)"})
		case s.Via == "host":
			t.Errorf("%s is the Compose service", s.Label)
		}
	}
}

func TestOtherEnvConnectionsAreReachedDirectly(t *testing.T) {
	sources, _ := build(t, []detect.DB{{Engine: "postgres", Host: "db.example.test", Port: intp(5433), User: "u", Password: "secret",
		Database: "x", Rel: ".env", From: "DATABASE_URL"}}, nil)
	for _, s := range sources {
		if s.Via == "host" {
			equal(t, []any{s.Supported, s.Label, s.Public(nil)["where"]}, []any{true, "db.example.test:5433/x · .env", "db.example.test:5433 (direct connection)"})
			return
		}
	}
	t.Error("no direct source")
}

func TestPasswordsNeverReachThePage(t *testing.T) {
	sources, _ := build(t, []detect.DB{{Engine: "mysql", Host: "elsewhere", Port: intp(3306), User: "u", Password: "topsecret",
		Database: "x", Rel: ".env", From: "DB_CONNECTION"}}, []detect.SQLiteFile{{Path: "/p/app.db", Rel: "app.db"}})
	running := true
	list := []map[string]any{}
	ids := map[string]bool{}
	engines := map[string]bool{}
	for _, s := range sources {
		list = append(list, s.Public(&running))
		ids[s.ID] = true
		engines[s.Engine] = true
	}
	text, _ := json.Marshal(list)
	for _, secret := range []string{"topsecret", "rpw", "apw", `"pw"`, "maria-pw"} {
		if strings.Contains(string(text), secret) {
			t.Errorf("%s reached the page", secret)
		}
	}
	equal(t, engines["sqlite"], true)
	equal(t, len(ids), len(sources))
}

func TestIDsAreThePythonOnes(t *testing.T) {
	s := newSource("sqlite", "file", &Source{Path: "/p/app.db", Database: "main"})
	equal(t, s.ID, "1f5ca14a045c", "sha1 of sqlite|file|None|None||None||main|/p/app.db")
}

func TestUnknownComposeErrorsAreListed(t *testing.T) {
	saved := composeConfig
	composeConfig = func(string) (map[string]any, string) { return nil, "yaml: line 3: bad\nmore" }
	t.Cleanup(func() { composeConfig = saved })
	_, errs := BuildSources("/p", []string{"/p/infra"}, detect.Facts{})
	equal(t, errs, []string{filepath.FromSlash("infra") + ": yaml: line 3: bad"})
	_ = compose.Engine{}
}

// SQLite end to end -----------------------------------------------------------------------------------------------

func sqliteSource(t *testing.T) *Source {
	path := filepath.Join(t.TempDir(), "app; data.sqlite")
	conn, err := sqlite3.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	err = conn.Exec(`
		CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT NOT NULL, avatar BLOB, score REAL DEFAULT 0);
		CREATE TABLE posts (id INTEGER PRIMARY KEY, user_id INTEGER REFERENCES users(id), title TEXT);
		CREATE INDEX posts_user ON posts (user_id);
		CREATE VIEW titles AS SELECT title FROM posts;
		INSERT INTO users (name, avatar, score) VALUES ('Ana', x'00ff10', 1.5), ('Šećer', NULL, NULL), ('Zed', NULL, 3);
		INSERT INTO posts (user_id, title) VALUES (1, 'Hello'), (2, NULL);`)
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	return newSource("sqlite", "file", &Source{Path: path, Database: "main", Label: "app.db", Supported: true})
}

func TestTablesStructureRowsCountAndQuery(t *testing.T) {
	s := sqliteSource(t)
	tables, err := Tables(s, "main", "")
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, tb := range tables["tables"].([]table) {
		names = append(names, tb.Name+":"+tb.Kind)
	}
	equal(t, names, []string{"posts:table", "titles:view", "users:table"})
	users, _ := Structure(s, "main", "main", "users")
	equal(t, users["primary_key"], []string{"id"})
	equal(t, users["referenced_by"].([]map[string]any)[0]["table"], "posts")
	posts, _ := Structure(s, "main", "main", "posts")
	for _, c := range posts["columns"].([]map[string]any) {
		if c["name"] == "user_id" {
			equal(t, c["fk"], "users.id")
		}
	}
	equal(t, posts["indexes"].([]map[string]any)[0]["name"], "posts_user")
	titles, _ := Structure(s, "main", "main", "titles")
	if !strings.Contains(titles["definition"].(string), "SELECT title") {
		t.Error("a view shows its definition")
	}

	page, err := Rows(s, "main", "main", "users", "", "", false, 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, page["columns"], []string{"id", "name", "avatar", "score"})
	equal(t, page["rows"].([][]*string)[0], []*string{p("1"), p("Ana"), p("x'00ff10'"), p("1.5")})
	equal(t, page["more"], true)
	page, _ = Rows(s, "main", "main", "users", "", "", false, 2, 2)
	equal(t, *page["rows"].([][]*string)[0][1], "Zed")
	page, _ = Rows(s, "main", "main", "users", "", "name", true, 0, 0)
	equal(t, *page["rows"].([][]*string)[0][1], "Šećer")
	page, _ = Rows(s, "main", "main", "users", "score IS NULL", "", false, 0, 0)
	equal(t, len(page["rows"].([][]*string)), 1)
	n, _ := Count(s, "main", "main", "users", "")
	equal(t, *n, 3)
	n, _ = Count(s, "main", "main", "users", "name LIKE 'A%'")
	equal(t, *n, 1)
	found, err := Query(s, "main", "SELECT 1 AS a; SELECT 'x;y' AS b")
	if err != nil {
		t.Fatal(err)
	}
	results := found["results"].([]map[string]any)
	equal(t, []any{results[0]["rows"], results[1]["rows"]}, []any{[][]*string{{p("1")}}, [][]*string{{p("x;y")}}})
}

func TestTheFileIsNeverWritten(t *testing.T) {
	s := sqliteSource(t)
	_, err := Query(s, "main", "DELETE FROM users")
	refused(t, err, "the check")
	// Even past the statement check, the file is open read only.
	_, err = runSQLite(s, "DELETE FROM users", 10)
	refused(t, err, "the read-only file")
	n, _ := Count(s, "main", "main", "users", "")
	equal(t, *n, 3)
}
