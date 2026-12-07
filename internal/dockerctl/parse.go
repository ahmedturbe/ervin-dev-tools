package dockerctl

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Reading what Docker and Podman print. Docker prints one JSON object per line for `--format '{{json .}}'`; Podman
// prints one JSON array for `--format json`, with other key spellings (Id / ID, name / Name), lists where Docker
// prints "a,b" and numbers where Docker prints "1.2GB". Both are read here, so the page sees one shape.

// JSONRows reads Docker's JSON lines, Podman's JSON array or a single object (system df -v): always a list.
func JSONRows(text string) []map[string]any {
	text = strings.TrimSpace(text)
	rows := []map[string]any{}
	if text == "" {
		return rows
	}
	if strings.HasPrefix(text, "[") {
		var data []any
		if json.Unmarshal([]byte(text), &data) == nil {
			return objects(data)
		}
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var value any
		if json.Unmarshal([]byte(line), &value) != nil {
			continue
		}
		switch v := value.(type) {
		case map[string]any:
			rows = append(rows, v)
		case []any:
			rows = append(rows, objects(v)...)
		}
	}
	return rows
}

func objects(items []any) []map[string]any {
	rows := []map[string]any{}
	for _, item := range items {
		if row, ok := item.(map[string]any); ok {
			rows = append(rows, row)
		}
	}
	return rows
}

// field is the first of names the row has, in any letter case (Docker's ID is Podman's Id, Name is name); nil
// when it has none of them.
func field(row map[string]any, names ...string) any {
	for _, name := range names {
		if value := row[name]; value != nil {
			return value
		}
	}
	for _, name := range names {
		for key, value := range row {
			if value != nil && strings.EqualFold(key, name) {
				return value
			}
		}
	}
	return nil
}

// pyStr writes a JSON value the way Python's str() does.
func pyStr(value any) string {
	switch v := value.(type) {
	case nil:
		return "None"
	case string:
		return v
	case bool:
		if v {
			return "True"
		}
		return "False"
	case float64:
		if v == math.Trunc(v) && math.Abs(v) < 1e15 {
			return strconv.FormatInt(int64(v), 10)
		}
		return strconv.FormatFloat(v, 'g', -1, 64)
	default:
		return fmt.Sprint(v)
	}
}

// text is a value as text, "" for nil, false, 0 and "" (Python's `str(value or "")`).
func text(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case bool:
		if !v {
			return ""
		}
	case float64:
		if v == 0 {
			return ""
		}
	}
	return pyStr(value)
}

// asList reads Docker's "a,b" or Podman's ["a", "b"].
func asList(value any) []string {
	found := []string{}
	switch v := value.(type) {
	case nil:
	case map[string]any:
		for key := range v {
			found = append(found, key)
		}
		slices.Sort(found)
	case []any:
		for _, item := range v {
			if item != nil && item != "" {
				found = append(found, pyStr(item))
			}
		}
	default:
		for _, part := range strings.Split(pyStr(v), ",") {
			if part = strings.TrimSpace(part); part != "" {
				found = append(found, part)
			}
		}
	}
	return found
}

// Labels reads Docker's "a=1,b=2" (a value may hold a comma: the piece without "=" belongs to it) or Podman's
// object.
func Labels(value any) map[string]string {
	found := map[string]string{}
	if object, ok := value.(map[string]any); ok {
		for key, item := range object {
			if item == nil {
				found[key] = ""
			} else {
				found[key] = pyStr(item)
			}
		}
		return found
	}
	last, have := "", false
	for _, part := range strings.Split(text(value), ",") {
		if key, item, ok := strings.Cut(part, "="); ok {
			last, have = strings.TrimSpace(key), true
			found[last] = item
		} else if have && part != "" {
			found[last] += "," + part
		}
	}
	return found
}

func normID(value any) string {
	id := strings.TrimSpace(text(value))
	if rest, ok := strings.CutPrefix(id, "sha256:"); ok {
		return rest
	}
	return id
}

var units = map[string]float64{"b": 1, "kb": 1e3, "mb": 1e6, "gb": 1e9, "tb": 1e12, "pb": 1e15,
	"kib": 1 << 10, "mib": 1 << 20, "gib": 1 << 30, "tib": 1 << 40}

var sizePattern = regexp.MustCompile(`^\s*(\d+(?:\.\d+)?)\s*([A-Za-z]*)`)

