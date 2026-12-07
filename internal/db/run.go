package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/ncruces/go-sqlite3"
)

// Answer is one result, ready for the page.
type Answer struct {
	Columns []string
	Rows    [][]*string
	More    bool
	Elapsed int64 // milliseconds
}

// M is the answer as JSON for the page, with extra keys.
func (a Answer) M(extra map[string]any) map[string]any {
	found := map[string]any{"columns": a.Columns, "rows": a.Rows, "more": a.More, "elapsed": a.Elapsed}
	for key, value := range extra {
		found[key] = value
	}
	return found
}

func since(started time.Time) int64 { return time.Since(started).Milliseconds() }

func answer(columns []string, rows [][]*string, more bool, started time.Time) Answer {
	if columns == nil {
		columns = []string{}
	}
	if rows == nil {
		rows = [][]*string{}
	}
	return Answer{columns, rows, more, since(started)}
}

func orDefault(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// Postgres --------------------------------------------------------------------------------------------------------

func runPostgres(s *Source, database, query string, maxRows int) (Answer, error) {
	if s.Via == "host" {
		return postgresDirect(s, database, query, maxRows)
	}
	extra := map[string]string{
		"PGOPTIONS":  fmt.Sprintf("-c default_transaction_read_only=on -c statement_timeout=%d", statementTimeout*1000),
		"PGPASSWORD": s.Password, "PGCONNECT_TIMEOUT": "8", "PGAPPNAME": "ervin-dev-tools"}
	argv, dir := execPrefix(s, keys(extra), "psql")
	argv = append(argv, "-X", "-q", "-v", "ON_ERROR_STOP=1", "--csv", "-P", "null="+null, "-U", orDefault(s.User, "postgres"),
		"-d", orDefault(database, s.Database, "postgres"), "-c", query)
	started := time.Now()
	found, err := streamCommand(argv, dir, environment(extra), ReadCSV, maxRows, clientTimeout, nil)
	if err != nil {
		return Answer{}, err
	}
	if found.code != 0 {
		return Answer{}, fail("%s", explainError(found.stderr, s, "psql"))
	}
	return answer(found.columns, found.rows, found.more, started), nil
}

// postgresDirect asks a server outside Docker over the network. The simple protocol gives every value as the
// server's own text, the same text psql prints.
func postgresDirect(s *Source, database, query string, maxRows int) (Answer, error) {
	config, err := pgx.ParseConfig("")
	if err != nil {
		return Answer{}, fail("%s", err)
	}
	config.Host, config.Port = s.Host, uint16(s.port())
	config.User, config.Password = orDefault(s.User, "postgres"), s.Password
	config.Database = orDefault(database, s.Database, "postgres")
	config.ConnectTimeout = 8 * time.Second
	config.RuntimeParams["default_transaction_read_only"] = "on"
	config.RuntimeParams["statement_timeout"] = strconv.Itoa(statementTimeout * 1000)
	config.RuntimeParams["application_name"] = "ervin-dev-tools"
	config.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	ctx, cancel := context.WithTimeout(context.Background(), clientTimeout)
	defer cancel()
	started := time.Now()
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		return Answer{}, directError(err, s, query)
	}
	defer conn.Close(context.Background())
	rows, err := conn.Query(ctx, query)
	if err != nil {
		return Answer{}, directError(err, s, query)
	}
	defer rows.Close()
	columns := []string{}
	for _, field := range rows.FieldDescriptions() {
		columns = append(columns, field.Name)
	}
	found := [][]*string{}
	more := false
	for rows.Next() {
		if len(found) >= maxRows {
			more = true
			break
		}
		values := rows.RawValues()
		row := make([]*string, len(values))
		for i, value := range values {
			if value != nil {
				row[i] = textCell(string(value))
			}
		}
		found = append(found, row)
	}
	if more {
		conn.PgConn().CancelRequest(context.Background())
	} else if err := rows.Err(); err != nil {
		return Answer{}, directError(err, s, query)
	}
	return answer(columns, found, more, started), nil
}

// directError turns a driver's error into words for the page: a server's error reads as its client prints it
// (psql's ERROR/LINE/DETAIL lines, mysql's "ERROR 1146 (42S02) at line 1: …"), the same as through a container.
func directError(err error, s *Source, query string) error {
	var pgErr *pgconn.PgError
	var myErr *mysql.MySQLError
	var netErr net.Error
	text := err.Error()
	switch {
	case errors.As(err, &pgErr):
		return fail("%s", explainError(psqlText(pgErr, query), s, "psql"))
	case errors.As(err, &myErr):
		state := string(myErr.SQLState[:])
		if myErr.SQLState == [5]byte{} {
			state = "HY000"
		}
		return fail("%s", explainError(fmt.Sprintf("ERROR %d (%s) at line 1: %s", myErr.Number, state, myErr.Message), s, "mysql"))
	case errors.Is(err, context.DeadlineExceeded):
		return fail("No answer within %d s.", int(clientTimeout.Seconds()))
	case errors.As(err, &netErr), strings.Contains(strings.ToLower(text), "connection refused"):
		return fail("Nothing answers at %s:%d.\n%s", s.Host, s.port(), text)
	}
	return fail("%s", text)
}

