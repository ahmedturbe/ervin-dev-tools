// Package jobs runs the long commands the app starts: dev servers, Metro, the emulator, `docker compose up`, a
// container's log.
//
// Each job writes its output to its own log file, which the page reads as it grows. Jobs started with Keep (servers,
// Metro, the emulator) keep running when the app closes and are found again when it opens; followers (a container's
// log, logcat) stop with the app. In light mode a job can get a memory cap (Linux, systemd) and a lower priority
// (everywhere), so a laptop with little memory slows down instead of freezing.
package jobs

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
)

var (
	ansi     = regexp.MustCompile("\x1b\\[[0-9;?]*[ -/]*[@-~]|\x1b\\][^\x07]*(\x07|\x1b\\\\)|\x1b[()][A-Z0-9]")
	localURL = regexp.MustCompile(`https?://(?:localhost|127\.0\.0\.1|0\.0\.0\.0|\[::1?\]|(?:\d{1,3}\.){3}\d{1,3}):\d{2,5}[^\s'"<>)\]]*`)
	keyChars = regexp.MustCompile(`[^A-Za-z0-9_.-]+`)

	systemdOnce sync.Once
	systemd     bool
)

const readLimit = 256 * 1024

// SystemdScopeAvailable says whether a job can get a memory cap (Linux with a systemd user session).
func SystemdScopeAvailable() bool {
	systemdOnce.Do(func() {
		systemd = plat.Linux && plat.Which("systemd-run") != "" &&
			plat.Run(3*time.Second, "systemctl", "--user", "show-environment").OK()
	})
	return systemd
}

