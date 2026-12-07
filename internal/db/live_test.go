package db

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ahmedturbe/ervin-dev-tools/internal/detect"
)

// Live: the stack in tests/live (Postgres, MySQL, Redis; no volumes). Each database is asked twice, through the
// client in its container and directly over its published port, and both answers must be the same.
//
//	docker compose -f tests/live/compose.yaml up -d --wait
//	EDT_DB_SELFTEST=$PWD/tests/live go test ./internal/db -run Live -v
//	docker compose -f tests/live/compose.yaml down

func liveSources(t *testing.T) map[string][2]*Source {
	folder := os.Getenv("EDT_DB_SELFTEST")
	if folder == "" {
		t.Skip("set EDT_DB_SELFTEST to the running tests/live stack")
	}
	folder, _ = filepath.Abs(folder)
	found, errs := BuildSources(folder, []string{folder}, detect.Facts{})
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	pairs := map[string][2]*Source{}
	for _, s := range found {
		if !s.Supported || len(s.Ports) == 0 {
			continue
		}
		direct := newSource(s.Engine, "host", &Source{Host: "127.0.0.1", Port: s.Ports[0], User: s.User, Password: s.Password,
			Database: s.Database, Supported: true})
		pairs[s.Engine] = [2]*Source{s, direct}
	}
	return pairs
}

func same(t *testing.T, what string, work func(*Source) (any, error), pair [2]*Source) {
	t.Helper()
	answers := [2]string{}
	for i, s := range pair {
		value, err := work(s)
		if err != nil {
			value = "error: " + err.Error()
		}
		data, _ := json.Marshal(value)
		answers[i] = strings.NewReplacer(`"elapsed":`, `"x":`).Replace(string(data))
	}
	// Elapsed times differ; compare everything else.
	var a, b map[string]any
	if json.Unmarshal([]byte(answers[0]), &a) == nil && json.Unmarshal([]byte(answers[1]), &b) == nil {
		scrub(a)
		scrub(b)
		x, _ := json.Marshal(a)
		y, _ := json.Marshal(b)
		answers = [2]string{string(x), string(y)}
	}
	if answers[0] != answers[1] {
		t.Errorf("%s differs\n container: %.600s\n    direct: %.600s", what, answers[0], answers[1])
	}
}

func scrub(value any) {
	switch v := value.(type) {
	case map[string]any:
		delete(v, "x")
		for _, item := range v {
			scrub(item)
		}
	case []any:
		for _, item := range v {
			scrub(item)
		}
	}
}

func TestLivePostgres(t *testing.T) {
	pair, ok := liveSources(t)["postgres"]
	if !ok {
		t.Fatal("no Postgres in the stack")
	}
	same(t, "databases", func(s *Source) (any, error) { return Databases(s) }, pair)
	same(t, "tables", func(s *Source) (any, error) { return Tables(s, "shopdb", "") }, pair)
	same(t, "structure", func(s *Source) (any, error) { return Structure(s, "shopdb", "public", "orders") }, pair)
	same(t, "rows", func(s *Source) (any, error) { return Rows(s, "shopdb", "public", "customers", "", "", false, 100, 200) }, pair)
	same(t, "rows desc", func(s *Source) (any, error) {
		return Rows(s, "shopdb", "public", "customers", "email IS NULL", "name", true, 5, 0)
	}, pair)
	same(t, "count", func(s *Source) (any, error) { return Count(s, "shopdb", "public", "customers", "") }, pair)
	same(t, "types", func(s *Source) (any, error) {
		return Query(s, "shopdb", `SELECT 1.50::numeric AS n, true AS b, NULL AS z, '\x00ff'::bytea AS bin, '{"a": 1}'::json AS j,
			'2026-01-02 03:04:05+01'::timestamptz AS ts, ARRAY[1,2] AS a, 'Šećer'::text AS t, 1e300::float8 AS f; SELECT 2`)
	}, pair)
	same(t, "a statement past the check", func(s *Source) (any, error) { return runPostgres(s, "shopdb", "DELETE FROM customers", 10) }, pair)
	same(t, "an error", func(s *Source) (any, error) { return Query(s, "shopdb", "SELECT * FROM nope") }, pair)
	// Where the ^ goes: long lines cut on either side, later lines, tabs and wide characters.
	for _, sql := range []string{
		"SELECT name, email, created_at, id, name AS second_name, email AS second_email, nope_at_the_end FROM customers",
		"SELECT nope_at_the_start, name, email, created_at, id, name AS second_name, email AS second_email, more, more2 FROM customers",
		"SELECT name, email, created_at, id, name AS second_name, email AS a_second_email, nope_in_the_middle, id AS x1, id AS x2, id AS x3, id AS x4 FROM customers",
		"SELECT\n  name,\r\n\tnope\nFROM customers",
		"SELECT 'Šećer 漢字漢字', nope FROM customers",
		"SELECT * FROM customers WHERE created_at > 'yesterday-ish'",
	} {
		same(t, sql, func(s *Source) (any, error) { return Query(s, "shopdb", sql) }, pair)
	}
	if _, err := runPostgres(pair[1], "shopdb", "DELETE FROM customers", 10); err == nil || !strings.Contains(err.Error(), "Read only") {
		t.Errorf("the direct session is not read only: %v", err)
	}
}