// MySQL -----------------------------------------------------------------------------------------------------------

func runMySQL(s *Source, database, query string, maxRows int) (Answer, error) {
	if s.Via == "host" {
		return mysqlDirect(s, database, query, maxRows)
	}
	limit := fmt.Sprintf("SET SESSION MAX_EXECUTION_TIME=%d", statementTimeout*1000)
	if s.Variant == "mariadb" {
		limit = fmt.Sprintf("SET SESSION max_statement_time=%d", statementTimeout)
	}
	extra := map[string]string{"MYSQL_PWD": s.Password}
	s.mu.Lock()
	programs := []string{"mysql", "mariadb"}
	if s.Variant == "mariadb" {
		programs = []string{"mariadb", "mysql"}
	}
	if s.client != "" {
		programs = []string{s.client}
	}
	hexOK := !s.noHex
	s.mu.Unlock()
	lastError := ""
	for _, program := range programs {
		argv, dir := execPrefix(s, keys(extra), program)
		argv = append(argv, "--xml", "--default-character-set=utf8mb4", "--connect-timeout=8",
			"--init-command=SET SESSION TRANSACTION READ ONLY; "+limit, "-u", orDefault(s.User, "root"))
		if hexOK {
			argv = append(argv, "--binary-as-hex")
		}
		if name := orDefault(database, s.Database); name != "" {
			argv = append(argv, "-D", name)
		}
		argv = append(argv, "-e", query)
		started := time.Now()
		found, err := streamCommand(argv, dir, environment(extra), ReadXML, maxRows, clientTimeout, nil)
		if err != nil {
			return Answer{}, err
		}
		if found.code == 0 {
			s.mu.Lock()
			s.client = program // a name inside the container, remembered for the next call
			s.mu.Unlock()
			return answer(found.columns, found.rows, found.more, started), nil
		}
		lower := strings.ToLower(found.stderr)
		if strings.Contains(lower, "binary-as-hex") && (strings.Contains(lower, "unknown option") || strings.Contains(lower, "unknown variable")) {
			s.mu.Lock()
			s.noHex = true
			s.mu.Unlock()
			return runMySQL(s, database, query, maxRows)
		}
		lastError = explainError(found.stderr, s, program)
		// mariadb images from 11 on have no `mysql`, older ones no `mariadb`: try the other name once.
		if strings.Contains(lower, "executable file not found") || (strings.Contains(lower, "not found") && strings.Contains(lower, program)) {
			continue
		}
		break
	}
	return Answer{}, fail("%s", lastError)
}

func isBinary(typeName string) bool {
	upper := strings.ToUpper(typeName)
	return strings.Contains(upper, "BINARY") || strings.Contains(upper, "BLOB") || upper == "BIT" || upper == "GEOMETRY"
}

