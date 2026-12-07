package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/redis/go-redis/v9"
)

// Redis, read only: only reading commands run. A Compose service is asked with redis-cli inside its container
// (--json from redis-cli 7, the quoted --no-raw output before); a server elsewhere directly. Both give the same
// values: strings, whole numbers, nil and lists.

var redisRead = map[string]bool{}

func init() {
	for _, name := range strings.Fields(`GET MGET STRLEN GETRANGE SUBSTR HGET HGETALL HKEYS HVALS HLEN HMGET HSCAN HEXISTS
		HSTRLEN HRANDFIELD LRANGE LLEN LINDEX LPOS SMEMBERS SCARD SISMEMBER SMISMEMBER SSCAN SRANDMEMBER SINTER SUNION SDIFF
		SINTERCARD ZRANGE ZREVRANGE ZRANGEBYSCORE ZREVRANGEBYSCORE ZRANGEBYLEX ZREVRANGEBYLEX ZSCORE ZMSCORE ZCARD ZCOUNT
		ZLEXCOUNT ZRANK ZREVRANK ZSCAN ZRANDMEMBER XRANGE XREVRANGE XLEN XINFO XPENDING TYPE TTL PTTL EXPIRETIME PEXPIRETIME
		EXISTS SCAN KEYS DBSIZE INFO PING ECHO TIME LASTSAVE RANDOMKEY BITCOUNT BITPOS GETBIT PFCOUNT GEOPOS GEODIST GEOHASH
		GEOSEARCH GEORADIUS_RO GEORADIUSBYMEMBER_RO JSON.GET JSON.TYPE JSON.MGET JSON.OBJKEYS JSON.OBJLEN JSON.ARRLEN
		JSON.STRLEN LCS`) {
		redisRead[name] = true
	}
}

var redisReadSubcommands = map[string][]string{"MEMORY": {"USAGE", "STATS", "DOCTOR"}, "OBJECT": {"ENCODING", "FREQ", "IDLETIME", "REFCOUNT"},
	"CONFIG": {"GET"}, "CLIENT": {"LIST", "INFO", "GETNAME"}, "COMMAND": {"COUNT", "INFO", "DOCS", "LIST"}}

