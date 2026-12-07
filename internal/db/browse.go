package db

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Browsing: databases, tables, a table's structure and rows, counting, and the SQL box.

func str(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// Databases are a source's databases and the one to open first.
func Databases(s *Source) (map[string]any, error) {
	var found []string
	switch s.Engine {
	case "postgres":
		a, err := runPostgres(s, orDefault(s.Database, "postgres"), "SELECT datname FROM pg_database WHERE NOT datistemplate AND datallowconn ORDER BY 1", 10_000)
		if err != nil {
			return nil, err
		}
		found = texts(column(a, 0))
	case "mysql":
		a, err := runMySQL(s, "", "SELECT SCHEMA_NAME FROM information_schema.SCHEMATA ORDER BY SCHEMA_NAME = 'information_schema', "+
			"SCHEMA_NAME IN ('mysql', 'performance_schema', 'sys'), SCHEMA_NAME", 10_000)
		if err != nil {
			return nil, err
		}
		found = texts(column(a, 0))
	case "sqlite":
		found = []string{"main"}
	case "redis":
		names, err := redisDatabases(s)
		if err != nil {
			return nil, err
		}
		found = names
	default:
		return nil, fail("%s", orDefault(s.Hint, "Not supported yet."))
	}
	var chosen any
	if slices.Contains(found, s.Database) {
		chosen = s.Database
	} else {
		for _, name := range s.AlsoDatabases {
			if slices.Contains(found, name) {
				chosen = name
				break
			}
		}
	}
	if chosen == nil {
		system := []string{"information_schema", "mysql", "performance_schema", "sys", "postgres"}
		chosen = ""
		if len(found) > 0 {
			chosen = found[0]
		}
		for _, name := range found {
			if !slices.Contains(system, name) {
				chosen = name
				break
			}
		}
	}
	return map[string]any{"databases": found, "default": chosen}, nil
}

const pgTables = `
SELECT n.nspname, c.relname, CASE c.relkind WHEN 'r' THEN 'table' WHEN 'p' THEN 'table' WHEN 'v' THEN 'view'
       WHEN 'm' THEN 'matview' WHEN 'f' THEN 'foreign' END,
       c.reltuples::bigint, pg_total_relation_size(c.oid)
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind IN ('r', 'p', 'v', 'm', 'f') AND NOT c.relispartition
  AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname NOT LIKE 'pg\_toast%' AND n.nspname NOT LIKE 'pg\_temp%'
ORDER BY n.nspname = 'public' DESC, 1, 2
`

type table struct {
	Schema string `json:"schema"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Rows   *int64 `json:"rows"`
	Size   *int64 `json:"size"`
}

// Tables are a database's tables and views (Redis: the keys matching a pattern).
func Tables(s *Source, database, pattern string) (map[string]any, error) {
	found := []table{}
	switch s.Engine {
	case "postgres":
		a, err := runPostgres(s, database, pgTables, 50_000)
		if err != nil {
			return nil, err
		}
		for _, row := range a.Rows {
			estimate := toInt(row[3])
			if estimate != nil && *estimate < 0 {
				estimate = nil
			}
			found = append(found, table{str(row[0]), str(row[1]), str(row[2]), estimate, toInt(row[4])})
		}
	case "mysql":
		query := "SELECT TABLE_SCHEMA, TABLE_NAME, TABLE_TYPE, TABLE_ROWS, DATA_LENGTH + INDEX_LENGTH FROM information_schema.TABLES " +
			"WHERE TABLE_SCHEMA = " + Literal(database, "mysql") + " ORDER BY TABLE_NAME"
		a, err := runMySQL(s, database, query, 50_000)
		if err != nil {
			return nil, err
		}
		for _, row := range a.Rows {
			kind := "table"
			if strings.Contains(str(row[2]), "VIEW") {
				kind = "view"
			}
			found = append(found, table{str(row[0]), str(row[1]), kind, toInt(row[3]), toInt(row[4])})
		}
	case "sqlite":
		estimates := map[string]*int64{}
		if a, err := runSQLite(s, "SELECT tbl, stat FROM sqlite_stat1 WHERE idx IS NULL OR idx = tbl", 10_000); err == nil {
			for _, row := range a.Rows {
				first, _, _ := strings.Cut(str(row[1]), " ")
				estimates[str(row[0])] = toInt(&first)
			}
		}
		a, err := runSQLite(s, `SELECT name, type FROM sqlite_master WHERE type IN ('table', 'view') AND name NOT LIKE 'sqlite\_%' ESCAPE '\' ORDER BY name`, 50_000)
		if err != nil {
			return nil, err
		}
		for _, row := range a.Rows {
			found = append(found, table{"main", str(row[0]), str(row[1]), estimates[str(row[0])], nil})
		}
	case "redis":
		return redisKeys(s, database, orDefault(pattern, "*"), 1000)
	default:
		return nil, fail("%s", orDefault(s.Hint, "Not supported yet."))
	}
	return map[string]any{"tables": found, "more": false}, nil
}