// ParseSize is bytes from Podman's number or Docker's "1.19GB" / "25.9kB" / "4.1kB (virtual 49.2kB)"; nil for
// "N/A".
func ParseSize(value any) *int64 {
	switch v := value.(type) {
	case float64:
		size := int64(v)
		return &size
	case string:
		match := sizePattern.FindStringSubmatch(v)
		if match == nil {
			return nil
		}
		unit := strings.ToLower(match[2])
		if unit == "" {
			unit = "b"
		}
		factor, ok := units[unit]
		if !ok {
			return nil
		}
		number, _ := strconv.ParseFloat(match[1], 64)
		size := int64(number * factor)
		return &size
	}
	return nil
}

// HumanSize writes bytes the way Docker does (1000 based, three digits): 1.19GB, 939MB, 25.9kB.
func HumanSize(size *int64) string {
	if size == nil {
		return ""
	}
	value, names, index := float64(*size), []string{"B", "kB", "MB", "GB", "TB", "PB"}, 0
	for value >= 999.5 && index < len(names)-1 {
		value /= 1000
		index++
	}
	return strconv.FormatFloat(value, 'g', 3, 64) + names[index]
}

// SizeText is what to show for a size: Docker's own text when it gave one, else the bytes written like Docker does.
func SizeText(value any) string {
	if v, ok := value.(string); ok {
		trimmed := strings.TrimSpace(v)
		if trimmed != "" && strings.ToUpper(trimmed) != "N/A" {
			// Docker prints -1B for a volume it could not measure (one being made or removed).
			if strings.HasPrefix(trimmed, "-") {
				return ""
			}
			before, _, _ := strings.Cut(v, "(")
			return strings.TrimSpace(before)
		}
	}
	return HumanSize(ParseSize(value))
}

var stampPattern = regexp.MustCompile(`(\d{4}-\d\d-\d\d)[T ](\d\d:\d\d:\d\d)(?:\.\d+)?\s*(Z|[+-]\d\d:?\d\d)?`)

// ParseTime is seconds since 1970 from "2026-11-28 21:04:21 +0100 CET", "2026-11-28T20:04:21.61Z" or Podman's
// number; nil when there is none.
func ParseTime(value any) *float64 {
	switch v := value.(type) {
	case float64:
		if v > 0 {
			return &v
		}
		return nil
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed != "" && strings.Trim(trimmed, "0123456789") == "" {
			number, _ := strconv.ParseFloat(trimmed, 64)
			if number == 0 {
				return nil
			}
			return &number
		}
		match := stampPattern.FindStringSubmatch(trimmed)
		if match == nil {
			return nil
		}
		zone := strings.ReplaceAll(match[3], ":", "")
		if zone == "" || zone == "Z" {
			zone = "+0000"
		}
		at, err := time.Parse("2006-01-02 15:04:05 -0700", match[1]+" "+match[2]+" "+zone)
		if err != nil {
			return nil
		}
		seconds := float64(at.Unix())
		return &seconds
	}
	return nil
}

func firstTime(row map[string]any, names ...string) *float64 {
	for _, name := range names {
		if found := ParseTime(field(row, name)); found != nil {
			return found
		}
	}
	return nil
}

// Port is one port of a container.
type Port struct {
	HostIP    string `json:"host_ip"`
	Published *int   `json:"published"`
	Target    int    `json:"target"`
	Protocol  string `json:"protocol"`
}

var portPattern = regexp.MustCompile(`^(?:(\[[^\]]*\]|[^\[\]]*?):(\d+)(?:-\d+)?->)?(\d+)(?:-\d+)?/([a-z]+)$`)

// whole is a JSON value as a whole number, the way Python's int() reads it.
func whole(value any) (int, bool) {
	switch v := value.(type) {
	case float64:
		return int(v), true
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(v))
		return n, err == nil
	case bool:
		if v {
			return 1, true
		}
		return 0, true
	}
	return 0, false
}