var redisEscapes = map[byte]string{'n': "\n", 'r': "\r", 't': "\t", 'b': "\b", 'a': "\a", '"': `"`, '\\': `\`}

func isHex(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

// RedisSplit reads a redis-cli command line as its arguments: spaces split them, "…" with \n \xHH escapes and '…'
// quote them.
func RedisSplit(line string) ([]string, error) {
	args := []string{}
	runes := []rune(line)
	i, n := 0, len(runes)
	for i < n {
		for i < n && isSpace(runes[i]) {
			i++
		}
		if i >= n {
			break
		}
		var current strings.Builder
		switch runes[i] {
		case '"':
			i++
			for {
				if i >= n {
					return nil, fail("A quote is not closed.")
				}
				c := runes[i]
				if c == '\\' && i+1 < n {
					next := runes[i+1]
					if next == 'x' && i+3 < n && runes[i+2] < 128 && runes[i+3] < 128 && isHex(byte(runes[i+2])) && isHex(byte(runes[i+3])) {
						value, _ := strconv.ParseUint(string(runes[i+2:i+4]), 16, 8)
						current.WriteRune(rune(value))
						i += 4
						continue
					}
					if next < 128 {
						if escaped, ok := redisEscapes[byte(next)]; ok {
							current.WriteString(escaped)
							i += 2
							continue
						}
					}
					current.WriteRune(next)
					i += 2
					continue
				}
				if c == '"' {
					i++
					break
				}
				current.WriteRune(c)
				i++
			}
		case '\'':
			i++
			for {
				if i >= n {
					return nil, fail("A quote is not closed.")
				}
				c := runes[i]
				if c == '\\' && i+1 < n && runes[i+1] == '\'' {
					current.WriteRune('\'')
					i += 2
					continue
				}
				if c == '\'' {
					i++
					break
				}
				current.WriteRune(c)
				i++
			}
		default:
			for i < n && !isSpace(runes[i]) {
				current.WriteRune(runes[i])
				i++
			}
		}
		args = append(args, current.String())
	}
	return args, nil
}

// CheckRedis refuses every command that isn't a reading one.
func CheckRedis(args []string) error {
	if len(args) == 0 {
		return fail("Write a command first.")
	}
	name := strings.ToUpper(args[0])
	if redisRead[name] {
		return nil
	}
	if subcommands, ok := redisReadSubcommands[name]; ok && len(args) > 1 && slices.Contains(subcommands, strings.ToUpper(args[1])) {
		return nil
	}
	return fail("Read only: %s is not run here. Reading commands such as GET, HGETALL, LRANGE, SMEMBERS, ZRANGE, "+
		"XRANGE, TYPE, TTL, SCAN and INFO are.", name)
}

// RedisQuote writes one argument for a redis-cli line read from stdin.
func RedisQuote(arg string) string {
	var out strings.Builder
	out.WriteByte('"')
	for _, c := range arg {
		switch {
		case c == '"' || c == '\\':
			out.WriteRune('\\')
			out.WriteRune(c)
		case c == '\n':
			out.WriteString(`\n`)
		case c == '\r':
			out.WriteString(`\r`)
		case c == '\t':
			out.WriteString(`\t`)
		case c < 32 || c == 127:
			fmt.Fprintf(&out, `\x%02x`, c)
		default:
			out.WriteRune(c)
		}
	}
	out.WriteByte('"')
	return out.String()
}

var (
	numbered = regexp.MustCompile(`^\s*\d+\)\s?`)
	firstOne = regexp.MustCompile(`^\s*1\) `)
)

// ParseNoRaw reads redis-cli --no-raw output of a flat answer: `1) "a"` lines, `(integer) 3`, `(nil)`, a quoted
// string.
func ParseNoRaw(text string) any {
	unquote := func(value string) any {
		value = strings.TrimSpace(value)
		switch {
		case value == "(nil)":
			return nil
		case strings.HasPrefix(value, "(integer) "):
			if n := toInt(&[]string{value[10:]}[0]); n != nil {
				return float64(*n)
			}
			return nil
		case len(value) >= 2 && strings.HasPrefix(value, `"`) && strings.HasSuffix(value, `"`):
			if value == `""` {
				return ""
			}
			parts, err := RedisSplit(value)
			if err != nil {
				return value
			}
			return strings.Join(parts, "")
		}
		return value
	}
	lines := []string{}
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 || (len(lines) == 1 && (lines[0] == "(empty array)" || lines[0] == "(empty list or set)")) {
		return []any{}
	}
	if firstOne.MatchString(lines[0]) {
		found := []any{}
		for _, line := range lines {
			found = append(found, unquote(numbered.ReplaceAllString(line, "")))
		}
		return found
	}
	return unquote(text)
}

// redisJSON reads redis-cli --json output; objects (RESP3 maps) keep their keys' order, as Python's json does.
// Text that is not JSON stays text.
func redisJSON(text string) any {
	decoder := json.NewDecoder(strings.NewReader(text))
	value, err := decodeOrdered(decoder)
	if err != nil {
		return text
	}
	if _, err := decoder.Token(); err != io.EOF {
		return text
	}
	return value
}

func decodeOrdered(decoder *json.Decoder) (any, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return token, nil
	}
	switch delim {
	case '{':
		pairs := orderedPairs{}
		for decoder.More() {
			key, err := decoder.Token()
			if err != nil {
				return nil, err
			}
			value, err := decodeOrdered(decoder)
			if err != nil {
				return nil, err
			}
			pairs = append(pairs, [2]any{key, value})
		}
		_, err = decoder.Token()
		return pairs, err
	case '[':
		list := []any{}
		for decoder.More() {
			value, err := decodeOrdered(decoder)
			if err != nil {
				return nil, err
			}
			list = append(list, value)
		}
		_, err = decoder.Token()
		return list, err
	}
	return nil, fmt.Errorf("unexpected %v", delim)
}

func (s *Source) usesRedisJSON() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.noRedisJSON
}

func (s *Source) noJSON() {
	s.mu.Lock()
	s.noRedisJSON = true
	s.mu.Unlock()
}

func redisNumber(database string) string {
	if n := toInt(&database); n != nil {
		return strconv.FormatInt(*n, 10)
	}
	return "0"
}

// In the container ------------------------------------------------------------------------------------------------

func redisExecArgv(s *Source) ([]string, string, []string) {
	extra := map[string]string{}
	if s.Password != "" {
		extra["REDISCLI_AUTH"] = s.Password
	}
	argv, dir := execPrefix(s, keys(extra), "redis-cli")
	return argv, dir, environment(extra)
}

// redisExec runs one redis-cli command in the container and gives its output.
func redisExec(s *Source, database string, args []string, jsonMode bool, maxRows int) (string, error) {
	argv, dir, env := redisExecArgv(s)
	useJSON := jsonMode && s.usesRedisJSON()
	mode := "--no-raw"
	if useJSON {
		mode = "--json"
	}
	argv = append(append(argv, "-n", redisNumber(database), mode), args...)
	found, err := streamCommand(argv, dir, env, ReadLines, maxRows, clientTimeout, nil)
	if err != nil {
		return "", err
	}
	output := strings.Join(lineTexts(found.rows), "\n")
	lower := strings.ToLower(found.stderr + cutRunes(output, 200))
	if useJSON && (strings.Contains(lower, "unrecognized option") || strings.Contains(lower, "bad number of args")) && strings.Contains(lower, "--json") {
		s.noJSON()
		return redisExec(s, database, args, jsonMode, maxRows)
	}
	if found.code != 0 {
		return "", fail("%s", explainError(orDefault(found.stderr, output), s, "redis-cli"))
	}
	if strings.HasPrefix(output, "error:") || strings.HasPrefix(output, "(error)") {
		message := output
		if strings.HasPrefix(output, "error:") {
			message = strings.Trim(strings.TrimSpace(strings.SplitN(output, ":", 2)[1]), `"`)
		}
		return "", fail("%s", message)
	}
	if strings.HasPrefix(output, "NOAUTH") || strings.HasPrefix(output, "WRONGPASS") || strings.HasPrefix(output, "ERR ") {
		return "", fail("%s", output)
	}
	if found.more {
		output += "\n…"
	}
	return output, nil
}