// Structure is a table's columns, indexes, foreign keys both ways and its definition (Redis: a key's type, TTL…).
func Structure(s *Source, database, schema, table string) (map[string]any, error) {
	switch s.Engine {
	case "postgres":
		return pgStructure(s, database, schema, table)
	case "mysql":
		return mysqlStructure(s, database, orDefault(schema, database), table)
	case "sqlite":
		return sqliteStructure(s, table)
	case "redis":
		return redisKeyInfo(s, database, table)
	}
	return nil, fail("%s", orDefault(s.Hint, "Not supported yet."))
}

const pgStructureSQL = `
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
`

func pgStructure(s *Source, database, schema, table string) (map[string]any, error) {
	rel := Literal(Qualified(orDefault(schema, "public"), table, "postgres"), "postgres")
	a, err := runPostgres(s, database, strings.ReplaceAll(pgStructureSQL, "{rel}", rel), 10)
	if err != nil {
		return nil, err
	}
	data := map[string]any{}
	if len(a.Rows) > 0 && len(a.Rows[0]) > 0 && str(a.Rows[0][0]) != "" {
		if err := json.Unmarshal([]byte(*a.Rows[0][0]), &data); err != nil {
			return nil, fail("Could not read the structure: %s", err)
		}
	}
	kinds := map[string]string{"r": "table", "p": "table", "v": "view", "m": "matview", "f": "foreign"}
	if kind, ok := data["kind"].(string); ok {
		if name, known := kinds[kind]; known {
			data["kind"] = name
		}
	}
	primary := []string{}
	columns, _ := data["columns"].([]any)
	for _, item := range columns {
		if c, ok := item.(map[string]any); ok {
			if c["fk"] == nil {
				c["fk"] = ""
			}
			if c["pk"] == true {
				primary = append(primary, fmt.Sprint(c["name"]))
			}
		}
	}
	data["primary_key"] = primary
	return data, nil
}

