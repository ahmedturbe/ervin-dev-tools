package routes

import (
	"encoding/csv"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ahmedturbe/ervin-dev-tools/internal/api"
	"github.com/ahmedturbe/ervin-dev-tools/internal/compose"
	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
)

// Ports: what listens on this computer and who it is (a container, Metro, a dev server…), for the "port 8081 is
// already in use" moments. Read only: the panel never kills a process it didn't start.

var wellKnown = map[int]string{80: "HTTP", 443: "HTTPS", 3000: "dev server", 5173: "Vite", 8081: "Metro", 8000: "API",
	8025: "Mailpit", 8080: "HTTP / WebSocket", 5432: "Postgres", 3306: "MySQL", 6379: "Redis", 27017: "MongoDB",
	1025: "SMTP (Mailpit)", 9000: "PHP-FPM / MinIO", 4200: "Angular", 19000: "Expo", 5037: "adb server",
	5554: "Android emulator", 5555: "adb (emulator / Wi-Fi)"}

// Listener is one listening socket.
type Listener struct {
	Port    int
	Address string
	Process string
	Pid     *int
}

// lines splits command output into lines, without a trailing empty one.
func lines(text string) []string {
	text = strings.TrimRight(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func portOf(local string) (string, int, bool) {
	cut := strings.LastIndex(local, ":")
	if cut < 0 {
		return "", 0, false
	}
	digits := local[cut+1:]
	port, err := strconv.Atoi(digits)
	if err != nil || digits == "" || strings.Trim(digits, "0123456789") != "" {
		return "", 0, false
	}
	return strings.Trim(local[:cut], "[]"), port, true
}

var ssProcess = regexp.MustCompile(`users:\(\("([^"]+)",pid=(\d+)`)

// ParseSS reads `ss -ltnpH`: State Recv-Q Send-Q Local:Port Peer:Port Process.
func ParseSS(text string) []Listener {
	found := []Listener{}
	for _, line := range lines(text) {
		parts := strings.Fields(line)
		if len(parts) < 5 {
			continue
		}
		address, port, ok := portOf(parts[3])
		if !ok {
			continue
		}
		row := Listener{Port: port, Address: address}
		if match := ssProcess.FindStringSubmatch(line); match != nil {
			pid, _ := strconv.Atoi(match[2])
			row.Process, row.Pid = match[1], &pid
		}
		found = append(found, row)
	}
	return found
}

// ParseLsof reads `lsof -nP -iTCP -sTCP:LISTEN -Fpcn`: p<pid>, c<command>, n<address:port> lines.
func ParseLsof(text string) []Listener {
	found := []Listener{}
	var pid *int
	command := ""
	for _, line := range lines(text) {
		switch {
		case strings.HasPrefix(line, "p"):
			pid = nil
			if n, err := strconv.Atoi(line[1:]); err == nil && n >= 0 {
				pid = &n
			}
		case strings.HasPrefix(line, "c"):
			command = line[1:]
		case strings.HasPrefix(line, "n"):
			if address, port, ok := portOf(line[1:]); ok {
				found = append(found, Listener{port, address, command, pid})
			}
		}
	}
	return found
}

// ParseNetstat reads the LISTENING lines of Windows `netstat -ano -p TCP` (and TCPv6).
func ParseNetstat(text string, names map[int]string) []Listener {
	found := []Listener{}
	for _, line := range lines(text) {
		parts := strings.Fields(line)
		if len(parts) < 5 || !strings.HasPrefix(strings.ToUpper(parts[0]), "TCP") || strings.ToUpper(parts[3]) != "LISTENING" {
			continue
		}
		address, port, ok := portOf(parts[1])
		pid, err := strconv.Atoi(parts[4])
		if ok && err == nil && pid >= 0 {
			found = append(found, Listener{port, address, names[pid], &pid})
		}
	}
	return found
}

var publishedPorts = regexp.MustCompile(`:(\d+)(?:-(\d+))?->`)

// containerPorts maps a published port to its container's name, from `docker ps`.
func containerPorts() map[int]string {
	mapping := map[int]string{}
	if !compose.GetEngine(false).OK {
		return mapping
	}
	result := plat.Run(8*time.Second, append(compose.CLI(), "ps", "--format", "{{.Names}}\t{{.Ports}}")...)
	for _, line := range lines(result.Out) {
		name, ports, _ := strings.Cut(line, "\t")
		for _, match := range publishedPorts.FindAllStringSubmatch(ports, -1) {
			first, _ := strconv.Atoi(match[1])
			last := first
			if match[2] != "" {
				last, _ = strconv.Atoi(match[2])
			}
			for port := first; port <= min(last, first+50); port++ {
				mapping[port] = name
			}
		}
	}
	return mapping
}

func windowsListeners() []Listener {
	names := map[int]string{}
	reader := csv.NewReader(strings.NewReader(plat.Run(10*time.Second, "tasklist", "/FO", "CSV", "/NH").Out))
	reader.FieldsPerRecord = -1
	if rows, err := reader.ReadAll(); err == nil {
		for _, row := range rows {
			if len(row) >= 2 {
				if pid, err := strconv.Atoi(row[1]); err == nil {
					names[pid] = row[0]
				}
			}
		}
	}
	rows := ParseNetstat(plat.Run(10*time.Second, "netstat", "-ano", "-p", "TCP").Out, names)
	return append(rows, ParseNetstat(plat.Run(10*time.Second, "netstat", "-ano", "-p", "TCPv6").Out, names)...)
}

func pidValue(pid *int) any {
	if pid == nil {
		return nil
	}
	return *pid
}

func listening() []api.M {
	var rows []Listener
	switch {
	case plat.Linux:
		rows = ParseSS(plat.Run(6*time.Second, "ss", "-ltnpH").Out)
	case plat.Mac:
		rows = ParseLsof(plat.Run(10*time.Second, "lsof", "-nP", "-iTCP", "-sTCP:LISTEN", "-Fpcn").Out)
	case plat.Windows:
		rows = windowsListeners()
	}
	containers := containerPorts()
	merged := map[int]api.M{}
	for _, row := range rows {
		entry, ok := merged[row.Port]
		if !ok {
			entry = api.M{"port": row.Port, "addresses": []string{}, "process": row.Process, "pid": pidValue(row.Pid)}
			merged[row.Port] = entry
		}
		if addresses := entry["addresses"].([]string); !slices.Contains(addresses, row.Address) {
			entry["addresses"] = append(addresses, row.Address)
		}
		if entry["process"] == "" && row.Process != "" {
			entry["process"], entry["pid"] = row.Process, pidValue(row.Pid)
		}
	}
	found := []api.M{}
	for port, entry := range merged {
		entry["container"] = containers[port]
		entry["known"] = wellKnown[port]
		localOnly := true
		for _, address := range entry["addresses"].([]string) {
			if address != "127.0.0.1" && address != "::1" && address != "localhost" {
				localOnly = false
			}
		}
		entry["local_only"] = localOnly
		found = append(found, entry)
	}
	slices.SortFunc(found, func(a, b api.M) int { return a["port"].(int) - b["port"].(int) })
	return found
}

func init() {
	api.Route("GET", "/api/ports", func(r *api.Request) (any, error) {
		return api.M{"ports": listening(), "system": plat.System}, nil
	})
}