// Directly --------------------------------------------------------------------------------------------------------

func redisClient(s *Source, database string) *redis.Client {
	number, _ := strconv.Atoi(redisNumber(database))
	return redis.NewClient(&redis.Options{Addr: net.JoinHostPort(s.Host, strconv.Itoa(s.port())), Username: s.User,
		Password: s.Password, DB: number, Protocol: 2, DialTimeout: 8 * time.Second, ReadTimeout: clientTimeout,
		WriteTimeout: 8 * time.Second, MaxRetries: -1, DisableIdentity: true})
}

// plain turns a driver's answer into the values redis-cli --json gives: numbers as float64, lists, nil.
func plain(value any) any {
	switch v := value.(type) {
	case int64:
		return float64(v)
	case []any:
		found := make([]any, len(v))
		for i, item := range v {
			found[i] = plain(item)
		}
		return found
	case map[any]any:
		found := map[string]any{}
		for key, item := range v {
			found[fmt.Sprint(key)] = plain(item)
		}
		return found
	case redis.Error:
		return v
	}
	return value
}

func redisDirectError(err error, s *Source) error {
	var redisErr redis.Error
	if errors.As(err, &redisErr) {
		return fail("%s", strings.TrimSpace(redisErr.Error()))
	}
	var netErr net.Error
	if errors.As(err, &netErr) || strings.Contains(strings.ToLower(err.Error()), "connection refused") {
		return fail("Nothing answers at %s:%d.\n%s", s.Host, s.port(), err)
	}
	return fail("%s", err)
}

