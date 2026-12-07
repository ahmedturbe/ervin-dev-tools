package db

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ahmedturbe/ervin-dev-tools/internal/compose"
	"github.com/ahmedturbe/ervin-dev-tools/internal/jobs"
	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
)

// Running a database client inside a Compose service's container and reading its answer while it arrives.

const null = `\N` // psql prints this for NULL; a real "\N" string in data is too rare to matter

const xsiNamespace = "http://www.w3.org/2001/XMLSchema-instance"

// reader parses a client's output, at most maxRows rows; more says there were more.
type reader func(r io.Reader, maxRows int) (columns []string, rows [][]*string, more bool, err error)

// ReadCSV reads psql's --csv output.
func ReadCSV(r io.Reader, maxRows int) ([]string, [][]*string, bool, error) {
	parser := csv.NewReader(r)
	parser.FieldsPerRecord = -1
	parser.LazyQuotes = true
	header, err := parser.Read()
	if err == io.EOF {
		return []string{}, [][]*string{}, false, nil
	}
	if err != nil {
		return nil, nil, false, err
	}
	for i := range header {
		header[i] = strings.ToValidUTF8(header[i], "�")
	}
	rows := [][]*string{}
	for {
		record, err := parser.Read()
		if err == io.EOF {
			return header, rows, false, nil
		}
		if err != nil {
			return nil, nil, false, err
		}
		if len(rows) >= maxRows {
			return header, rows, true, nil
		}
		row := make([]*string, len(record))
		for i, value := range record {
			if value != null {
				row[i] = textCell(value)
			}
		}
		rows = append(rows, row)
	}
}

// xmlSafe passes MySQL's --xml output on with broken UTF-8 replaced and the control characters XML can't hold
// dropped: the client passes them through as they are, which no XML parser accepts.
type xmlSafe struct {
	source  io.Reader
	pending []byte
	out     []byte
	done    bool
}

func (x *xmlSafe) Read(p []byte) (int, error) {
	for len(x.out) == 0 {
		if x.done {
			return 0, io.EOF
		}
		buffer := make([]byte, 65536)
		n, err := x.source.Read(buffer)
		data := append(x.pending, buffer[:n]...)
		x.pending = nil
		if err != nil {
			x.done = true
		} else {
			cut := jobs.CompleteUTF8(data)
			x.pending = append([]byte{}, data[cut:]...)
			data = data[:cut]
		}
		var clean bytes.Buffer
		for len(data) > 0 {
			r, size := utf8.DecodeRune(data)
			data = data[size:]
			if r < 32 && r != '\t' && r != '\n' && r != '\r' {
				continue
			}
			clean.WriteRune(r) // a broken byte comes back as U+FFFD
		}
		x.out = clean.Bytes()
	}
	n := copy(p, x.out)
	x.out = x.out[n:]
	return n, nil
}

// ReadXML reads mysql's --xml output: <row><field name="…" xsi:nil="true"/>…</row>.
func ReadXML(r io.Reader, maxRows int) ([]string, [][]*string, bool, error) {
	decoder := xml.NewDecoder(&xmlSafe{source: r})
	columns, rows := []string{}, [][]*string{}
	var row []*string
	var names []string
	var text strings.Builder
	inRow, inField, isNull := false, false, false
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			return columns, rows, false, nil
		}
		if err != nil {
			return nil, nil, false, err
		}
		switch t := token.(type) {
		case xml.StartElement:
			switch {
			case t.Name.Local == "row":
				inRow, row, names = true, []*string{}, []string{}
			case t.Name.Local == "field" && inRow:
				inField, isNull = true, false
				text.Reset()
				name := ""
				for _, attr := range t.Attr {
					switch {
					case attr.Name.Local == "name" && attr.Name.Space == "":
						name = attr.Value
					case attr.Name.Local == "nil" && (attr.Name.Space == xsiNamespace || attr.Name.Space == "xsi"):
						isNull = attr.Value == "true"
					}
				}
				names = append(names, name)
			}
		case xml.CharData:
			if inField {
				text.Write(t)
			}
		case xml.EndElement:
			switch {
			case t.Name.Local == "field" && inField:
				inField = false
				if isNull {
					row = append(row, nil)
				} else {
					row = append(row, textCell(text.String()))
				}
			case t.Name.Local == "row" && inRow:
				inRow = false
				if len(columns) == 0 {
					columns = names
				}
				if len(rows) >= maxRows {
					return columns, rows, true, nil
				}
				rows = append(rows, row)
			}
		}
	}
}

// ReadLines reads the output line by line.
func ReadLines(r io.Reader, maxRows int) ([]string, [][]*string, bool, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 64*1024*1024)
	rows := [][]*string{}
	for scanner.Scan() {
		if len(rows) >= maxRows {
			return []string{"line"}, rows, true, nil
		}
		line := strings.ToValidUTF8(strings.TrimRight(scanner.Text(), "\r"), "�")
		rows = append(rows, []*string{&line})
	}
	return []string{"line"}, rows, false, scanner.Err()
}

func lineTexts(rows [][]*string) []string {
	found := make([]string, len(rows))
	for i, row := range rows {
		if len(row) > 0 && row[0] != nil {
			found[i] = *row[0]
		}
	}
	return found
}

type streamed struct {
	columns []string
	rows    [][]*string
	more    bool
	stderr  string
	code    int
}