func mysqlStructure(s *Source, database, schema, table string) (map[string]any, error) {
	sl, tl := Literal(schema, "mysql"), Literal(table, "mysql")
	run := func(query string, limit int) (Answer, error) { return runMySQL(s, database, query, limit) }
	columns, err := run("SELECT c.COLUMN_NAME, c.COLUMN_TYPE, c.IS_NULLABLE, c.COLUMN_DEFAULT, c.COLUMN_KEY, c.EXTRA, "+
		"(SELECT GROUP_CONCAT(CONCAT(k.REFERENCED_TABLE_NAME, '.', k.REFERENCED_COLUMN_NAME) SEPARATOR ', ') "+
		" FROM information_schema.KEY_COLUMN_USAGE k WHERE k.TABLE_SCHEMA = c.TABLE_SCHEMA AND k.TABLE_NAME = c.TABLE_NAME "+
		" AND k.COLUMN_NAME = c.COLUMN_NAME AND k.REFERENCED_TABLE_NAME IS NOT NULL), c.COLUMN_COMMENT "+
		"FROM information_schema.COLUMNS c WHERE c.TABLE_SCHEMA = "+sl+" AND c.TABLE_NAME = "+tl+" ORDER BY c.ORDINAL_POSITION", 5000)
	if err != nil {
		return nil, err
	}
	indexes, err := run("SELECT INDEX_NAME, NON_UNIQUE, GROUP_CONCAT(COLUMN_NAME ORDER BY SEQ_IN_INDEX SEPARATOR ', '), INDEX_TYPE "+
		"FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = "+sl+" AND TABLE_NAME = "+tl+" "+
		"GROUP BY INDEX_NAME, NON_UNIQUE, INDEX_TYPE ORDER BY INDEX_NAME <> 'PRIMARY', INDEX_NAME", 5000)
	if err != nil {
		return nil, err
	}
	outgoing, err := run("SELECT CONSTRAINT_NAME, GROUP_CONCAT(COLUMN_NAME ORDER BY ORDINAL_POSITION SEPARATOR ', '), "+
		"REFERENCED_TABLE_SCHEMA, REFERENCED_TABLE_NAME, GROUP_CONCAT(REFERENCED_COLUMN_NAME ORDER BY ORDINAL_POSITION SEPARATOR ', ') "+
		"FROM information_schema.KEY_COLUMN_USAGE WHERE TABLE_SCHEMA = "+sl+" AND TABLE_NAME = "+tl+" AND REFERENCED_TABLE_NAME IS NOT NULL "+
		"GROUP BY CONSTRAINT_NAME, REFERENCED_TABLE_SCHEMA, REFERENCED_TABLE_NAME ORDER BY CONSTRAINT_NAME", 5000)
	if err != nil {
		return nil, err
	}
	incoming, err := run("SELECT TABLE_SCHEMA, TABLE_NAME, CONSTRAINT_NAME, GROUP_CONCAT(COLUMN_NAME ORDER BY ORDINAL_POSITION SEPARATOR ', '), "+
		"GROUP_CONCAT(REFERENCED_COLUMN_NAME ORDER BY ORDINAL_POSITION SEPARATOR ', ') FROM information_schema.KEY_COLUMN_USAGE "+
		"WHERE REFERENCED_TABLE_SCHEMA = "+sl+" AND REFERENCED_TABLE_NAME = "+tl+" "+
		"GROUP BY TABLE_SCHEMA, TABLE_NAME, CONSTRAINT_NAME ORDER BY TABLE_NAME", 5000)
	if err != nil {
		return nil, err
	}
	kindAnswer, err := run("SELECT TABLE_TYPE FROM information_schema.TABLES WHERE TABLE_SCHEMA = "+sl+" AND TABLE_NAME = "+tl, 5)
	if err != nil {
		return nil, err
	}
	kinds := column(kindAnswer, 0)
	isView := len(kinds) > 0 && strings.Contains(str(kinds[0]), "VIEW")
	var definition any
	if isView {
		found, err := run("SELECT VIEW_DEFINITION FROM information_schema.VIEWS WHERE TABLE_SCHEMA = "+sl+" AND TABLE_NAME = "+tl, 5)
		if err != nil {
			return nil, err
		}
		if values := column(found, 0); len(values) > 0 && values[0] != nil {
			definition = *values[0]
		}
	}
	kind := "table"
	if definition != nil || isView {
		kind = "view"
	}
	columnList, primary := []map[string]any{}, []string{}
	for _, r := range columns.Rows {
		pk := str(r[4]) == "PRI"
		var fallback any
		if r[3] != nil {
			fallback = *r[3]
		}
		columnList = append(columnList, map[string]any{"name": str(r[0]), "type": str(r[1]), "nullable": str(r[2]) == "YES",
			"default": fallback, "pk": pk, "fk": str(r[6]), "extra": str(r[5]), "comment": str(r[7])})
		if pk {
			primary = append(primary, str(r[0]))
		}
	}
	indexList := []map[string]any{}
	for _, r := range indexes.Rows {
		name, unique := str(r[0]), str(r[1]) == "0"
		definition := fmt.Sprintf("PRIMARY KEY (%s)", str(r[2]))
		if name != "PRIMARY" {
			prefix := ""
			if unique {
				prefix = "UNIQUE "
			}
			definition = fmt.Sprintf("%sINDEX %s USING %s (%s)", prefix, name, str(r[3]), str(r[2]))
		}
		indexList = append(indexList, map[string]any{"name": name, "primary": name == "PRIMARY", "unique": unique, "definition": definition})
	}
	foreign := []map[string]any{}
	for _, r := range outgoing.Rows {
		foreign = append(foreign, map[string]any{"name": str(r[0]),
			"definition": fmt.Sprintf("FOREIGN KEY (%s) REFERENCES %s.%s(%s)", str(r[1]), str(r[2]), str(r[3]), str(r[4]))})
	}
	referenced := []map[string]any{}
	for _, r := range incoming.Rows {
		referenced = append(referenced, map[string]any{"schema": str(r[0]), "table": str(r[1]), "name": str(r[2]),
			"definition": fmt.Sprintf("FOREIGN KEY (%s) REFERENCES %s(%s)", str(r[3]), table, str(r[4]))})
	}
	return map[string]any{"kind": kind, "columns": columnList, "indexes": indexList, "foreign_keys": foreign,
		"referenced_by": referenced, "definition": definition, "primary_key": primary}, nil
}