func TestLiveMySQL(t *testing.T) {
	pair, ok := liveSources(t)["mysql"]
	if !ok {
		t.Fatal("no MySQL in the stack")
	}
	same(t, "databases", func(s *Source) (any, error) { return Databases(s) }, pair)
	same(t, "tables", func(s *Source) (any, error) { return Tables(s, "shop", "") }, pair)
	same(t, "structure", func(s *Source) (any, error) { return Structure(s, "shop", "shop", "orders") }, pair)
	same(t, "rows", func(s *Source) (any, error) { return Rows(s, "shop", "shop", "customers", "", "", false, 100, 0) }, pair)
	same(t, "count", func(s *Source) (any, error) { return Count(s, "shop", "shop", "customers", "") }, pair)
	same(t, "types", func(s *Source) (any, error) {
		return Query(s, "shop", "SELECT 1.50 AS n, NULL AS z, x'00ff' AS bin, CAST('{\"a\": 1}' AS JSON) AS j, 'Šećer' AS t, "+
			"@@session.transaction_read_only AS ro, CAST('2026-01-02 03:04:05' AS DATETIME) AS d")
	}, pair)
	same(t, "empty answer", func(s *Source) (any, error) { return Rows(s, "shop", "shop", "customers", "id < 0", "", false, 10, 0) }, pair)
	same(t, "an error", func(s *Source) (any, error) { return Query(s, "shop", "SELECT * FROM nope") }, pair)
	if _, err := runMySQL(pair[1], "shop", "DELETE FROM customers", 10); err == nil || !strings.Contains(err.Error(), "Read only") {
		t.Logf("direct DELETE: %v", err)
	}
}

func TestLiveRedis(t *testing.T) {
	pair, ok := liveSources(t)["redis"]
	if !ok {
		t.Fatal("no Redis in the stack")
	}
	same(t, "databases", func(s *Source) (any, error) { return Databases(s) }, pair)
	same(t, "keys", func(s *Source) (any, error) { return Tables(s, "0", "*") }, pair)
	same(t, "key info", func(s *Source) (any, error) {
		info, err := Structure(s, "0", "", "user:1")
		if err == nil {
			delete(info["redis"].(map[string]any), "memory") // the container's redis-cli and the driver count alike, but allocators differ
		}
		return info, err
	}, pair)
	same(t, "value", func(s *Source) (any, error) { return Rows(s, "0", "", "user:1", "", "", false, 100, 0) }, pair)
	same(t, "commands", func(s *Source) (any, error) {
		return Query(s, "0", "HGET user:1 name\nTTL user:1\nEXISTS user:1\nTYPE user:1")
	}, pair)
	same(t, "refused", func(s *Source) (any, error) { return Query(s, "0", "FLUSHALL") }, pair)
}
