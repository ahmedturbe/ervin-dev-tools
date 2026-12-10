// Package plat is everything that differs between Linux, macOS and Windows: where files go, how a command runs
// without a console window popping up, finding tools that are not on PATH when the app starts from a launcher,
// opening a link, a folder or a terminal, and checking or stopping a process.
package plat

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

var (
	Linux   = runtime.GOOS == "linux"
	Mac     = runtime.GOOS == "darwin"
	Windows = runtime.GOOS == "windows"
	Home    = homeDir()
	Config  = appDir("APPDATA", "XDG_CONFIG_HOME", ".config")
	Cache   = appDir("LOCALAPPDATA", "XDG_CACHE_HOME", ".cache")
	Data    = appDir("LOCALAPPDATA", "XDG_DATA_HOME", filepath.Join(".local", "share"))
	Tools   = filepath.Join(Data, "tools")
)

const appName = "ervin-dev-tools"

func homeDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return home
}

func appDir(windowsEnv, xdgEnv, xdgDefault string) string {
	if Windows {
		base := os.Getenv(windowsEnv)
		if base == "" {
			base = filepath.Join(Home, "AppData", "Local")
		}
		return filepath.Join(base, appName)
	}
	base := os.Getenv(xdgEnv)
	if base == "" {
		base = filepath.Join(Home, xdgDefault)
	}
	return filepath.Join(base, appName)
}

// Result of a short command. Code 127: it could not start; 124: it ran too long.
type Result struct {
	Code int
	Out  string
	Err  string
}

func (r Result) OK() bool { return r.Code == 0 }

// Text is stdout and stderr together, for messages.
func (r Result) Text() string {
	sep := ""
	if r.Out != "" && r.Err != "" {
		sep = "\n"
	}
	return strings.TrimSpace(r.Out + sep + r.Err)
}

// Cmd describes a short command for Run.
type Cmd struct {
	Argv    []string
	Dir     string
	Timeout time.Duration
	Input   string
	HasIn   bool
	Env     []string
}

// Run runs a short command and returns its exit code and output. A missing tool or a timeout is a Result, never a
// panic, so it shows as "not installed" rather than a crash.
func Run(timeout time.Duration, argv ...string) Result {
	return Cmd{Argv: argv, Timeout: timeout}.Run()
}

func (c Cmd) Run() Result {
	if len(c.Argv) == 0 {
		return Result{Code: 127, Err: "no command"}
	}
	if c.Timeout == 0 {
		c.Timeout = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), c.Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.Argv[0], c.Argv[1:]...)
	cmd.Dir = c.Dir
	if c.Env != nil {
		cmd.Env = c.Env
	}
	if c.HasIn {
		cmd.Stdin = strings.NewReader(c.Input)
	}
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	HideWindow(cmd)
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return Result{Code: 124, Err: fmt.Sprintf("%s did not answer within %d s", filepath.Base(c.Argv[0]), int(c.Timeout.Seconds()))}
	}
	result := Result{Out: toUTF8(out.Bytes()), Err: toUTF8(errOut.Bytes())}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			result.Code = exit.ExitCode()
			if result.Code < 0 {
				result.Code = 1
			}
		} else {
			return Result{Code: 127, Err: err.Error()}
		}
	}
	return result
}

func toUTF8(data []byte) string { return strings.ToValidUTF8(string(data), "\uFFFD") }

// Which finds a program on PATH (after PrepareEnvironment added the usual tool folders); "" when there is none.
func Which(name string) string {
	path, err := exec.LookPath(name)
	if err != nil {
		return ""
	}
	return path
}

// Finding tools ---------------------------------------------------------------------------------------------------

// AndroidHome is the Android SDK: ANDROID_HOME / ANDROID_SDK_ROOT, or where Android Studio and the command-line
// tools put it.
func AndroidHome() string {
	for _, name := range []string{"ANDROID_HOME", "ANDROID_SDK_ROOT"} {
		if value := os.Getenv(name); value != "" && isDir(value) {
			return value
		}
	}
	switch {
	case Windows:
		base := os.Getenv("LOCALAPPDATA")
		if base == "" {
			base = filepath.Join(Home, "AppData", "Local")
		}
		return filepath.Join(base, "Android", "Sdk")
	case Mac:
		return filepath.Join(Home, "Library", "Android", "sdk")
	}
	return filepath.Join(Home, "Android", "Sdk")
}