// mysqlDirect asks a server outside Docker over the network, in a read-only session with a time limit. Binary
// values are written as 0x… hex, the way the mysql client's --binary-as-hex does.
func mysqlDirect(s *Source, database, query string, maxRows int) (Answer, error) {
	config := mysql.NewConfig()
	config.Net, config.Addr = "tcp", net.JoinHostPort(s.Host, strconv.Itoa(s.port()))
	config.User, config.Passwd = orDefault(s.User, "root"), s.Password
	config.DBName = orDefault(database, s.Database)
	config.Timeout, config.ReadTimeout = 8*time.Second, clientTimeout
	config.AllowNativePasswords, config.AllowCleartextPasswords = true, false
	connector, err := mysql.NewConnector(config)
	if err != nil {
		return Answer{}, fail("%s", err)
	}
	pool := sql.OpenDB(connector)
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), clientTimeout)
	defer cancel()
	started := time.Now()
	conn, err := pool.Conn(ctx)
	if err != nil {
		return Answer{}, directError(err, s, query)
	}
	defer conn.Close()
	var version string
	if err := conn.QueryRowContext(ctx, "SELECT VERSION()").Scan(&version); err != nil {
		return Answer{}, directError(err, s, query)
	}
	limit := fmt.Sprintf("SET SESSION MAX_EXECUTION_TIME=%d", statementTimeout*1000)
	if strings.Contains(strings.ToLower(version), "mariadb") {
		limit = fmt.Sprintf("SET SESSION max_statement_time=%d", statementTimeout)
	}
	for _, setup := range []string{"SET SESSION TRANSACTION READ ONLY", limit} {
		if _, err := conn.ExecContext(ctx, setup); err != nil {
			return Answer{}, directError(err, s, query)
		}
	}
	rows, err := conn.QueryContext(ctx, query)
	if err != nil {
		return Answer{}, directError(err, s, query)
	}
	defer rows.Close()
	columns, _ := rows.Columns()
	types, _ := rows.ColumnTypes()
	binary := make([]bool, len(columns))
	for i, kind := range types {
		binary[i] = isBinary(kind.DatabaseTypeName())
	}
	found := [][]*string{}
	more := false
	values := make([]sql.RawBytes, len(columns))
	pointers := make([]any, len(columns))
	for i := range values {
		pointers[i] = &values[i]
	}
	for rows.Next() {
		if len(found) >= maxRows {
			more = true
			break
		}
		if err := rows.Scan(pointers...); err != nil {
			return Answer{}, directError(err, s, query)
		}
		row := make([]*string, len(columns))
		for i, value := range values {
			switch {
			case value == nil:
			case binary[i]:
				row[i] = textCell("0x" + strings.ToUpper(fmt.Sprintf("%x", []byte(value))))
			default:
				row[i] = textCell(string(value))
			}
		}
		found = append(found, row)
	}
	if !more {
		if err := rows.Err(); err != nil {
			return Answer{}, directError(err, s, query)
		}
	}
	return answer(columns, found, more, started), nil
}

// SQLite ----------------------------------------------------------------------------------------------------------

// runSQLite reads a SQLite file, opened read only, one statement at a time. Values come as SQLite stores them
// (text stays the same text), like Python's sqlite3 module gives them.
func runSQLite(s *Source, query string, maxRows int, params ...string) (Answer, error) {
	if s.Path == "" {
		return Answer{}, fail("The file is gone: %s", s.Path)
	}
	if _, err := os.Stat(s.Path); err != nil {
		return Answer{}, fail("The file is gone: %s", s.Path)
	}
	started := time.Now()
	conn, err := sqlite3.OpenFlags(s.Path, sqlite3.OPEN_READONLY)
	if err != nil {
		return Answer{}, fail("Can't open %s: %s", filepath.Base(s.Path), err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), statementTimeout*time.Second)
	defer cancel()
	conn.SetInterrupt(ctx)
	_ = conn.BusyTimeout(5 * time.Second)
	if err := conn.Exec("PRAGMA query_only = ON"); err != nil {
		return Answer{}, sqliteError(err, ctx)
	}
	stmt, tail, err := conn.Prepare(query)
	if err != nil {
		return Answer{}, sqliteError(err, ctx)
	}
	if stmt == nil {
		return answer(nil, nil, false, started), nil
	}
	defer stmt.Close()
	if strings.TrimSpace(tail) != "" && strings.Trim(strings.TrimSpace(tail), ";") != "" {
		return Answer{}, fail("You can only execute one statement at a time.")
	}
	for i, value := range params {
		if err := stmt.BindText(i+1, value); err != nil {
			return Answer{}, sqliteError(err, ctx)
		}
	}
	columns := make([]string, stmt.ColumnCount())
	for i := range columns {
		columns[i] = stmt.ColumnName(i)
	}
	rows := [][]*string{}
	more := false
	for stmt.Step() {
		if len(rows) >= maxRows {
			more = true
			break
		}
		row := make([]*string, len(columns))
		for i := range columns {
			switch stmt.ColumnType(i) {
			case sqlite3.NULL:
			case sqlite3.INTEGER:
				row[i] = Cell(stmt.ColumnInt64(i))
			case sqlite3.FLOAT:
				row[i] = Cell(stmt.ColumnFloat(i))
			case sqlite3.BLOB:
				row[i] = bytesCell(stmt.ColumnBlob(i, nil))
			default:
				row[i] = textCell(stmt.ColumnText(i))
			}
		}
		rows = append(rows, row)
	}
	if err := stmt.Err(); err != nil {
		return Answer{}, sqliteError(err, ctx)
	}
	return answer(columns, rows, more, started), nil
}

func sqliteError(err error, ctx context.Context) error {
	if ctx.Err() != nil || strings.Contains(err.Error(), "interrupt") {
		return fail("The query ran longer than %d s and was stopped.", statementTimeout)
	}
	// "sqlite3: SQL logic error: no such table: x": the message alone, as Python's sqlite3 gives it.
	text := strings.TrimPrefix(err.Error(), "sqlite3: ")
	if _, message, ok := strings.Cut(text, ": "); ok && message != "" {
		text = message
	}
	return fail("%s", text)
}

