package db

import (
	"encoding/hex"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Statement checks: the SQL box and the Data tab's filter run reading statements only. The checks look at the code
// of a statement with its strings and comments taken out, so a ";" or a keyword inside a string can't fool them.

var readStarts = map[string][]string{
	"postgres": {"select", "with", "show", "explain", "values", "table"},
	"mysql":    {"select", "with", "show", "explain", "describe", "desc", "values", "table"},
	"sqlite":   {"select", "with", "explain", "values", "pragma"},
}

var forbidden = regexp.MustCompile(`(?i)\b(read\s+write|into\s+outfile|into\s+dumpfile|` +
	`set_config|pg_terminate_backend|pg_cancel_backend|pg_reload_conf|pg_rotate_logfile|lo_import|lo_export|lo_unlink|` +
	`dblink\w*|pg_file_write|load_extension)\b`)

var dollarTag = regexp.MustCompile(`^\$([A-Za-z_][A-Za-z0-9_]*)?\$`)

// Statement is one statement of a script: its text, and its skeleton with strings and quoted names emptied (” ""
// “) and comments removed.
type Statement struct{ Text, Skeleton string }

func isAlnum(r byte) bool {
	return r == '_' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r >= 0x80
}

// SplitSQL splits a script into statements. It knows -- and /* */ comments, MySQL's # comments and backslash
// escapes, Postgres E” strings and dollar quoting ($$…$$, $tag$…$tag$).
func SplitSQL(sql, engine string) ([]Statement, error) {
	var statements []Statement
	var text, skeleton strings.Builder
	quote, escapes := "", false
	mysql := engine == "mysql"
	i, n := 0, len(sql)
	for i < n {
		c := sql[i]
		switch {
		case quote == "'" || quote == `"` || quote == "`":
			if c == '\\' && escapes && i+1 < n {
				text.WriteString(sql[i : i+2])
				i += 2
				continue
			}
			text.WriteByte(c)
			if string(c) == quote {
				if i+1 < n && string(sql[i+1]) == quote {
					text.WriteString(quote)
					i += 2
					continue
				}
				quote = ""
				skeleton.WriteByte(c)
			}
			i++
			continue
		case quote == "--":
			text.WriteByte(c)
			if c == '\n' {
				quote = ""
				skeleton.WriteByte(' ')
			}
			i++
			continue
		case quote == "/*":
			if strings.HasPrefix(sql[i:], "*/") {
				text.WriteString("*/")
				i += 2
				quote = ""
				skeleton.WriteByte(' ')
				continue
			}
			text.WriteByte(c)
			i++
			continue
		case quote != "": // a dollar-quoted string
			if strings.HasPrefix(sql[i:], quote) {
				text.WriteString(quote)
				skeleton.WriteString("''")
				i += len(quote)
				quote = ""
				continue
			}
			text.WriteByte(c)
			i++
			continue
		}
		switch {
		case c == '\'' || c == '"' || c == '`':
			quote = string(c)
			// Backslash escapes: MySQL strings, and Postgres E'…' strings.
			escapeString := engine == "postgres" && c == '\'' && i > 0 && (sql[i-1] == 'e' || sql[i-1] == 'E') &&
				(i < 2 || !isAlnum(sql[i-2]))
			escapes = (mysql && c != '`') || escapeString
			text.WriteByte(c)
			skeleton.WriteByte(c)
		case strings.HasPrefix(sql[i:], "--") || (mysql && c == '#'):
			quote = "--"
			text.WriteByte(c)
		case strings.HasPrefix(sql[i:], "/*"):
			quote = "/*"
			text.WriteString("/*")
			i += 2
			continue
		case c == '$' && engine == "postgres" && dollarTag.MatchString(sql[i:]):
			tag := dollarTag.FindString(sql[i:])
			quote = tag
			text.WriteString(tag)
			i += len(tag)
			continue
		case c == ';':
			statements = append(statements, Statement{text.String(), skeleton.String()})
			text.Reset()
			skeleton.Reset()
		default:
			text.WriteByte(c)
			skeleton.WriteByte(c)
		}
		i++
	}
	if quote != "" && quote != "--" && quote != "/*" {
		return nil, fail("A quote is not closed.")
	}
	statements = append(statements, Statement{text.String(), skeleton.String()})
	found := []Statement{}
	for _, s := range statements {
		if k := strings.TrimSpace(s.Skeleton); k != "" {
			found = append(found, Statement{strings.TrimSpace(s.Text), k})
		}
	}
	return found, nil
}

var firstWord = regexp.MustCompile(`^\(*\s*([A-Za-z]+)`)

// CheckReadOnly is the statements of a script, or an error when one of them isn't a reading statement.
func CheckReadOnly(sql, engine string) ([]string, error) {
	statements, err := SplitSQL(sql, engine)
	if err != nil {
		return nil, err
	}
	if len(statements) == 0 {
		return nil, fail("Write a query first.")
	}
	allowed := readStarts[engine]
	for _, s := range statements {
		word := ""
		if match := firstWord.FindStringSubmatch(s.Skeleton); match != nil {
			word = strings.ToLower(match[1])
		}
		if !slices.Contains(allowed, word) {
			shown := word
			if shown == "" {
				shown = cutRunes(s.Text, 20)
			}
			names := []string{}
			for _, w := range allowed {
				names = append(names, strings.ToUpper(w))
			}
			slices.Sort(names)
			return nil, fail("Read only: “%s” is not run here. Only %s statements are.", strings.ToUpper(shown), strings.Join(names, ", "))
		}
		if strings.Contains(s.Skeleton, `\`) {
			return nil, fail("Read only: client commands (a backslash outside a string) are not run here.")
		}
		if bad := forbidden.FindString(s.Skeleton); bad != "" {
			return nil, fail("Read only: “%s” is not run here.", bad)
		}
		if engine == "sqlite" && word == "pragma" && strings.Contains(s.Skeleton, "=") {
			return nil, fail("Read only: a PRAGMA that sets a value is not run here.")
		}
	}
	texts := make([]string, len(statements))
	for i, s := range statements {
		texts[i] = s.Text
	}
	return texts, nil
}

// CheckWhere checks a WHERE condition from the Data tab: one expression, no second statement, nothing the SQL box
// would refuse.
func CheckWhere(where, engine string) (string, error) {
	where = strings.TrimSpace(where)
	if where == "" {
		return "", nil
	}
	statements, err := SplitSQL(where, engine)
	if err != nil {
		return "", err
	}
	if len(statements) != 1 {
		return "", fail("The filter is one condition, without ;")
	}
	if strings.Contains(statements[0].Skeleton, `\`) || forbidden.MatchString(statements[0].Skeleton) {
		return "", fail("Read only: that filter is not run here.")
	}
	return statements[0].Text, nil
}

// Quoting ---------------------------------------------------------------------------------------------------------

// Ident quotes a name.
func Ident(name, engine string) string {
	if engine == "mysql" {
		return "`" + strings.ReplaceAll(name, "`", "``") + "`"
	}
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// Literal quotes a value.
func Literal(value, engine string) string {
	if engine == "mysql" {
		value = strings.ReplaceAll(value, `\`, `\\`)
	}
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

// Qualified is schema.table (SQLite: the table).
func Qualified(schema, table, engine string) string {
	if engine == "sqlite" || schema == "" {
		return Ident(table, engine)
	}
	return Ident(schema, engine) + "." + Ident(table, engine)
}

// Cells -----------------------------------------------------------------------------------------------------------

// CellLimit is how many characters of one value go to the page; longer ones are cut and marked.
const CellLimit = 10_000

func cutRunes(text string, n int) string {
	if utf8.RuneCountInString(text) <= n {
		return text
	}
	runes := []rune(text)
	return string(runes[:n])
}

// grouped writes a whole number with thousands commas, like Python's f"{n:,}".
func grouped(n int) string {
	digits := strconv.Itoa(n)
	var out strings.Builder
	for i, d := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			out.WriteByte(',')
		}
		out.WriteRune(d)
	}
	return out.String()
}

// textCell is a text value for the page: nil stays nil, a long one is cut.
func textCell(text string) *string {
	text = strings.ToValidUTF8(text, "�")
	if count := utf8.RuneCountInString(text); count > CellLimit {
		text = cutRunes(text, CellLimit) + fmt.Sprintf("… [cut: %s characters in all]", grouped(count))
	}
	return &text
}

// bytesCell writes bytes as x'…' hex, cut after half the limit.
func bytesCell(data []byte) *string {
	shown := data[:min(len(data), CellLimit/2)]
	text := "x'" + hex.EncodeToString(shown) + "'"
	if len(data) > CellLimit/2 {
		text += fmt.Sprintf("… (%s bytes)", grouped(len(data)))
	}
	return &text
}

// pyFloat writes a number the way Python's str() does (100.0, 1.5e-05, 1e+16).
func pyFloat(f float64) string {
	switch {
	case math.IsNaN(f):
		return "nan"
	case math.IsInf(f, 1):
		return "inf"
	case math.IsInf(f, -1):
		return "-inf"
	}
	scientific := strconv.FormatFloat(f, 'e', -1, 64)
	exponent, _ := strconv.Atoi(scientific[strings.IndexByte(scientific, 'e')+1:])
	if f != 0 && (exponent < -4 || exponent >= 16) {
		return scientific
	}
	fixed := strconv.FormatFloat(f, 'f', -1, 64)
	if !strings.ContainsAny(fixed, ".") {
		fixed += ".0"
	}
	return fixed
}

// Cell is any value as the page shows it.
func Cell(value any) *string {
	switch v := value.(type) {
	case nil:
		return nil
	case *string:
		if v == nil {
			return nil
		}
		return textCell(*v)
	case string:
		return textCell(v)
	case []byte:
		return bytesCell(v)
	case float64:
		return textCell(pyFloat(v))
	case int64:
		return textCell(strconv.FormatInt(v, 10))
	case int:
		return textCell(strconv.Itoa(v))
	case bool:
		if v {
			return textCell("True")
		}
		return textCell("False")
	}
	return textCell(fmt.Sprint(value))
}

func isSpace(r rune) bool { return unicode.IsSpace(r) }