func redisDo(client *redis.Client, args []string) (any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), clientTimeout)
	defer cancel()
	list := make([]any, len(args))
	for i, arg := range args {
		list[i] = arg
	}
	value, err := client.Do(ctx, list...).Result()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return plain(value), nil
}

// Either way ------------------------------------------------------------------------------------------------------

// redisValueOf is one command's answer as values.
func redisValueOf(s *Source, database string, args []string) (any, error) {
	if s.Via == "host" {
		client := redisClient(s, database)
		defer client.Close()
		value, err := redisDo(client, args)
		if err != nil {
			return nil, redisDirectError(err, s)
		}
		return value, nil
	}
	output, err := redisExec(s, database, args, true, 100_000)
	if err != nil {
		return nil, err
	}
	if s.usesRedisJSON() {
		return redisJSON(output), nil
	}
	return ParseNoRaw(output), nil
}

// redisText is one command's answer as redis-cli prints it (INFO, CLIENT LIST…: text with lines).
func redisText(s *Source, database string, args []string) (string, error) {
	if s.Via == "host" {
		value, err := redisValueOf(s, database, args)
		if err != nil {
			return "", err
		}
		if text, ok := value.(string); ok {
			return strings.ReplaceAll(text, "\r\n", "\n"), nil
		}
		return pyDumps(value, true), nil
	}
	return redisExec(s, database, args, false, 100_000)
}

var keyspace = regexp.MustCompile(`(?m)^db(\d+):keys=(\d+)`)

func redisDatabases(s *Source) ([]string, error) {
	output, err := redisText(s, "0", []string{"INFO", "keyspace"})
	if err != nil {
		return nil, err
	}
	numbers := map[int]bool{}
	for _, match := range keyspace.FindAllStringSubmatch(output, -1) {
		n, _ := strconv.Atoi(match[1])
		numbers[n] = true
	}
	chosen, _ := strconv.Atoi(redisNumber(s.Database))
	numbers[chosen] = true
	sorted := []int{}
	for n := range numbers {
		sorted = append(sorted, n)
	}
	slices.Sort(sorted)
	names := []string{}
	for _, n := range sorted {
		names = append(names, strconv.Itoa(n))
	}
	return names, nil
}

func redisKeys(s *Source, database, pattern string, limit int) (map[string]any, error) {
	var found []string
	more := false
	if s.Via == "host" {
		client := redisClient(s, database)
		defer client.Close()
		ctx, cancel := context.WithTimeout(context.Background(), clientTimeout)
		defer cancel()
		cursor := uint64(0)
		for {
			batch, next, err := client.Scan(ctx, cursor, pattern, 1000).Result()
			if err != nil {
				return nil, redisDirectError(err, s)
			}
			found = append(found, batch...)
			if len(found) > limit {
				found, more = found[:limit], true
				break
			}
			if cursor = next; cursor == 0 {
				break
			}
		}
	} else {
		argv, dir, env := redisExecArgv(s)
		argv = append(argv, "-n", redisNumber(database), "--scan", "--pattern", pattern, "--count", "1000")
		lines, err := streamCommand(argv, dir, env, ReadLines, limit, clientTimeout, nil)
		if err != nil {
			return nil, err
		}
		if lines.code != 0 {
			return nil, fail("%s", explainError(lines.stderr, s, "redis-cli"))
		}
		found, more = lineTexts(lines.rows), lines.more
	}
	slices.Sort(found)
	found = slices.Compact(found)
	tables := []table{}
	for _, key := range found {
		tables = append(tables, table{Name: key, Kind: "key"})
	}
	return map[string]any{"tables": tables, "more": more}, nil
}