func sqliteStructure(s *Source, table string) (map[string]any, error) {
	info, err := runSQLite(s, `SELECT name, type, "notnull", dflt_value, pk FROM pragma_table_info(?) ORDER BY cid`, 5000, table)
	if err != nil {
		return nil, err
	}
	keys, err := runSQLite(s, `SELECT id, "from", "table", "to" FROM pragma_foreign_key_list(?) ORDER BY id, seq`, 5000, table)
	if err != nil {
		return nil, err
	}
	targets := map[string][]string{}
	type part struct{ from, table, to string }
	grouped := map[string][]part{}
	order := []string{}
	for _, r := range keys.Rows {
		target := str(r[2])
		if r[3] != nil && *r[3] != "" {
			target += "." + *r[3]
		}
		targets[str(r[1])] = append(targets[str(r[1])], target)
		if _, ok := grouped[str(r[0])]; !ok {
			order = append(order, str(r[0]))
		}
		grouped[str(r[0])] = append(grouped[str(r[0])], part{str(r[1]), str(r[2]), str(r[3])})
	}
	master, err := runSQLite(s, "SELECT type, name, tbl_name, sql FROM sqlite_master WHERE tbl_name = ? OR name = ?", 5000, table, table)
	if err != nil {
		return nil, err
	}
	kind := "table"
	var definition, create any
	indexes := []map[string]any{}
	for _, r := range master.Rows {
		kindName, name, sqlText := str(r[0]), str(r[1]), r[3]
		if name == table {
			kind = kindName
			definition = nil
			if kindName == "view" && sqlText != nil {
				definition = *sqlText
			}
			create = nil
			if sqlText != nil {
				create = *sqlText
			}
		} else if kindName == "index" {
			text := fmt.Sprintf("(made by a constraint: %s)", name)
			if sqlText != nil && *sqlText != "" {
				text = *sqlText
			}
			indexes = append(indexes, map[string]any{"name": name, "definition": text, "primary": false,
				"unique": strings.Contains(strings.ToUpper(str(sqlText)), "UNIQUE") || strings.HasPrefix(name, "sqlite_autoindex")})
		}
	}
	referenced := []map[string]any{}
	others, err := runSQLite(s, `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite\_%' ESCAPE '\'`, 50_000)
	if err != nil {
		return nil, err
	}
	for _, other := range texts(column(others, 0)) {
		found, err := runSQLite(s, `SELECT id, "from", "table", "to" FROM pragma_foreign_key_list(?)`, 5000, other)
		if err != nil {
			return nil, err
		}
		for _, r := range found.Rows {
			if str(r[2]) == table {
				referenced = append(referenced, map[string]any{"schema": "main", "table": other, "name": "fk " + str(r[0]),
					"definition": fmt.Sprintf("FOREIGN KEY (%s) REFERENCES %s(%s)", str(r[1]), table, str(r[3]))})
			}
		}
	}
	columns := []map[string]any{}
	type ranked struct {
		name string
		rank int64
	}
	primary := []ranked{}
	for _, r := range info.Rows {
		var fallback any
		if r[3] != nil {
			fallback = *r[3]
		}
		rank := toInt(r[4])
		isKey := rank != nil && *rank != 0
		columns = append(columns, map[string]any{"name": str(r[0]), "type": str(r[1]), "nullable": r[2] == nil || *r[2] == "0",
			"default": fallback, "pk": isKey, "fk": strings.Join(targets[str(r[0])], ", ")})
		if isKey {
			primary = append(primary, ranked{str(r[0]), *rank})
		}
	}
	slices.SortStableFunc(primary, func(a, b ranked) int { return int(a.rank - b.rank) })
	primaryNames := []string{}
	for _, p := range primary {
		primaryNames = append(primaryNames, p.name)
	}
	foreign := []map[string]any{}
	for _, id := range order {
		parts := grouped[id]
		from, to := []string{}, []string{}
		for _, p := range parts {
			from, to = append(from, p.from), append(to, p.to)
		}
		foreign = append(foreign, map[string]any{"name": "fk " + id, "definition": fmt.Sprintf("FOREIGN KEY (%s) REFERENCES %s(%s)",
			strings.Join(from, ", "), parts[0].table, strings.Join(to, ", "))})
	}
	var sqlText any
	if kind == "table" {
		sqlText = create
	}
	return map[string]any{"kind": kind, "columns": columns, "indexes": indexes, "definition": definition, "foreign_keys": foreign,
		"referenced_by": referenced, "primary_key": primaryNames, "sql": sqlText}, nil
}