// ParsePorts reads Docker's "0.0.0.0:8080->80/tcp, [::]:8080->80/tcp, 5432/tcp" or Podman's list of objects. The
// same port on IPv4 and IPv6 shows once.
func ParsePorts(value any) []Port {
	found := []Port{}
	seen := map[string]bool{}
	add := func(ip string, host, target any, protocol string) {
		var published *int
		if host != nil && host != "" && host != "0" && host != float64(0) {
			n, ok := whole(host)
			if !ok {
				return
			}
			published = &n
		}
		port, ok := whole(target)
		if !ok {
			return
		}
		key := fmt.Sprintf("none|%d|%s", port, protocol)
		if published != nil {
			key = fmt.Sprintf("%d|%d|%s", *published, port, protocol)
		}
		if !seen[key] {
			seen[key] = true
			found = append(found, Port{strings.Trim(ip, "[]"), published, port, protocol})
		}
	}
	if list, ok := value.([]any); ok {
		for _, item := range list {
			if port, ok := item.(map[string]any); ok {
				protocol := field(port, "protocol", "Type")
				if protocol == nil {
					protocol = "tcp"
				}
				add(text(field(port, "host_ip", "IP")), field(port, "host_port", "PublicPort", "HostPort"),
					field(port, "container_port", "PrivatePort", "ContainerPort"), strings.ToLower(pyStr(protocol)))
			}
		}
	} else {
		for _, part := range strings.Split(text(value), ",") {
			if match := portPattern.FindStringSubmatch(strings.TrimSpace(part)); match != nil {
				var host any
				if match[2] != "" {
					host = match[2]
				}
				add(match[1], host, match[3], match[4])
			}
		}
	}
	slices.SortStableFunc(found, func(a, b Port) int {
		if (a.Published == nil) != (b.Published == nil) {
			if a.Published == nil {
				return 1
			}
			return -1
		}
		if a.Published != nil && *a.Published != *b.Published {
			return *a.Published - *b.Published
		}
		return a.Target - b.Target
	})
	return found
}

// Secrets ---------------------------------------------------------------------------------------------------------

var (
	assignment     = regexp.MustCompile(`(?s)^([A-Za-z_][A-Za-z0-9_.-]*)=(.*)$`)
	urlCredentials = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://[^:/@\s]*):([^@/\s]+)@`)
)

func secretName(name string) bool {
	upper := strings.ToUpper(name)
	for _, word := range secretWords {
		if strings.Contains(upper, word) {
			return true
		}
	}
	return false
}

func maskText(value string) string {
	if match := assignment.FindStringSubmatch(value); match != nil && secretName(match[1]) && match[2] != "" {
		return match[1] + "=" + Hidden
	}
	if strings.HasPrefix(value, "-") {
		if flag, rest, ok := strings.Cut(value, "="); ok && secretName(flag) && rest != "" {
			return flag + "=" + Hidden
		}
	}
	return urlCredentials.ReplaceAllString(value, "${1}:"+Hidden+"@")
}

// Mask is a copy of inspect's JSON without secret values: NAME=value items (the environment, Podman's
// CreateCommand) and object entries whose name contains PASS, SECRET, TOKEN, KEY or PWD, the value after a flag such
// as --requirepass, and the password in a URL (postgres://user:password@host).
func Mask(value any) any {
	switch v := value.(type) {
	case map[string]any:
		masked := make(map[string]any, len(v))
		for key, item := range v {
			if s, ok := item.(string); ok && s != "" && secretName(key) {
				masked[key] = Hidden
			} else {
				masked[key] = Mask(item)
			}
		}
		return masked
	case []any:
		masked := make([]any, 0, len(v))
		hideNext := false
		for _, item := range v {
			s, isText := item.(string)
			if hideNext && isText && !strings.HasPrefix(s, "-") {
				masked = append(masked, Hidden)
				hideNext = false
				continue
			}
			hideNext = isText && strings.HasPrefix(s, "-") && !strings.Contains(s, "=") && secretName(s)
			masked = append(masked, Mask(item))
		}
		return masked
	case string:
		return maskText(v)
	}
	return value
}

// Paths -----------------------------------------------------------------------------------------------------------

var (
	wslShare     = regexp.MustCompile(`(?i)^//(?:wsl\$|wsl\.localhost)/[^/]+(/.*)?$`)
	windowsDrive = regexp.MustCompile(`^([A-Za-z]):(/.*)?$`)
)

// WSLPath is a Windows path as Linux inside WSL sees it: C:\Users\x → /mnt/c/Users/x, \\wsl$\Ubuntu\home\x → /home/x.
func WSLPath(path string) string {
	slashed := strings.ReplaceAll(path, `\`, "/")
	if match := wslShare.FindStringSubmatch(slashed); match != nil {
		if match[1] == "" {
			return "/"
		}
		return match[1]
	}
	if match := windowsDrive.FindStringSubmatch(slashed); match != nil {
		rest := match[2]
		if rest == "" {
			rest = "/"
		}
		rest = strings.TrimRight(rest, "/")
		return "/mnt/" + strings.ToLower(match[1]) + rest
	}
	return slashed
}