// StudioJDK is Android Studio's own JDK, the only Java on many laptops.
func StudioJDK() string {
	var candidates []string
	switch {
	case Linux:
		candidates = []string{filepath.Join(Home, "android-studio", "jbr"), "/opt/android-studio/jbr", "/snap/android-studio/current/jbr"}
	case Mac:
		candidates = []string{"/Applications/Android Studio.app/Contents/jbr/Contents/Home"}
	case Windows:
		candidates = []string{`C:\Program Files\Android\Android Studio\jbr`}
	}
	for _, path := range candidates {
		if isDir(path) {
			return path
		}
	}
	return ""
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// Exists says whether a path exists (file or folder).
func Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func extraPath() []string {
	sdk := AndroidHome()
	paths := []string{
		filepath.Join(sdk, "platform-tools"), filepath.Join(sdk, "emulator"), filepath.Join(sdk, "cmdline-tools", "latest", "bin"),
		filepath.Join(Home, ".bun", "bin"), filepath.Join(Home, ".local", "bin"), filepath.Join(Home, ".cargo", "bin"),
		filepath.Join(Home, ".volta", "bin"), filepath.Join(Home, ".config", "composer", "vendor", "bin"),
	}
	tools, _ := filepath.Glob(filepath.Join(Tools, "*"))
	sort.Strings(tools)
	paths = append(paths, tools...)
	// nvm's default Node: a launcher doesn't read ~/.bashrc, where nvm puts it on PATH.
	paths = append(paths, NvmDefaultBin()...)
	switch {
	case Mac:
		// A launcher from Finder or the Dock gets only /usr/bin:/bin:/usr/sbin:/sbin.
		paths = append(paths, "/opt/homebrew/bin", "/opt/homebrew/sbin", "/usr/local/bin", filepath.Join(Home, ".docker", "bin"),
			filepath.Join(Home, ".orbstack", "bin"), filepath.Join(Home, ".rd", "bin"), "/opt/podman/bin",
			"/Applications/Docker.app/Contents/Resources/bin")
	case Linux:
		paths = append(paths, filepath.Join(Home, ".rd", "bin"), "/home/linuxbrew/.linuxbrew/bin")
	case Windows:
		paths = append(paths, filepath.Join(os.Getenv("APPDATA"), "npm"), `C:\Program Files\Docker\Docker\resources\bin`,
			`C:\Program Files\RedHat\Podman`, `C:\Program Files\Git\cmd`)
	}
	var found []string
	for _, path := range paths {
		if isDir(path) {
			found = append(found, path)
		}
	}
	return found
}

var digits = regexp.MustCompile(`\d+`)

func versionLess(a, b string) bool {
	x, y := digits.FindAllString(filepath.Base(filepath.Dir(a)), -1), digits.FindAllString(filepath.Base(filepath.Dir(b)), -1)
	for i := 0; i < len(x) && i < len(y); i++ {
		m, _ := strconv.Atoi(x[i])
		n, _ := strconv.Atoi(y[i])
		if m != n {
			return m < n
		}
	}
	return len(x) < len(y)
}

// NvmDefaultBin is the bin folder of nvm's default Node. The alias may name a version ("22", "v22.11.0"), the
// newest one ("node", "stable") or another alias ("lts/*", "lts/jod"), which nvm keeps as files next to it.
func NvmDefaultBin() []string {
	root := filepath.Join(Home, ".nvm")
	aliasDir := filepath.Join(root, "alias")
	wanted, hops := "default", 0
	for hops < 6 && isFile(filepath.Join(aliasDir, wanted)) {
		data, err := os.ReadFile(filepath.Join(aliasDir, wanted))
		if err != nil {
			return nil
		}
		wanted = strings.TrimSpace(string(data))
		hops++
	}
	if hops == 0 || wanted == "" {
		return nil
	}
	pattern := "v*"
	if wanted != "node" && wanted != "stable" && wanted != "current" {
		pattern = "v" + strings.TrimPrefix(wanted, "v")
		if strings.Count(pattern, ".") < 2 {
			pattern += "*"
		}
	}
	found, _ := filepath.Glob(filepath.Join(root, "versions", "node", pattern, "bin"))
	if strings.HasSuffix(pattern, "*") && pattern != "v*" {
		// "v2*" must not pick v20 for "2": only the same major (and minor).
		prefix := regexp.MustCompile("^" + regexp.QuoteMeta(strings.TrimSuffix(pattern, "*")) + `(\.|$)`)
		kept := found[:0]
		for _, path := range found {
			if prefix.MatchString(filepath.Base(filepath.Dir(path))) {
				kept = append(kept, path)
			}
		}
		found = kept
	}
	if len(found) == 0 {
		return nil
	}
	sort.Slice(found, func(i, j int) bool { return versionLess(found[i], found[j]) })
	return found[len(found)-1:]
}

// PrepareEnvironment is called once at start: PATH gets the SDK, bun, nvm's Node and Homebrew, so everything the
// app starts finds them too. JAVA_HOME falls back to Android Studio's JDK, ANDROID_HOME to the default SDK folder.
func PrepareEnvironment() {
	if Windows && os.Getenv("WSL_UTF8") == "" {
		os.Setenv("WSL_UTF8", "1") // wsl.exe's own messages are UTF-16 otherwise
	}
	current := filepath.SplitList(os.Getenv("PATH"))
	have := map[string]bool{}
	for _, path := range current {
		have[path] = true
	}
	var added []string
	for _, path := range extraPath() {
		if !have[path] {
			added = append(added, path)
			have[path] = true
		}
	}
	os.Setenv("PATH", strings.Join(append(added, current...), string(os.PathListSeparator)))
	if os.Getenv("ANDROID_HOME") == "" && isDir(AndroidHome()) {
		os.Setenv("ANDROID_HOME", AndroidHome())
	}
	if os.Getenv("JAVA_HOME") == "" && JavaOnPath() == "" {
		if jdk := StudioJDK(); jdk != "" {
			os.Setenv("JAVA_HOME", jdk)
			os.Setenv("PATH", filepath.Join(jdk, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
		}
	}
}

// GitBash is bash on Windows: Git for Windows' own. C:\Windows\System32\bash.exe is WSL's, which can't open a C:\ path.
func GitBash() string {
	for _, root := range []string{os.Getenv("PROGRAMFILES"), os.Getenv("PROGRAMW6432"), os.Getenv("LOCALAPPDATA")} {
		if root == "" {
			continue
		}
		for _, parts := range [][]string{{"Git", "bin", "bash.exe"}, {"Programs", "Git", "bin", "bash.exe"}} {
			candidate := filepath.Join(append([]string{root}, parts...)...)
			if isFile(candidate) {
				return candidate
			}
		}
	}
	if git := Which("git"); git != "" { // ...\Git\cmd\git.exe → ...\Git\bin\bash.exe
		candidate := filepath.Join(filepath.Dir(filepath.Dir(git)), "bin", "bash.exe")
		if isFile(candidate) {
			return candidate
		}
	}
	if found := Which("bash"); found != "" && !strings.Contains(strings.ToLower(found), "system32") {
		return found
	}
	return ""
}

// MacJavaStub is macOS's own /usr/bin/java, which only asks to install a JDK when none is there.
const MacJavaStub = "/usr/bin/java"

// JavaOnPath is `java` from PATH, but not macOS's stub when no JDK is installed.
func JavaOnPath() string {
	found := javaWhich("java")
	if found != "" && Mac {
		if real, err := javaRealPath(found); err == nil && real == MacJavaStub && !javaHomeAnswers() {
			return ""
		}
	}
	return found
}

// Hooks for tests: JavaOnPath's lookups.
var (
	javaWhich       = Which
	javaRealPath    = filepath.EvalSymlinks
	javaHomeAnswers = func() bool {
		return Exists("/usr/libexec/java_home") && Run(5*time.Second, "/usr/libexec/java_home").OK()
	}
)

// Paths -----------------------------------------------------------------------------------------------------------

// fold is a path as the file system compares it: macOS and Windows ignore letter case by default.
// realPath resolves symlinks as Python's os.path.realpath does: for a path that does not exist (yet), the folder
// above it that does is resolved and the missing rest is kept. filepath.EvalSymlinks alone gives up on such a path,
// so a new folder inside /var/folders/… (macOS: /private/var/…) or C:\Users\RUNNER~1 (Windows: the long name) would
// look as if it were somewhere else.
func realPath(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	parent := filepath.Dir(path)
	if parent == path {
		return path
	}
	return filepath.Join(realPath(parent), filepath.Base(path))
}

func fold(path string) string {
	abs, err := filepath.Abs(path)
	if err == nil {
		path = abs
	}
	path = realPath(filepath.Clean(path))
	if Mac || Windows {
		path = strings.ToLower(path)
	}
	return path
}

// FolderKey is one key per folder however it is spelled: `projects` and `Projects` (one folder on macOS and
// Windows), a symlink and its target all give the same key.
func FolderKey(path string) string {
	if key := fileID(path); key != "" {
		return key
	}
	return fold(path)
}

// SameFolder says whether two paths are the same folder.
func SameFolder(a, b string) bool { return FolderKey(a) == FolderKey(b) }

// Inside says whether path is folder or somewhere below it.
func Inside(path, folder string) bool {
	p, f := fold(path), fold(folder)
	if p == f {
		return true
	}
	rel, err := filepath.Rel(f, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// Opening things --------------------------------------------------------------------------------------------------

// Detach starts a program and forgets it; it keeps running when this app quits.
func Detach(argv []string, dir string) bool {
	if len(argv) == 0 {
		return false
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = dir
	detachAttrs(cmd)
	if err := cmd.Start(); err != nil {
		return false
	}
	go cmd.Wait() //nolint:errcheck // reaped so it leaves no zombie
	return true
}

// OpenURL opens a link in the default browser.
func OpenURL(url string) bool {
	switch {
	case Windows:
		return Detach([]string{"rundll32", "url.dll,FileProtocolHandler", url}, "")
	case Mac:
		return Detach([]string{"open", url}, "")
	}
	return Detach([]string{"xdg-open", url}, "")
}

// OpenFolder opens a folder in the file manager.
func OpenFolder(path string) bool {
	switch {
	case Windows:
		return Detach([]string{"explorer", path}, "")
	case Mac:
		return Detach([]string{"open", path}, "")
	}
	return Detach([]string{"xdg-open", path}, "")
}

// OpenEditor opens VS Code (or another editor on PATH) on the folder; the file manager when none is installed.
func OpenEditor(path string) bool {
	for _, editor := range []string{"code", "codium", "cursor", "zed", "subl"} {
		if found := Which(editor); found != "" {
			return Detach([]string{found, path}, "")
		}
	}
	return OpenFolder(path)
}

// ShellQuote quotes one word for sh.
func ShellQuote(word string) string {
	if word != "" && regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`).MatchString(word) {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", `'"'"'`) + "'"
}

// ShellJoin quotes a command for sh.
func ShellJoin(argv []string) string {
	quoted := make([]string, len(argv))
	for i, word := range argv {
		quoted[i] = ShellQuote(word)
	}
	return strings.Join(quoted, " ")
}

// OpenTerminal opens a terminal window in dir, running argv when given (a container shell, a script). It stays
// open after the command ends so its last lines can be read.
func OpenTerminal(dir string, argv []string, title string) bool {
	if title == "" {
		title = "Ervin Dev Tools"
	}
	if Windows {
		return openTerminalWindows(dir, argv, title)
	}
	command := ""
	if len(argv) > 0 {
		command = ShellJoin(argv)
	}
	if Mac {
		script := "cd " + ShellQuote(dir)
		if command != "" {
			script += "; " + command
		}
		escaped := strings.ReplaceAll(strings.ReplaceAll(script, `\`, `\\`), `"`, `\"`)
		// Run, not detached: the first time macOS asks whether this app may control Terminal, and a "Don't Allow"
		// must show as an error instead of a terminal that never comes.
		return Run(120*time.Second, "osascript", "-e", `tell application "Terminal" to do script "`+escaped+`"`,
			"-e", `tell application "Terminal" to activate`).OK()
	}
	var inner []string
	if command != "" {
		inner = []string{"bash", "-c", command + "; echo; read -rp 'Finished. Press Enter to close. ' _"}
	}
	terminals := []struct {
		name   string
		before []string
	}{{"x-terminal-emulator", []string{"-e"}}, {"gnome-terminal", []string{"--"}}, {"konsole", []string{"-e"}},
		{"xfce4-terminal", []string{"-x"}}, {"mate-terminal", []string{"-x"}}, {"tilix", []string{"-e"}}, {"kitty", nil},
		{"alacritty", []string{"-e"}}, {"wezterm", []string{"start", "--"}}, {"xterm", []string{"-e"}}}
	for _, terminal := range terminals {
		if found := Which(terminal.name); found != "" {
			argv := []string{found}
			if inner != nil {
				argv = append(append(argv, terminal.before...), inner...)
			}
			return Detach(argv, dir)
		}
	}
	return false
}

// WindowsArg quotes one argument the way Windows programs read their command line.
func WindowsArg(arg string) string {
	if arg != "" && !strings.ContainsAny(arg, " \t\n\v\"") {
		return arg
	}
	var b strings.Builder
	b.WriteByte('"')
	slashes := 0
	for _, r := range arg {
		switch r {
		case '\\':
			slashes++
		case '"':
			b.WriteString(strings.Repeat(`\`, slashes*2+1))
			b.WriteRune('"')
			slashes = 0
			continue
		default:
			b.WriteString(strings.Repeat(`\`, slashes))
			slashes = 0
			b.WriteRune(r)
			continue
		}
	}
	b.WriteString(strings.Repeat(`\`, slashes*2))
	b.WriteByte('"')
	return b.String()
}

// WindowsLine is a command line as Windows programs read it (Python's list2cmdline).
func WindowsLine(argv []string) string {
	quoted := make([]string, len(argv))
	for i, arg := range argv {
		quoted[i] = WindowsArg(arg)
	}
	return strings.Join(quoted, " ")
}

// WindowsScriptLine is one command line for a .cmd file: inside a batch file a % must be doubled.
func WindowsScriptLine(argv []string) string {
	return strings.ReplaceAll(WindowsLine(argv), "%", "%%")
}

var unsafeTitle = regexp.MustCompile(`["^&|<>%]`)
var nameChars = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

// openTerminalWindows writes the command into a small .cmd file: passed as arguments it would go through two rounds
// of quoting (cmd's `start` and Windows Terminal's own, which also cuts the line at every ;) and arrive broken.
func openTerminalWindows(dir string, argv []string, title string) bool {
	title = unsafeTitle.ReplaceAllString(title, "")
	if title == "" {
		title = "Ervin Dev Tools"
	}
	folder := filepath.Join(Cache, "terminal")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return false
	}
	lines := []string{"@chcp 65001 >nul", "@echo off", "title " + title, `cd /d "` + dir + `"`}
	if len(argv) > 0 {
		lines = append(lines, WindowsScriptLine(argv))
	}
	name := nameChars.ReplaceAllString(title, "-")
	if len(name) > 40 {
		name = name[:40]
	}
	script := filepath.Join(folder, name+".cmd")
	if err := os.WriteFile(script, []byte(strings.Join(lines, "\r\n")+"\r\n"), 0o644); err != nil {
		return false
	}
	if wt := Which("wt"); wt != "" {
		return Detach([]string{wt, "-d", dir, "--title", title, "cmd", "/k", script}, dir)
	}
	// `start` takes its first quoted argument as the window title, so the title is always quoted.
	return detachLine(`cmd /c start "`+title+`" cmd /k "`+script+`"`, dir)
}

// PickFolder shows the system's own "choose a folder" window. It returns the path ("" when cancelled) and whether
// a dialog could be shown at all; when none can, the page falls back to its own folder browser.
func PickFolder(start string) (string, bool) {
	if start == "" {
		start = Home
	}
	switch {
	case Mac:
		script := `POSIX path of (choose folder with prompt "Pick a project folder" default location POSIX file "` + start + `")`
		result := Run(600*time.Second, "osascript", "-e", script)
		if result.Code == 0 || result.Code == 1 {
			return strings.TrimRight(strings.TrimSpace(result.Out), "/"), true
		}
		return "", false
	case Windows:
		ps := "[Console]::OutputEncoding = [Text.Encoding]::UTF8;" +
			"Add-Type -AssemblyName System.Windows.Forms;" +
			"$d = New-Object System.Windows.Forms.FolderBrowserDialog;" +
			"$d.Description = 'Pick a project folder'; $d.ShowNewFolderButton = $false;" +
			"$d.SelectedPath = '" + strings.ReplaceAll(start, "'", "''") + "';" +
			"$f = New-Object System.Windows.Forms.Form -Property @{TopMost = $true};" +
			"if ($d.ShowDialog($f) -eq 'OK') { $d.SelectedPath }"
		result := Run(600*time.Second, "powershell", "-NoProfile", "-STA", "-Command", ps)
		if result.Code == 127 {
			return "", false
		}
		return strings.TrimSpace(result.Out), true
	}
	dialogs := []struct {
		tool string
		argv []string
	}{
		{"zenity", []string{"zenity", "--file-selection", "--directory", "--title=Pick a project folder", "--filename=" + start + "/"}},
		{"kdialog", []string{"kdialog", "--getexistingdirectory", start}},
		{"yad", []string{"yad", "--file", "--directory", "--filename=" + start + "/"}},
	}
	for _, dialog := range dialogs {
		if Which(dialog.tool) != "" {
			result := Run(600*time.Second, dialog.argv...)
			return strings.TrimSpace(result.Out), true
		}
	}
	return "", false
}

// Memory ----------------------------------------------------------------------------------------------------------

// Mem is total and available memory and swap, in MB.
type Mem struct {
	Total     int64 `json:"total"`
	Available int64 `json:"available"`
	SwapUsed  int64 `json:"swap_used"`
	SwapTotal int64 `json:"swap_total"`
}

// Memory is nil where it can't be read.
func Memory() *Mem {
	switch {
	case Linux:
		data, err := os.ReadFile("/proc/meminfo")
		if err != nil {
			return nil
		}
		values := map[string]int64{}
		for _, line := range strings.Split(string(data), "\n") {
			key, rest, ok := strings.Cut(line, ":")
			fields := strings.Fields(rest)
			if ok && len(fields) > 0 {
				n, _ := strconv.ParseInt(fields[0], 10, 64)
				values[key] = n / 1024
			}
		}
		if values["MemTotal"] == 0 {
			return nil
		}
		return &Mem{Total: values["MemTotal"], Available: values["MemAvailable"],
			SwapUsed: values["SwapTotal"] - values["SwapFree"], SwapTotal: values["SwapTotal"]}
	case Mac:
		size, err := strconv.ParseInt(strings.TrimSpace(Run(3*time.Second, "sysctl", "-n", "hw.memsize").Out), 10, 64)
		if err != nil {
			return nil
		}
		page := int64(16384)
		stats := map[string]int64{}
		for _, line := range strings.Split(Run(3*time.Second, "vm_stat").Out, "\n") {
			if i := strings.Index(line, "page size of"); i >= 0 {
				if fields := strings.Fields(line[i+len("page size of"):]); len(fields) > 0 {
					page, _ = strconv.ParseInt(fields[0], 10, 64)
				}
			}
			key, value, ok := strings.Cut(line, ":")
			if n, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimSpace(value), "."), 10, 64); ok && err == nil {
				stats[strings.TrimSpace(key)] = n
			}
		}
		free := stats["Pages free"] + stats["Pages inactive"] + stats["Pages purgeable"]
		used := 0.0
		if swap := Run(3*time.Second, "sysctl", "-n", "vm.swapusage").Out; strings.Contains(swap, "used =") {
			part := strings.SplitN(strings.SplitN(swap, "used =", 2)[1], "M", 2)[0]
			used, _ = strconv.ParseFloat(strings.TrimSpace(part), 64)
		}
		return &Mem{Total: size / 1048576, Available: free * page / 1048576, SwapUsed: int64(used)}
	case Windows:
		return windowsMemory()
	}
	return nil
}

// CPUCount is the number of logical CPUs.
func CPUCount() int { return runtime.NumCPU() }

// Executable is how to start this app again (the launchers use it).
func Executable() string {
	path, err := os.Executable()
	if err != nil {
		return os.Args[0]
	}
	return path
}

// System is the system's name as Python's platform.system() gives it: Linux, Darwin or Windows.
var System = map[string]string{"linux": "Linux", "darwin": "Darwin", "windows": "Windows"}[runtime.GOOS]