type keyEntry struct {
	at    time.Time
	names []string
}

var (
	primaryLock sync.Mutex
	primaryKeys = map[string]keyEntry{}
)

// PrimaryKey is a table's primary key columns, in order; kept for two minutes.
func PrimaryKey(s *Source, database, schema, table string) ([]string, error) {
	key := strings.Join([]string{s.ID, database, schema, table}, "\x00")
	primaryLock.Lock()
	hit, ok := primaryKeys[key]
	primaryLock.Unlock()
	if ok && time.Since(hit.at) < 2*time.Minute {
		return hit.names, nil
	}
	found := []string{}
	switch s.Engine {
	case "postgres":
		rel := Literal(Qualified(orDefault(schema, "public"), table, "postgres"), "postgres")
		a, err := runPostgres(s, database, "SELECT a.attname FROM pg_index i JOIN pg_attribute a ON a.attrelid = i.indrelid "+
			"AND a.attnum = ANY (i.indkey) WHERE i.indrelid = "+rel+"::regclass AND i.indisprimary "+
			"ORDER BY array_position(i.indkey, a.attnum)", 100)
		if err != nil {
			return nil, err
		}
		found = texts(column(a, 0))
	case "mysql":
		a, err := runMySQL(s, database, "SELECT COLUMN_NAME FROM information_schema.KEY_COLUMN_USAGE WHERE CONSTRAINT_NAME = 'PRIMARY' "+
			"AND TABLE_SCHEMA = "+Literal(orDefault(schema, database), "mysql")+" AND TABLE_NAME = "+Literal(table, "mysql")+" ORDER BY ORDINAL_POSITION", 100)
		if err != nil {
			return nil, err
		}
		found = texts(column(a, 0))
	case "sqlite":
		a, err := runSQLite(s, "SELECT name, pk FROM pragma_table_info(?) WHERE pk > 0", 100, table)
		if err != nil {
			return nil, err
		}
		rows := append([][]*string{}, a.Rows...)
		rank := func(row []*string) int64 {
			if n := toInt(row[1]); n != nil {
				return *n
			}
			return 0
		}
		slices.SortStableFunc(rows, func(a, b []*string) int { return int(rank(a) - rank(b)) })
		found = texts(column(Answer{Rows: rows}, 0))
	}
	primaryLock.Lock()
	primaryKeys[key] = keyEntry{time.Now(), found}
	primaryLock.Unlock()
	return found, nil
}