// redisBatch is several commands at once, answers in order; a refused command's answer is an error value. In the
// container they go to one redis-cli (one container start instead of one each), which needs --json.
func redisBatch(s *Source, database string, commands [][]string) ([]any, error) {
	answers := []any{}
	if s.Via == "host" {
		client := redisClient(s, database)
		defer client.Close()
		for _, args := range commands {
			value, err := redisDo(client, args)
			if err != nil {
				var redisErr redis.Error
				if !errors.As(err, &redisErr) {
					return nil, redisDirectError(err, s)
				}
				answers = append(answers, fail("%s", strings.TrimSpace(redisErr.Error())))
				continue
			}
			answers = append(answers, value)
		}
	} else if !s.usesRedisJSON() {
		for _, args := range commands {
			value, err := redisValueOf(s, database, args)
			if err != nil {
				var pageErr *Error
				if !errors.As(err, &pageErr) {
					return nil, err
				}
				answers = append(answers, err)
				continue
			}
			answers = append(answers, value)
		}
	} else {
		argv, dir, env := redisExecArgv(s)
		argv = append(argv, "-n", redisNumber(database), "--json")
		var input strings.Builder
		for _, args := range commands {
			quoted := make([]string, len(args))
			for i, arg := range args {
				quoted[i] = RedisQuote(arg)
			}
			input.WriteString(strings.Join(quoted, " ") + "\n")
		}
		found, err := streamCommand(argv, dir, env, ReadLines, 10_000, clientTimeout, []byte(input.String()))
		if err != nil {
			return nil, err
		}
		output := lineTexts(found.rows)
		lower := strings.ToLower(found.stderr + "\n" + strings.Join(output[:min(2, len(output))], "\n"))
		if strings.Contains(lower, "unrecognized option") && strings.Contains(lower, "--json") {
			s.noJSON()
			return redisBatch(s, database, commands)
		}
		if found.code != 0 {
			return nil, fail("%s", explainError(found.stderr, s, "redis-cli"))
		}
		for _, line := range output[:min(len(commands), len(output))] {
			if strings.HasPrefix(line, "error:") {
				answers = append(answers, fail("%s", strings.Trim(strings.TrimSpace(line[6:]), `"`)))
			} else {
				answers = append(answers, redisJSON(line))
			}
		}
	}
	if len(answers) > 0 {
		if err, ok := answers[0].(error); ok && (strings.Contains(err.Error(), "NOAUTH") || strings.Contains(err.Error(), "WRONGPASS")) {
			return nil, err
		}
	}
	for len(answers) < len(commands) {
		answers = append(answers, nil)
	}
	return answers, nil
}

var redisLength = map[string]string{"string": "STRLEN", "hash": "HLEN", "list": "LLEN", "set": "SCARD", "zset": "ZCARD", "stream": "XLEN"}

// anyInt reads a value as a whole number, the way Python's int(float(value)) does; nil when it is none.
func anyInt(value any) *int64 {
	switch v := value.(type) {
	case float64:
		n := int64(v)
		return &n
	case int64:
		return &v
	case string:
		return toInt(&v)
	}
	return nil
}

func unlessError(value any) any {
	if _, ok := value.(error); ok {
		return nil
	}
	return value
}

func redisKeyInfo(s *Source, database, key string) (map[string]any, error) {
	answers, err := redisBatch(s, database, [][]string{{"TYPE", key}, {"TTL", key}, {"MEMORY", "USAGE", key}, {"OBJECT", "ENCODING", key}})
	if err != nil {
		return nil, err
	}
	if err, ok := answers[0].(error); ok {
		return nil, err
	}
	kind := pyStrValue(answers[0])
	if kind == "none" {
		return nil, fail("The key %s is gone.", key)
	}
	info := map[string]any{"kind": answers[0], "ttl": unlessError(answers[1]), "memory": nil, "encoding": unlessError(answers[3]), "length": nil}
	if memory := anyInt(unlessError(answers[2])); memory != nil {
		info["memory"] = *memory
	}
	if command, ok := redisLength[kind]; ok {
		value, err := redisValueOf(s, database, []string{command, key})
		if err != nil {
			return nil, err
		}
		if length := anyInt(value); length != nil {
			info["length"] = *length
		}
	}
	return map[string]any{"redis": info, "columns": []any{}, "indexes": []any{}, "foreign_keys": []any{}, "referenced_by": []any{},
		"primary_key": []any{}, "kind": answers[0]}, nil
}