// runSQL runs one statement on any SQL source.
func runSQL(s *Source, database, query string, maxRows int) (Answer, error) {
	switch s.Engine {
	case "postgres":
		return runPostgres(s, database, query, maxRows)
	case "mysql":
		return runMySQL(s, database, query, maxRows)
	case "sqlite":
		return runSQLite(s, query, maxRows)
	}
	return Answer{}, fail("%s has no SQL.", title(s.Engine))
}

func column(a Answer, index int) []*string {
	found := []*string{}
	for _, row := range a.Rows {
		if index < len(row) {
			found = append(found, row[index])
		}
	}
	return found
}

func texts(values []*string) []string {
	found := []string{}
	for _, value := range values {
		if value != nil {
			found = append(found, *value)
		} else {
			found = append(found, "")
		}
	}
	return found
}

// toInt reads a number the way Python's int(float(value)) does; nil when it is none.
func toInt(value *string) *int64 {
	if value == nil {
		return nil
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(*value), 64)
	if err != nil {
		return nil
	}
	n := int64(f)
	return &n
}

// psqlText is a Postgres error as psql prints it.
func psqlText(e *pgconn.PgError, query string) string {
	var out strings.Builder
	fmt.Fprintf(&out, "%s:  %s\n", orDefault(e.Severity, "ERROR"), e.Message)
	if e.Position > 0 {
		out.WriteString(errorPosition(query, int(e.Position)))
	}
	for _, field := range [][2]string{{"DETAIL", e.Detail}, {"HINT", e.Hint}, {"QUERY", e.InternalQuery}, {"CONTEXT", e.Where}} {
		if field[1] != "" {
			fmt.Fprintf(&out, "%s:  %s\n", field[0], field[1])
		}
	}
	return out.String()
}

// errorPosition is libpq's LINE n: … line with a ^ under the error's character, cut to 60 columns around it.
func errorPosition(query string, position int) string {
	const displaySize, minRightCut = 60, 10
	runes := []rune(query)
	loc := position - 1
	columns := make([]int, len(runes)+1) // the screen column each character starts at
	line, begin, end := 1, 0, -1
	column := 0
	n := 0
	for ; n < len(runes); n++ {
		columns[n] = column
		c := runes[n]
		if c == '\t' {
			runes[n] = ' '
		} else if c == '\r' || c == '\n' {
			if n < loc {
				if c == '\r' || n == 0 || runes[n-1] != '\r' {
					line++
				}
				begin = n + 1
			} else {
				end = n
				break
			}
		}
		column += max(1, displayWidth(runes[n]))
	}
	if end < 0 {
		end = n
		columns[end] = column
	}
	loc = min(loc, n)
	cutLeft, cutRight := false, false
	if columns[end]-columns[begin] > displaySize {
		if columns[begin]+displaySize >= columns[loc]+minRightCut {
			for columns[end]-columns[begin] > displaySize {
				end--
			}
			cutRight = true
		} else {
			for columns[loc]+minRightCut < columns[end] {
				end--
				cutRight = true
			}
			for columns[end]-columns[begin] > displaySize {
				begin++
				cutLeft = true
			}
		}
	}
	prefix := fmt.Sprintf("LINE %d: ", line)
	if cutLeft {
		prefix += "..."
	}
	text := prefix + string(runes[begin:end])
	if cutRight {
		text += "..."
	}
	return text + "\n" + strings.Repeat(" ", len(prefix)+columns[loc]-columns[begin]) + "^\n"
}

// displayWidth is 2 for East Asian wide characters, 0 for control characters, else 1 (Postgres' ucs_wcwidth).
func displayWidth(r rune) int {
	switch {
	case r < 32 || (r >= 0x7f && r < 0xa0):
		return 0
	case r >= 0x1100 && (r <= 0x115f || (r >= 0x2e80 && r <= 0xa4cf && r != 0x303f) || (r >= 0xac00 && r <= 0xd7a3) ||
		(r >= 0xf900 && r <= 0xfaff) || (r >= 0xfe30 && r <= 0xfe6f) || (r >= 0xff00 && r <= 0xff60) ||
		(r >= 0xffe0 && r <= 0xffe6) || (r >= 0x1f300 && r <= 0x1f64f) || (r >= 0x1f900 && r <= 0x1f9ff) ||
		(r >= 0x20000 && r <= 0x2fffd) || (r >= 0x30000 && r <= 0x3fffd)):
		return 2
	}
	return 1
}