// Clean removes terminal colours, and keeps a line redrawn with \r (progress bars) only as last drawn.
func Clean(text string) string {
	text = ansi.ReplaceAllString(text, "")
	if !strings.Contains(text, "\r") {
		return text
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for i, line := range lines {
		if strings.TrimRight(line, "\r") != "" {
			if j := strings.LastIndex(line, "\r"); j >= 0 {
				lines[i] = line[j+1:]
			}
		}
	}
	return strings.Join(lines, "\n")
}

// CompleteUTF8 is how much of data ends on a whole UTF-8 character; the cut-off rest is read next time.
func CompleteUTF8(data []byte) int {
	for back := 1; back <= 4 && back <= len(data); back++ {
		b := data[len(data)-back]
		if b&0xC0 == 0x80 {
			continue
		}
		if b >= 0xC0 {
			need := 4
			if b < 0xE0 {
				need = 2
			} else if b < 0xF0 {
				need = 3
			}
			if need > back {
				return len(data) - back
			}
		}
		return len(data)
	}
	return len(data)
}

// Job is one started command, as kept in jobs.json and shown on the page.
type Job struct {
	Key        string   `json:"key"`
	Title      string   `json:"title"`
	Argv       []string `json:"argv"`
	Cwd        string   `json:"cwd"`
	Log        string   `json:"log"`
	Pid        int      `json:"pid"`
	Kind       string   `json:"kind"`
	Stopping   bool     `json:"stopping"`
	Started    float64  `json:"started"`
	Ended      float64  `json:"ended,omitempty"`
	Keep       bool     `json:"keep"`
	Running    bool     `json:"running"`
	Exit       *int     `json:"exit"`
	URL        *string  `json:"url"`
	Capped     bool     `json:"capped"`
	OutputFrom int64    `json:"output_from"`
	CheckedPid int      `json:"checked_pid,omitempty"`
}

type process struct {
	done chan struct{}
	exit int
}

// Jobs of one project.
type Jobs struct {
	folder, registry string
	lock             sync.Mutex
	processes        map[string]*process
	jobs             map[string]*Job
}

func now() float64 { return float64(time.Now().UnixNano()) / 1e9 }

// New loads a project's jobs; ones that ended while the app was closed are marked so.
func New(projectKey string) *Jobs {
	folder := filepath.Join(plat.Cache, "projects", projectKey)
	_ = os.MkdirAll(folder, 0o755)
	j := &Jobs{folder: folder, registry: filepath.Join(folder, "jobs.json"), processes: map[string]*process{}, jobs: map[string]*Job{}}
	if data, err := os.ReadFile(j.registry); err == nil {
		_ = json.Unmarshal(data, &j.jobs)
	}
	if j.jobs == nil {
		j.jobs = map[string]*Job{}
	}
	for _, job := range j.jobs {
		if job.Running && !j.alive(job) {
			job.Running = false
		}
	}
	return j
}

func (j *Jobs) save() {
	data, err := json.MarshalIndent(j.jobs, "", " ")
	if err != nil {
		return
	}
	temporary := j.registry + ".tmp"
	if os.WriteFile(temporary, data, 0o644) == nil {
		_ = os.Rename(temporary, j.registry)
	}
}

func (j *Jobs) alive(job *Job) bool {
	if p := j.processes[job.Key]; p != nil {
		select {
		case <-p.done:
			return false
		default:
			return true
		}
	}
	if !plat.ProcessAlive(job.Pid) {
		return false
	}
	if job.CheckedPid == job.Pid {
		return true
	}
	// The same number may belong to a new process by now: it must still be running our command. Asked once per
	// process (on Windows the question costs a PowerShell start).
	command := plat.ProcessCommand(job.Pid)
	ours := command == "" || (len(job.Argv) > 0 && strings.Contains(command, filepath.Base(job.Argv[0])))
	for _, part := range job.Argv[max(0, len(job.Argv)-2):] {
		ours = ours || strings.Contains(command, part)
	}
	if ours {
		job.CheckedPid = job.Pid
	}
	return ours
}

func (j *Jobs) refresh(job *Job) *Job {
	if job.Running && !j.alive(job) {
		job.Running = false
		job.Exit = nil
		if p := j.processes[job.Key]; p != nil {
			exit := p.exit
			job.Exit = &exit
			delete(j.processes, job.Key)
		}
		job.Ended = now()
		ending := "finished"
		if job.Stopping {
			ending, job.Exit = "stopped", nil
		} else if job.Exit != nil {
			ending = fmt.Sprintf("finished (exit code %d)", *job.Exit)
		}
		if log, err := os.OpenFile(job.Log, os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			fmt.Fprintf(log, "\n── %s ──\n", ending)
			log.Close()
		}
		j.save()
	}
	if job.Running && job.URL == nil {
		job.URL = findURL(job)
	}
	return job
}

func findURL(job *Job) *string {
	file, err := os.Open(job.Log)
	if err != nil {
		return nil
	}
	defer file.Close()
	// After the "$ command" header: an address in the command itself is not where the job listens.
	if _, err := file.Seek(job.OutputFrom, io.SeekStart); err != nil {
		return nil
	}
	data, _ := io.ReadAll(io.LimitReader(file, 64*1024))
	match := localURL.FindString(Clean(strings.ToValidUTF8(string(data), "�")))
	if match == "" {
		return nil
	}
	found := strings.TrimRight(strings.ReplaceAll(match, "0.0.0.0", "localhost"), ".,;")
	return &found
}

// Options of a job.
type Options struct {
	Cwd           string
	Env           map[string]string
	Keep          bool
	MemoryCap     *[2]string // MemoryHigh, MemoryMax
	LowerPriority bool
	Kind          string
}

// Folder is where the project's job logs and files are kept.
func (j *Jobs) Folder() string { return j.folder }

// Start runs a command as a job; one that is already running is refused.
func (j *Jobs) Start(key string, argv []string, title string, opts Options) (Job, error) {
	j.lock.Lock()
	defer j.lock.Unlock()
	if current := j.jobs[key]; current != nil && j.refresh(current).Running {
		return Job{}, fmt.Errorf("“%s” is already running.", current.Title)
	}
	if len(argv) == 0 {
		return Job{}, fmt.Errorf("Nothing to run.")
	}
	if opts.Kind == "" {
		opts.Kind = "task"
	}
	command := slices.Clone(argv)
	if opts.LowerPriority && !plat.Windows && plat.Which("nice") != "" {
		command = append([]string{"nice", "-n", "10"}, command...)
	}
	capped := opts.MemoryCap != nil && SystemdScopeAvailable()
	if capped {
		command = append([]string{"systemd-run", "--user", "--scope", "--quiet", "-p", "MemoryHigh=" + opts.MemoryCap[0],
			"-p", "MemoryMax=" + opts.MemoryCap[1], "--"}, command...)
	}
	name := keyChars.ReplaceAllString(key, "-")
	if len(name) > 80 {
		name = name[:80]
	}
	logPath := filepath.Join(j.folder, name+".log")
	env := os.Environ()
	for k, v := range opts.Env {
		env = append(env, k+"="+v)
	}
	if plat.Windows && os.Getenv("PYTHONIOENCODING") == "" && opts.Env["PYTHONIOENCODING"] == "" {
		// Python writes to a file in the old code page (cp1252), and its first ž, đ or ─ would end the job.
		env = append(env, "PYTHONIOENCODING=utf-8")
	}
	log, err := os.Create(logPath)
	if err != nil {
		return Job{}, err
	}
	shown := strings.Join(argv, " ")
	if plat.Windows {
		shown = plat.WindowsLine(argv)
	}
	header := "$ " + shown + "\n"
	if opts.Cwd != "" {
		header += "  (in " + opts.Cwd + ")\n"
	}
	header += "\n"
	_, _ = log.WriteString(header)
	cmd := exec.Command(command[0], command[1:]...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = opts.Cwd, env, log, log
	plat.GroupAttrs(cmd)
	if opts.LowerPriority {
		plat.LowerPriority(cmd)
	}
	if err := cmd.Start(); err != nil {
		log.Close()
		return Job{}, fmt.Errorf("Could not start %s: %v", argv[0], err)
	}
	p := &process{done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		p.exit = cmd.ProcessState.ExitCode()
		log.Close()
		close(p.done)
	}()
	j.processes[key] = p
	job := &Job{Key: key, Title: title, Argv: argv, Cwd: opts.Cwd, Log: logPath, Pid: cmd.Process.Pid, Kind: opts.Kind,
		Started: now(), Keep: opts.Keep, Running: true, Capped: capped, OutputFrom: int64(len(header))}
	j.jobs[key] = job
	j.save()
	return *job, nil
}

// Stop sends Ctrl+C first (Metro and dev servers shut down cleanly on it), then terminate, then kill.
func (j *Jobs) Stop(key string, wait bool) bool {
	j.lock.Lock()
	job := j.jobs[key]
	if job == nil || !j.refresh(job).Running {
		j.lock.Unlock()
		return false
	}
	pid := job.Pid
	job.Stopping = true
	j.lock.Unlock()
	stopping := func() {
		type step struct {
			action  func(int)
			seconds float64
		}
		steps := []step{{plat.InterruptGroup, 6}, {func(p int) { plat.TerminateGroup(p, false) }, 5},
			{func(p int) { plat.TerminateGroup(p, true) }, 2}}
		if plat.Windows {
			steps = steps[1:]
		}
		for _, s := range steps {
			s.action(pid)
			deadline := time.Now().Add(time.Duration(s.seconds * float64(time.Second)))
			for time.Now().Before(deadline) {
				j.lock.Lock()
				alive := j.alive(job)
				j.lock.Unlock()
				if !alive {
					break
				}
				time.Sleep(200 * time.Millisecond)
			}
			j.lock.Lock()
			running := j.refresh(job).Running
			j.lock.Unlock()
			if !running {
				return
			}
		}
	}
	if wait {
		stopping()
	} else {
		go stopping()
	}
	return true
}

// StopFollowers stops the jobs that end with the app (logs, logcat).
func (j *Jobs) StopFollowers() {
	j.lock.Lock()
	var keys []string
	for key, job := range j.jobs {
		if !job.Keep && job.Running {
			keys = append(keys, key)
		}
	}
	j.lock.Unlock()
	for _, key := range keys {
		j.Stop(key, true)
	}
}

// Running says whether a job runs now.
func (j *Jobs) Running(key string) bool {
	j.lock.Lock()
	defer j.lock.Unlock()
	job := j.jobs[key]
	return job != nil && j.refresh(job).Running
}

// Get is a copy of a job, nil when there is none.
func (j *Jobs) Get(key string) *Job {
	j.lock.Lock()
	defer j.lock.Unlock()
	if job := j.jobs[key]; job != nil {
		copied := *j.refresh(job)
		return &copied
	}
	return nil
}

// List is every job, newest first.
func (j *Jobs) List() []Job {
	j.lock.Lock()
	defer j.lock.Unlock()
	list := []Job{}
	for _, job := range j.jobs {
		list = append(list, *j.refresh(job))
	}
	sort.Slice(list, func(a, b int) bool { return list[a].Started > list[b].Started })
	return list
}

// Forget drops a job that no longer runs.
func (j *Jobs) Forget(key string) {
	j.lock.Lock()
	defer j.lock.Unlock()
	if job := j.jobs[key]; job != nil && !j.refresh(job).Running {
		delete(j.jobs, key)
		j.save()
	}
}

// LogPart is new log text from an offset on.
type LogPart struct {
	Text    string  `json:"text"`
	Offset  int64   `json:"offset"`
	Reset   bool    `json:"reset"`
	Running *bool   `json:"running,omitempty"`
	URL     *string `json:"url,omitempty"`
	Exit    *int    `json:"exit,omitempty"`
}

// ReadLog gives new log text from offset on. A first read of a long log starts at its last 256 KB.
func (j *Jobs) ReadLog(key string, offset int64) LogPart {
	job := j.Get(key)
	if job == nil {
		return LogPart{Reset: true}
	}
	running := job.Running
	info, err := os.Stat(job.Log)
	if err != nil {
		return LogPart{Reset: true, Running: &running}
	}
	size := info.Size()
	reset := offset <= 0 || offset > size
	start := offset
	if reset {
		start = max(0, size-readLimit)
	}
	file, err := os.Open(job.Log)
	if err != nil {
		return LogPart{Reset: true, Running: &running}
	}
	defer file.Close()
	_, _ = file.Seek(start, io.SeekStart)
	data, _ := io.ReadAll(io.LimitReader(file, readLimit))
	cut := CompleteUTF8(data)
	return LogPart{Text: Clean(strings.ToValidUTF8(string(data[:cut]), "�")), Offset: start + int64(cut), Reset: reset,
		Running: &running, URL: job.URL, Exit: job.Exit}
}