// pyStrValue writes a value the way Python's str() does.
func pyStrValue(value any) string {
	switch v := value.(type) {
	case nil:
		return "None"
	case string:
		return v
	case float64:
		if v == math.Trunc(v) && math.Abs(v) < 1e15 {
			return strconv.FormatInt(int64(v), 10)
		}
		return pyFloat(v)
	case bool:
		if v {
			return "True"
		}
		return "False"
	}
	return pyDumps(value, true)
}

// valueCell is a value for the page: text as it is, anything else as JSON.
func valueCell(value any) *string {
	switch v := value.(type) {
	case nil:
		return nil
	case string:
		return Cell(v)
	}
	return Cell(pyDumps(value, true))
}

func pairsOf(value any) [][2]any {
	pairs := [][2]any{}
	switch v := value.(type) {
	case orderedPairs:
		return v
	case map[string]any:
		names := make([]string, 0, len(v))
		for name := range v {
			names = append(names, name)
		}
		slices.Sort(names)
		for _, name := range names {
			pairs = append(pairs, [2]any{name, v[name]})
		}
	case []any:
		if len(v) > 0 {
			if _, nested := v[0].([]any); nested {
				for _, item := range v {
					if pair, ok := item.([]any); ok && len(pair) >= 2 {
						pairs = append(pairs, [2]any{pair[0], pair[1]})
					}
				}
				return pairs
			}
		}
		for i := 0; i+1 < len(v); i += 2 {
			pairs = append(pairs, [2]any{v[i], v[i+1]})
		}
	}
	return pairs
}

func redisValue(s *Source, database, key string, limit, offset int) (map[string]any, error) {
	started := time.Now()
	if limit == 0 {
		limit = 100
	}
	limit = max(1, min(limit, 1000))
	offset = max(0, offset)
	kindValue, err := redisValueOf(s, database, []string{"TYPE", key})
	if err != nil {
		return nil, err
	}
	kind := pyStrValue(kindValue)
	more := false
	var columns []string
	rows := [][]*string{}
	get := func(args ...string) (any, error) { return redisValueOf(s, database, args) }
	switch kind {
	case "string":
		value, err := get("GET", key)
		if err != nil {
			return nil, err
		}
		columns = []string{"value"}
		if text, ok := value.(string); ok {
			rows = [][]*string{{Cell(text)}}
		} else {
			rows = [][]*string{{Cell(pyDumps(value, true))}}
		}
	case "hash":
		value, err := get("HGETALL", key)
		if err != nil {
			return nil, err
		}
		pairs := pairsOf(value)
		columns = []string{"field", "value"}
		for _, pair := range pairs[min(offset, len(pairs)):min(offset+limit, len(pairs))] {
			rows = append(rows, []*string{valueCell(pair[0]), valueCell(pair[1])})
		}
		more = len(pairs) > offset+limit
	case "list":
		value, err := get("LRANGE", key, strconv.Itoa(offset), strconv.Itoa(offset+limit))
		if err != nil {
			return nil, err
		}
		items, _ := value.([]any)
		more = len(items) > limit
		columns = []string{"index", "value"}
		for i, item := range items[:min(limit, len(items))] {
			rows = append(rows, []*string{Cell(strconv.Itoa(offset + i)), valueCell(item)})
		}
	case "set":
		value, err := get("SMEMBERS", key)
		if err != nil {
			return nil, err
		}
		items, _ := value.([]any)
		items = append([]any{}, items...)
		slices.SortStableFunc(items, func(a, b any) int { return strings.Compare(pyStrValue(a), pyStrValue(b)) })
		columns = []string{"member"}
		for _, item := range items[min(offset, len(items)):min(offset+limit, len(items))] {
			rows = append(rows, []*string{valueCell(item)})
		}
		more = len(items) > offset+limit
	case "zset":
		value, err := get("ZRANGE", key, strconv.Itoa(offset), strconv.Itoa(offset+limit), "WITHSCORES")
		if err != nil {
			return nil, err
		}
		pairs := pairsOf(value)
		more = len(pairs) > limit
		columns = []string{"member", "score"}
		for _, pair := range pairs[:min(limit, len(pairs))] {
			rows = append(rows, []*string{valueCell(pair[0]), valueCell(pair[1])})
		}
	case "stream":
		if s.Via != "host" && !s.usesRedisJSON() {
			return nil, fail("Streams need redis-cli 7 or newer.")
		}
		value, err := get("XREVRANGE", key, "+", "-", "COUNT", strconv.Itoa(limit))
		if err != nil {
			return nil, err
		}
		columns = []string{"id", "fields"}
		entries, _ := value.([]any)
		for _, item := range entries {
			entry, _ := item.([]any)
			if len(entry) < 2 {
				continue
			}
			fields, _ := entry[1].([]any)
			rows = append(rows, []*string{valueCell(entry[0]), Cell(pyDumps(orderedPairs(pairsOf(fields)), false))})
		}
	case "none":
		return nil, fail("The key %s is gone.", key)
	default:
		columns = []string{"note"}
		rows = [][]*string{{Cell(fmt.Sprintf("A %s key: open it with a command in the Commands tab.", kind))}}
	}
	return answer(columns, rows, more, started).M(map[string]any{"offset": offset, "limit": limit, "order": []string{},
		"descending": false, "kind": kindValue}), nil
}