// Rows are a page of a table's rows (Redis: a key's value).
func Rows(s *Source, database, schema, table, where, order string, descending bool, limit, offset int) (map[string]any, error) {
	if s.Engine == "redis" {
		return redisValue(s, database, table, limit, offset)
	}
	engine := s.Engine
	if limit == 0 {
		limit = 100
	}
	limit = max(1, min(limit, 1000))
	offset = max(0, offset)
	condition, err := CheckWhere(where, engine)
	if err != nil {
		return nil, err
	}
	query := "SELECT * FROM " + Qualified(schema, table, engine)
	if condition != "" {
		query += " WHERE (" + condition + ")"
	}
	orderBy := []string{}
	if order != "" {
		orderBy = []string{order}
	} else if orderBy, err = PrimaryKey(s, database, schema, table); err != nil {
		return nil, err
	}
	if len(orderBy) > 0 {
		direction := ""
		if descending {
			direction = " DESC"
		}
		parts := []string{}
		for _, name := range orderBy {
			parts = append(parts, Ident(name, engine)+direction)
		}
		query += " ORDER BY " + strings.Join(parts, ", ")
	}
	query += " LIMIT " + strconv.Itoa(limit+1)
	if offset > 0 {
		query += " OFFSET " + strconv.Itoa(offset)
	}
	a, err := runSQL(s, database, query, limit)
	if err != nil {
		return nil, err
	}
	if len(a.Columns) == 0 {
		// MySQL says nothing about the columns of an empty answer: take them from the table.
		if found, err := Structure(s, database, schema, table); err == nil {
			if columns, ok := found["columns"].([]map[string]any); ok {
				for _, c := range columns {
					a.Columns = append(a.Columns, fmt.Sprint(c["name"]))
				}
			} else if columns, ok := found["columns"].([]any); ok {
				for _, c := range columns {
					if m, ok := c.(map[string]any); ok {
						a.Columns = append(a.Columns, fmt.Sprint(m["name"]))
					}
				}
			}
		} else {
			return nil, err
		}
	}
	return a.M(map[string]any{"offset": offset, "limit": limit, "order": orderBy, "descending": descending, "sql": query}), nil
}

// Count is how many rows match; nil when the answer is not a number.
func Count(s *Source, database, schema, table, where string) (*int64, error) {
	condition, err := CheckWhere(where, s.Engine)
	if err != nil {
		return nil, err
	}
	query := "SELECT count(*) FROM " + Qualified(schema, table, s.Engine)
	if condition != "" {
		query += " WHERE (" + condition + ")"
	}
	a, err := runSQL(s, database, query, 2)
	if err != nil {
		return nil, err
	}
	if found := column(a, 0); len(found) > 0 {
		return toInt(found[0]), nil
	}
	return nil, nil
}

// Query is the SQL box: each reading statement runs on its own and every answer comes back (Postgres would give only
// the last).
func Query(s *Source, database, text string) (map[string]any, error) {
	if s.Engine == "redis" {
		return redisCommands(s, database, text)
	}
	statements, err := CheckReadOnly(text, s.Engine)
	if err != nil {
		return nil, err
	}
	if len(statements) > 20 {
		return nil, fail("At most 20 statements at once.")
	}
	started := time.Now()
	results := []map[string]any{}
	for _, statement := range statements {
		a, err := runSQL(s, database, statement, RowLimit)
		if err != nil {
			return nil, err
		}
		results = append(results, a.M(map[string]any{"statement": statement}))
	}
	return map[string]any{"results": results, "elapsed": since(started)}, nil
}