// limitedBuffer keeps the first bytes written to it (a client's error output).
type limitedBuffer struct {
	mu   sync.Mutex
	data []byte
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if room := 1<<20 - len(b.data); room > 0 {
		b.data = append(b.data, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.ToValidUTF8(string(b.data), "�")
}

// startCommand starts a client; the tests replace it.
var startCommand = func(cmd *exec.Cmd) error { return cmd.Start() }

// streamCommand runs a client and parses its answer while it arrives. It stops the client once maxRows rows are
// read or the time is up.
func streamCommand(argv []string, dir string, env []string, read reader, maxRows int, timeout time.Duration, input []byte) (streamed, error) {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir, cmd.Env = dir, env
	plat.HideWindow(cmd)
	var stderr limitedBuffer
	cmd.Stderr = &stderr
	if input != nil {
		cmd.Stdin = bytes.NewReader(input)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return streamed{}, fail("Could not start %s: %s", filepath.Base(argv[0]), err)
	}
	if err := startCommand(cmd); err != nil {
		return streamed{}, fail("Could not start %s: %s", filepath.Base(argv[0]), err)
	}
	var timedOut bool
	var lock sync.Mutex
	timer := time.AfterFunc(timeout, func() {
		lock.Lock()
		timedOut = true
		lock.Unlock()
		_ = cmd.Process.Kill()
	})
	columns, rows, more, problem := read(stdout, maxRows)
	if more || problem != nil {
		_ = cmd.Process.Kill()
	}
	// The rest of the output, if any, is not needed; the client must not block on a full pipe.
	_, _ = io.Copy(io.Discard, stdout)
	waitErr := cmd.Wait()
	timer.Stop()
	code := 0
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		code = exitErr.ExitCode()
	} else if waitErr != nil {
		code = 1
	}
	lock.Lock()
	late := timedOut
	lock.Unlock()
	if late && !more {
		return streamed{}, fail("No answer within %d s.", int(timeout.Seconds()))
	}
	if more {
		return streamed{columns, rows, true, stderr.String(), 0}, nil
	}
	if problem != nil {
		if code != 0 {
			return streamed{[]string{}, [][]*string{}, false, stderr.String(), code}, nil
		}
		return streamed{}, fail("Could not read the answer: %s", problem)
	}
	return streamed{columns, rows, false, stderr.String(), code}, nil
}

var psqlPrefix = regexp.MustCompile(`(?m)^psql:(<stdin>|):?\d*:?\s*`)

// explainError turns a client's error output into words for the page.
func explainError(stderr string, s *Source, program string) string {
	kept := []string{}
	for _, line := range strings.Split(strings.TrimSpace(stderr), "\n") {
		if !strings.Contains(line, "Using a password on the command line") && !strings.Contains(line, "[Warning]") {
			kept = append(kept, line)
		}
	}
	text := strings.TrimSpace(strings.Join(kept, "\n"))
	lower := strings.ToLower(text)
	if s.Via == "compose" {
		if strings.Contains(lower, "is not running") || strings.Contains(lower, "no container found") || strings.Contains(lower, "no such service") {
			return fmt.Sprintf("The %s container is not running: start it on the Containers page.", s.Service)
		}
		if strings.Contains(lower, "cannot connect to the docker daemon") || strings.Contains(lower, "docker daemon") ||
			strings.Contains(lower, "error during connect") {
			return "The container engine is not running (see Setup)."
		}
		if strings.Contains(lower, "executable file not found") || (strings.Contains(lower, "no such file or directory") && strings.Contains(lower, program)) {
			return fmt.Sprintf("%s is not in the %s container.", program, s.Service)
		}
	}
	if timeoutText(lower) {
		return fmt.Sprintf("The query ran longer than %d s and was stopped.", statementTimeout)
	}
	if strings.Contains(lower, "read-only transaction") || strings.Contains(lower, "read only transaction") {
		return "Read only: the panel never changes data.\n" + text
	}
	text = psqlPrefix.ReplaceAllString(text, "")
	if text == "" {
		return program + " failed without saying why."
	}
	return cutRunes(text, 2000)
}

func timeoutText(lower string) bool {
	return strings.Contains(lower, "statement timeout") || strings.Contains(lower, "maximum statement execution time exceeded") ||
		strings.Contains(lower, "max_statement_time")
}

// environment is this process's environment with the client's variables; `wsl docker …` on Windows passes them on
// only when WSLENV names them.
func environment(extra map[string]string) []string {
	env := os.Environ()
	names := []string{}
	for key, value := range extra {
		env = append(env, key+"="+value)
		names = append(names, key+"/u")
	}
	if cli := compose.CLI(); len(cli) > 0 && strings.HasPrefix(strings.ToLower(cli[0]), "wsl") && len(names) > 0 {
		joined := strings.Join(names, ":")
		if old := os.Getenv("WSLENV"); old != "" {
			joined = old + ":" + joined
		}
		env = append(env, "WSLENV="+joined)
	}
	return env
}

// execPrefix is `docker compose exec -T -e NAME… <service> <program>` and the stack's folder.
func execPrefix(s *Source, names []string, program string) ([]string, string) {
	args := []string{"exec", "-T"}
	for _, name := range names {
		args = append(args, "-e", name)
	}
	return compose.Argv(append(args, s.Service, program)...), s.ComposeDir
}

func keys(extra map[string]string) []string {
	names := make([]string, 0, len(extra))
	for _, name := range []string{"PGOPTIONS", "PGPASSWORD", "PGCONNECT_TIMEOUT", "PGAPPNAME", "MYSQL_PWD", "REDISCLI_AUTH"} {
		if _, ok := extra[name]; ok {
			names = append(names, name)
		}
	}
	return names
}

var clientTimeout = (statementTimeout + 10) * time.Second