func redisCommands(s *Source, database, text string) (map[string]any, error) {
	lines := []string{}
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return nil, fail("Write a command first.")
	}
	if len(lines) > 20 {
		return nil, fail("At most 20 commands at once.")
	}
	commands := [][]string{}
	for _, line := range lines {
		args, err := RedisSplit(line)
		if err != nil {
			return nil, err
		}
		if err := CheckRedis(args); err != nil {
			return nil, err
		}
		commands = append(commands, args)
	}
	started := time.Now()
	results := []map[string]any{}
	for i, args := range commands {
		name := strings.ToUpper(args[0])
		jsonMode := !slices.Contains([]string{"INFO", "CLIENT", "MEMORY"}, name) || (len(args) > 1 && strings.ToUpper(args[1]) == "USAGE")
		var value any
		var err error
		if jsonMode && (s.Via == "host" || s.usesRedisJSON()) {
			value, err = redisValueOf(s, database, args)
		} else {
			value, err = redisText(s, database, args)
		}
		if err != nil {
			return nil, err
		}
		found := RedisTable(value)
		found["statement"] = lines[i]
		results = append(results, found)
	}
	return map[string]any{"results": results, "elapsed": since(started)}, nil
}

// RedisTable shows a Redis answer as a small table.
func RedisTable(value any) map[string]any {
	switch v := value.(type) {
	case map[string]any, orderedPairs:
		rows := [][]*string{}
		for _, pair := range pairsOf(v) {
			rows = append(rows, []*string{valueCell(pair[0]), valueCell(pair[1])})
		}
		return map[string]any{"columns": []string{"field", "value"}, "rows": rows, "more": false}
	case []any:
		allLists := len(v) > 0
		width := 0
		for _, item := range v {
			list, ok := item.([]any)
			if !ok {
				allLists = false
				break
			}
			width = max(width, len(list))
		}
		rows := [][]*string{}
		if allLists {
			columns := []string{}
			for i := range width {
				columns = append(columns, fmt.Sprintf("#%d", i+1))
			}
			for _, item := range v {
				list := item.([]any)
				row := make([]*string, width)
				for i, x := range list {
					row[i] = valueCell(x)
				}
				rows = append(rows, row)
			}
			return map[string]any{"columns": columns, "rows": rows, "more": false}
		}
		for _, item := range v {
			rows = append(rows, []*string{valueCell(item)})
		}
		return map[string]any{"columns": []string{"value"}, "rows": rows, "more": false}
	case string:
		if strings.Contains(v, "\n") {
			rows := [][]*string{}
			for _, line := range splitLines(v) {
				rows = append(rows, []*string{Cell(line)})
			}
			return map[string]any{"columns": []string{"line"}, "rows": rows, "more": false}
		}
	}
	return map[string]any{"columns": []string{"value"}, "rows": [][]*string{{valueCell(value)}}, "more": false}
}

// splitLines splits like Python's str.splitlines().
func splitLines(text string) []string {
	lines := []string{}
	start := 0
	runes := []rune(text)
	for i := 0; i < len(runes); i++ {
		switch runes[i] {
		case '\r':
			lines = append(lines, string(runes[start:i]))
			if i+1 < len(runes) && runes[i+1] == '\n' {
				i++
			}
			start = i + 1
		case '\n', '\v', '\f', 0x1c, 0x1d, 0x1e, 0x85, 0x2028, 0x2029:
			lines = append(lines, string(runes[start:i]))
			start = i + 1
		}
	}
	if start < len(runes) {
		lines = append(lines, string(runes[start:]))
	}
	return lines
}

// orderedPairs is an object whose keys keep their order (Python's dict).
type orderedPairs [][2]any

// pyDumps writes JSON the way Python's json.dumps does: ", " and ": " between items, \uXXXX for every character
// outside ASCII when ascii is set.
func pyDumps(value any, ascii bool) string {
	var out strings.Builder
	var write func(any)
	writeString := func(text string) {
		out.WriteByte('"')
		for _, r := range text {
			switch {
			case r == '"':
				out.WriteString(`\"`)
			case r == '\\':
				out.WriteString(`\\`)
			case r == '\n':
				out.WriteString(`\n`)
			case r == '\r':
				out.WriteString(`\r`)
			case r == '\t':
				out.WriteString(`\t`)
			case r == '\b':
				out.WriteString(`\b`)
			case r == '\f':
				out.WriteString(`\f`)
			case r < 0x20 || (ascii && r > 0x7e):
				if r > 0xffff {
					high, low := utf16.EncodeRune(r)
					fmt.Fprintf(&out, `\u%04x\u%04x`, high, low)
				} else {
					fmt.Fprintf(&out, `\u%04x`, r)
				}
			default:
				out.WriteRune(r)
			}
		}
		out.WriteByte('"')
	}
	write = func(value any) {
		switch v := value.(type) {
		case nil:
			out.WriteString("null")
		case bool:
			if v {
				out.WriteString("true")
			} else {
				out.WriteString("false")
			}
		case string:
			writeString(v)
		case float64:
			if v == math.Trunc(v) && math.Abs(v) < 1e15 {
				out.WriteString(strconv.FormatInt(int64(v), 10))
			} else {
				out.WriteString(pyFloat(v))
			}
		case int64:
			out.WriteString(strconv.FormatInt(v, 10))
		case []any:
			out.WriteByte('[')
			for i, item := range v {
				if i > 0 {
					out.WriteString(", ")
				}
				write(item)
			}
			out.WriteByte(']')
		case map[string]any:
			write(orderedPairs(pairsOf(v)))
		case orderedPairs:
			out.WriteByte('{')
			for i, pair := range v {
				if i > 0 {
					out.WriteString(", ")
				}
				writeString(pyStrValue(pair[0]))
				out.WriteString(": ")
				write(pair[1])
			}
			out.WriteByte('}')
		case error:
			writeString(v.Error())
		default:
			writeString(fmt.Sprint(v))
		}
	}
	write(value)
	return out.String()
}
