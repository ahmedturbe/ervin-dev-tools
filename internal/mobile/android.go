// Package mobile is the Phone & emulator page.
//
// Android works without Android Studio: phones and emulators over adb, the USB tunnels, the app, screenshots,
// logcat, adb over Wi-Fi, the phone's screen on the desktop (scrcpy), emulators and their AVDs, and the SDK
// command-line tools. Everything goes through the SDK's own adb, so there is one adb server: the tunnels a project
// script made stay up when scrcpy or the panel talk to the phone. Downloads and the debug build run as panel jobs
// (`edt android …`), so their progress shows in the log drawer and a slow network never blocks the page.
//
// AVDs are plain files (NAME.ini and NAME.avd/config.ini), so an emulator can be made from an installed system
// image without avdmanager. Nothing here writes outside the AVD folder, the SDK's cmdline-tools folder and the
// panel's tools folder.
package mobile

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ahmedturbe/ervin-dev-tools/internal/omap"
	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
)

// Hooks: what this package asks the system, kept in variables so tests can answer instead.
var (
	runCommand = func(c plat.Cmd) plat.Result { return c.Run() }
	which      = plat.Which
	cpuCount   = plat.CPUCount
	memory     = plat.Memory
	studioJDK  = plat.StudioJDK
	javaOnPath = plat.JavaOnPath
	machine    = func() string { return map[string]string{"amd64": "x86_64", "arm64": "arm64"}[runtime.GOARCH] }
	adbPath    = defaultAdbPath
	emuPath    = defaultEmulatorPath
)

func run(timeout time.Duration, argv ...string) plat.Result {
	return runCommand(plat.Cmd{Argv: argv, Timeout: timeout})
}

func exe() string {
	if plat.Windows {
		return ".exe"
	}
	return ""
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return strings.TrimRight(line, "\r")
}

// nullable is "" as JSON null.
func nullable(text string) any {
	if text == "" {
		return nil
	}
	return text
}

// Screens for a new emulator, in the page's order.
var Screens = omap.New(
	"phone", map[string]any{"width": 1080, "height": 2400, "density": 420, "label": "Phone 1080×2400"},
	"light", map[string]any{"width": 720, "height": 1600, "density": 320, "label": "Light 720×1600 (less memory and GPU)"},
)

var stateHints = map[string]string{
	"unauthorized":   "Unlock the phone and tap Allow on “Allow USB debugging?”.",
	"offline":        "The phone stopped answering: unplug it and plug it in again.",
	"no permissions": "No permission for this USB device: add a udev rule for Android phones (Linux) and plug it in again.",
	"authorizing":    "Unlock the phone and tap Allow.",
	"connecting":     "Connecting…",
	"recovery":       "The phone is in recovery mode.",
	"bootloader":     "The phone is in bootloader mode.",
}

// Tools ------------------------------------------------------------------------------------------------------------

func sdk() string { return plat.AndroidHome() }

// defaultAdbPath is the SDK's adb first: one adb version for the tunnels, scrcpy and the panel.
func defaultAdbPath() string {
	if own := filepath.Join(sdk(), "platform-tools", "adb"+exe()); isFile(own) {
		return own
	}
	return which("adb")
}

func defaultEmulatorPath() string {
	if own := filepath.Join(sdk(), "emulator", "emulator"+exe()); isFile(own) {
		return own
	}
	return which("emulator")
}

func sdkmanagerPath() string {
	name := "sdkmanager"
	if plat.Windows {
		name += ".bat"
	}
	if own := filepath.Join(sdk(), "cmdline-tools", "latest", "bin", name); isFile(own) {
		return own
	}
	return which("sdkmanager")
}

// javaHome is the JDK for Gradle and sdkmanager: JAVA_HOME, Android Studio's own JDK, or a JDK installed the usual
// way on this system (Homebrew on macOS, Temurin or Microsoft's build on Windows).
func javaHome() string {
	if home := os.Getenv("JAVA_HOME"); home != "" && isDir(home) {
		return home
	}
	if studio := studioJDK(); studio != "" {
		return studio
	}
	for _, candidate := range jdkCandidates() {
		if isFile(filepath.Join(candidate, "bin", "java"+exe())) {
			return candidate
		}
	}
	return ""
}

func jdkCandidates() []string {
	found := []string{}
	switch {
	case plat.Mac:
		for _, prefix := range []string{"/opt/homebrew/opt", "/usr/local/opt"} {
			for _, name := range []string{"openjdk@17", "openjdk@21", "openjdk"} {
				found = append(found, prefix+"/"+name+"/libexec/openjdk.jdk/Contents/Home")
			}
		}
		// macOS's own lookup of an installed JDK (Temurin, Zulu, Oracle).
		if plat.Exists("/usr/libexec/java_home") {
			if result := run(5*time.Second, "/usr/libexec/java_home"); result.OK() && strings.TrimSpace(result.Out) != "" {
				found = append(found, strings.TrimSpace(result.Out))
			}
		}
	case plat.Windows:
		root := os.Getenv("PROGRAMFILES")
		if root == "" {
			root = `C:\Program Files`
		}
		for _, vendor := range []string{"Eclipse Adoptium", "Microsoft", "Java", "Zulu", "Amazon Corretto"} {
			matches, _ := filepath.Glob(filepath.Join(root, vendor, "jdk-*"))
			slices.Sort(matches)
			slices.Reverse(matches)
			found = append(found, matches...)
		}
	default:
		matches, _ := filepath.Glob("/usr/lib/jvm/*")
		slices.Sort(matches)
		slices.Reverse(matches)
		found = matches
	}
	return found
}

func javaPath() string {
	if home := javaHome(); home != "" && isFile(filepath.Join(home, "bin", "java"+exe())) {
		return filepath.Join(home, "bin", "java"+exe())
	}
	return javaOnPath()
}

func avdHome() string {
	if home := os.Getenv("ANDROID_AVD_HOME"); home != "" {
		return home
	}
	for _, name := range []string{"ANDROID_USER_HOME", "ANDROID_EMULATOR_HOME"} {
		if home := os.Getenv(name); home != "" {
			return filepath.Join(home, "avd")
		}
	}
	return filepath.Join(plat.Home, ".android", "avd")
}

func adb(serial string, timeout time.Duration, args ...string) plat.Result {
	path := adbPath()
	if path == "" {
		return plat.Result{Code: 127, Err: "adb is not installed"}
	}
	argv := []string{path}
	if serial != "" {
		argv = append(argv, "-s", serial)
	}
	return run(timeout, append(argv, args...)...)
}

// adbBytes is binary output (a screenshot), which plat.Run would read as text.
func adbBytes(serial string, timeout time.Duration, args ...string) ([]byte, error) {
	path := adbPath()
	if path == "" {
		return nil, errors.New("adb is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, append([]string{"-s", serial}, args...)...)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	plat.HideWindow(cmd)
	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return nil, errors.New("The device did not answer in time.")
	}
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return nil, err
		}
		return nil, errors.New(orText(strings.TrimSpace(strings.ToValidUTF8(errOut.String(), "\uFFFD")), "adb failed"))
	}
	return out.Bytes(), nil
}

func orText(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// cut is at most n characters of a text.
func cut(text string, n int) string {
	runes := []rune(text)
	if len(runes) <= n {
		return text
	}
	return string(runes[:n])
}

type acceleration struct {
	OK     bool
	Detail string
	Hint   *string
}

// hypervisor says whether this computer can run a fast (hardware-accelerated) emulator.
func hypervisor() acceleration {
	if plat.Mac {
		return acceleration{true, "macOS Hypervisor.framework", nil}
	}
	if plat.Linux {
		if !plat.Exists("/dev/kvm") {
			return acceleration{false, "No /dev/kvm: turn on virtualization (SVM / VT-x) in the BIOS and load the kvm module.", nil}
		}
		if kvm, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0); err == nil {
			_ = kvm.Close()
			return acceleration{true, "KVM (/dev/kvm usable)", nil}
		}
		return acceleration{false, "/dev/kvm exists but you can't use it: sudo usermod -aG kvm $USER, then sign in again.", nil}
	}
	emulator := emuPath()
	if emulator == "" {
		return acceleration{false, "Install the emulator first to check acceleration.", nil}
	}
	text := run(20*time.Second, emulator, "-accel-check").Text()
	ok := strings.Contains(strings.ToLower(text), "is installed and usable")
	detail := "emulator -accel-check gave no answer"
	if lines := splitLines(text); len(lines) > 0 {
		detail = lines[len(lines)-1]
	}
	var hint *string
	if !ok {
		words := "Turn on “Windows Hypervisor Platform” in Windows features (or install AEHD), and virtualization in the BIOS."
		hint = &words
	}
	return acceleration{ok, detail, hint}
}

// splitLines is Python's str.splitlines() for \n and \r\n.
func splitLines(text string) []string {
	if text == "" {
		return []string{}
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// Devices ----------------------------------------------------------------------------------------------------------

// Device is one line of `adb devices -l`.
type Device struct {
	Serial    string  `json:"serial"`
	State     string  `json:"state"`
	Kind      string  `json:"kind"`
	Model     string  `json:"model"`
	Product   string  `json:"product"`
	Device    string  `json:"device"`
	Transport string  `json:"transport"`
	Hint      *string `json:"hint"`
}

// ParseDevices reads `adb devices -l`: USB phones, phones over Wi-Fi and emulators, with their state.
func ParseDevices(text string) []Device {
	devices := []Device{}
	for _, line := range splitLines(text) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "List of devices") || strings.HasPrefix(line, "*") ||
			strings.HasPrefix(line, "adb server") || strings.HasPrefix(line, "error:") {
			continue
		}
		parts := strings.Fields(line)
		serial := parts[0]
		state, rest := "unknown", []string{}
		if strings.Contains(line, "no permissions") {
			state = "no permissions"
		} else if len(parts) > 1 {
			state, rest = parts[1], parts[2:]
		}
		fields := map[string]string{}
		for _, item := range rest {
			if key, value, ok := strings.Cut(item, ":"); ok {
				fields[key] = value
			}
		}
		kind := "usb"
		switch {
		case strings.HasPrefix(serial, "emulator-"):
			kind = "emulator"
		case strings.Contains(serial, ":") || strings.Contains(serial, "._adb-tls-connect.") || strings.Contains(serial, "._adb._tcp"):
			kind = "wifi"
		}
		var hint *string
		if words, ok := stateHints[state]; ok {
			hint = &words
		}
		devices = append(devices, Device{serial, state, kind, strings.ReplaceAll(fields["model"], "_", " "), fields["product"],
			fields["device"], fields["transport_id"], hint})
	}
	return devices
}

func devices() ([]Device, string) {
	result := adb("", 10*time.Second, "devices", "-l")
	if result.Code == 127 {
		return []Device{}, "adb is not installed"
	}
	if !result.OK() {
		return []Device{}, cut(result.Text(), 300)
	}
	return ParseDevices(result.Out), ""
}

const infoScript = "getprop ro.product.model; getprop ro.build.version.release; getprop ro.build.version.sdk; " +
	"getprop sys.boot_completed; getprop ro.product.cpu.abi; getprop ro.product.manufacturer; " +
	"dumpsys battery | grep -E '^ *level:'"

var batteryLevel = regexp.MustCompile(`level:\s*(\d+)`)

// ParseInfo reads the answer to infoScript.
func ParseInfo(text string) map[string]any {
	lines := []string{}
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r", ""), "\n") {
		lines = append(lines, strings.TrimSpace(line))
	}
	for len(lines) < 7 {
		lines = append(lines, "")
	}
	var battery any
	if match := batteryLevel.FindStringSubmatch(strings.Join(lines[6:], "\n")); match != nil {
		battery, _ = strconv.Atoi(match[1])
	}
	return map[string]any{"model": lines[0], "android": lines[1], "sdk": lines[2], "booted": lines[3] == "1", "abi": lines[4],
		"manufacturer": lines[5], "battery": battery}
}

func deviceInfo(serial string) map[string]any {
	if result := adb(serial, 8*time.Second, "shell", infoScript); result.OK() {
		return ParseInfo(result.Out)
	}
	return map[string]any{}
}

var reverseLine = regexp.MustCompile(`tcp:(\d+)\s+tcp:\d+`)

// ParseReverse reads `adb reverse --list`: the device-side ports that go to the laptop ("UsbFfs tcp:8081 tcp:8081").
func ParseReverse(text string) []int {
	ports := []int{}
	for _, line := range splitLines(text) {
		if match := reverseLine.FindStringSubmatch(line); match != nil {
			port, _ := strconv.Atoi(match[1])
			if !slices.Contains(ports, port) {
				ports = append(ports, port)
			}
		}
	}
	slices.Sort(ports)
	return ports
}

func reverseList(serial string) []int {
	if result := adb(serial, 6*time.Second, "reverse", "--list"); result.OK() {
		return ParseReverse(result.Out)
	}
	return []int{}
}

type tunnel struct {
	Port  int
	OK    bool
	Error string
}

// addTunnels: the phone reaches each port as its own localhost, over the cable (or Wi-Fi adb).
func addTunnels(serial string, ports []int) []tunnel {
	done := []tunnel{}
	for _, port := range ports {
		spec := fmt.Sprintf("tcp:%d", port)
		result := adb(serial, 8*time.Second, "reverse", spec, spec)
		failure := ""
		if !result.OK() {
			failure = cut(result.Text(), 200)
		}
		done = append(done, tunnel{port, result.OK(), failure})
	}
	return done
}

func removeTunnels(serial string, ports []int) {
	if ports == nil {
		adb(serial, 8*time.Second, "reverse", "--remove-all")
		return
	}
	for _, port := range ports {
		adb(serial, 8*time.Second, "reverse", "--remove", fmt.Sprintf("tcp:%d", port))
	}
}

func digits(text string) bool {
	if text == "" {
		return false
	}
	for _, c := range text {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func appPid(serial, appID string) string {
	if appID == "" {
		return ""
	}
	result := adb(serial, 6*time.Second, "shell", "pidof", appID)
	if fields := strings.Fields(result.Out); result.OK() && len(fields) > 0 && digits(fields[0]) {
		return fields[0]
	}
	return ""
}

func appInstalled(serial, appID string) bool {
	if appID == "" {
		return false
	}
	result := adb(serial, 8*time.Second, "shell", "pm", "path", appID)
	return result.OK() && strings.Contains(result.Out, "package:")
}

// openApp starts the app's launcher activity, whatever it is called (MainActivity is only Expo's and React
// Native's name).
func openApp(serial, appID string) plat.Result {
	return adb(serial, 15*time.Second, "shell", "monkey", "-p", appID, "-c", "android.intent.category.LAUNCHER", "1")
}

func stopApp(serial, appID string) plat.Result {
	return adb(serial, 8*time.Second, "shell", "am", "force-stop", appID)
}

// devMenu is KEYCODE_MENU: React Native's developer menu (Reload, Inspector…), same as shaking the phone.
func devMenu(serial string) plat.Result {
	return adb(serial, 6*time.Second, "shell", "input", "keyevent", "82")
}

func screenshot(serial string) ([]byte, error) {
	data, err := adbBytes(serial, 20*time.Second, "exec-out", "screencap", "-p")
	if err != nil {
		return nil, err
	}
	if !bytes.HasPrefix(data, []byte("\x89PNG")) {
		return nil, errors.New("The device sent no picture (is the screen on?).")
	}
	return data, nil
}

func dataURL(png []byte) string {
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
}

// picturesFolder is the user's Pictures folder (XDG on Linux), with a subfolder for screenshots taken from here.
func picturesFolder() string {
	base := filepath.Join(plat.Home, "Pictures")
	if plat.Linux && which("xdg-user-dir") != "" {
		if found := strings.TrimSpace(run(3*time.Second, "xdg-user-dir", "PICTURES").Out); found != "" && found != plat.Home {
			base = found
		}
	}
	return filepath.Join(base, "device-screenshots")
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9_.-]+`)

func saveScreenshot(serial, name string) (string, error) {
	folder := picturesFolder()
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return "", err
	}
	safe := orText(strings.Trim(unsafeName.ReplaceAllString(name, "-"), "-"), "device")
	path := filepath.Join(folder, safe+"-"+time.Now().Format("2006-01-02-150405")+".png")
	data, err := screenshot(serial)
	if err != nil {
		return "", err
	}
	return path, os.WriteFile(path, data, 0o644)
}

// logcatArgv: React Native apps get their JS log and crashes by tag, which keeps working when the app restarts.
// Others: the app's own process when it runs, else every warning.
func logcatArgv(serial, pid string, reactNative bool) []string {
	argv := []string{orText(adbPath(), "adb"), "-s", serial, "logcat", "-v", "time"}
	switch {
	case reactNative:
		return append(argv, "ReactNativeJS:V", "ReactNative:W", "Expo:V", "AndroidRuntime:E", "*:S")
	case pid != "":
		return append(argv, "--pid="+pid)
	}
	return append(argv, "*:W")
}

var (
	wlanAddress = regexp.MustCompile(`inet (\d+\.\d+\.\d+\.\d+)/`)
	wlanRoute   = regexp.MustCompile(`wlan\d.*src (\d+\.\d+\.\d+\.\d+)`)
)

func wifiIP(serial string) string {
	if match := wlanAddress.FindStringSubmatch(adb(serial, 6*time.Second, "shell", "ip", "-f", "inet", "addr", "show", "wlan0").Out); match != nil {
		return match[1]
	}
	if match := wlanRoute.FindStringSubmatch(adb(serial, 6*time.Second, "shell", "ip", "route").Out); match != nil {
		return match[1]
	}
	return ""
}

// wifiConnect is adb over Wi-Fi: the cable can go once this works. The phone and the laptop must be on the same
// network.
func wifiConnect(serial string) (string, error) {
	ip := wifiIP(serial)
	if ip == "" {
		return "", errors.New("The phone has no Wi-Fi address: turn Wi-Fi on, on the same network as this computer.")
	}
	if result := adb(serial, 10*time.Second, "tcpip", "5555"); !result.OK() {
		return "", errors.New(orText(cut(result.Text(), 300), "adb tcpip failed"))
	}
	time.Sleep(2 * time.Second)
	target := ip + ":5555"
	connected := adb("", 12*time.Second, "connect", target)
	if !strings.Contains(connected.Out, "connected") {
		return "", errors.New(orText(cut(connected.Text(), 300), "Could not connect to "+target))
	}
	return target, nil
}

// scrcpy -----------------------------------------------------------------------------------------------------------

func executable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && (plat.Windows || info.Mode()&0o111 != 0)
}

// scrcpyPath is scrcpy from the project's setting (a file or its folder), the panel's tools folder or PATH.
func scrcpyPath(extra string) string {
	name := "scrcpy" + exe()
	candidates := []string{}
	if extra != "" {
		if isFile(extra) {
			candidates = append(candidates, extra)
		} else {
			candidates = append(candidates, filepath.Join(extra, name))
		}
	}
	found, _ := filepath.Glob(filepath.Join(plat.Tools, "scrcpy*", name))
	slices.Sort(found)
	slices.Reverse(found)
	for _, candidate := range append(candidates, found...) {
		if executable(candidate) {
			return candidate
		}
	}
	return which("scrcpy")
}

func scrcpyArgv(path, serial, kind, mode, appID, title string) []string {
	argv := []string{path, "-s", serial, "--no-audio", "--window-title=" + title}
	if kind == "usb" {
		// Only works while the phone is powered over USB.
		argv = append(argv, "--stay-awake")
	}
	if mode == "app" && appID != "" {
		// The app alone on a second, virtual screen of the phone; the phone's own screen stays free.
		argv = append(argv, "--new-display", "--no-vd-system-decorations", "--start-app="+appID)
	}
	return argv
}

// scrcpyEnv: scrcpy brings its own adb; the SDK's keeps one adb server, so the tunnels stay up.
func scrcpyEnv() map[string]string {
	if path := adbPath(); path != "" {
		return map[string]string{"ADB": path}
	}
	return map[string]string{}
}

// scrcpyAsset is the release file for this computer: Linux x86_64 tarball, Windows 64-bit zip. macOS uses
// Homebrew.
func scrcpyAsset(assets []string) string {
	arch := strings.ToLower(machine())
	var pattern *regexp.Regexp
	switch {
	case plat.Linux && (arch == "x86_64" || arch == "amd64"):
		pattern = regexp.MustCompile(`^scrcpy-linux-x86_64-v[\d.]+\.tar\.gz$`)
	case plat.Windows && strings.Contains(arch, "arm"):
		pattern = regexp.MustCompile(`^scrcpy-winarm64-v[\d.]+\.zip$`)
	case plat.Windows:
		pattern = regexp.MustCompile(`^scrcpy-win64-v[\d.]+\.zip$`)
	default:
		return ""
	}
	for _, name := range assets {
		if pattern.MatchString(name) {
			return name
		}
	}
	return ""
}

func scrcpyInstallHint() string {
	switch {
	case plat.Mac:
		return "brew install scrcpy"
	case plat.Linux:
		return "Download it here (official release, checked), or sudo apt install scrcpy"
	}
	return "Download it here (official release, checked)."
}

// Emulators and AVDs -----------------------------------------------------------------------------------------------

var avdName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// ReadINI reads key=value lines.
func ReadINI(path string) map[string]string {
	values := map[string]string{}
	data, err := os.ReadFile(path)
	if err != nil {
		return values
	}
	for _, line := range strings.SplitAfter(strings.ToValidUTF8(string(data), "\uFFFD"), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if ok && !strings.HasPrefix(strings.TrimLeft(line, " \t"), "#") {
			values[strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
	}
	return values
}

type pair struct{ key, value string }

func writeINI(path string, values []pair) error {
	var out strings.Builder
	for _, p := range values {
		out.WriteString(p.key + "=" + p.value + "\n")
	}
	return os.WriteFile(path, []byte(out.String()), 0o644)
}

// AVD is one emulator, read from its files; the status adds whether it runs.
type AVD struct {
	Name        string   `json:"name"`
	Display     string   `json:"display"`
	Path        string   `json:"path"`
	API         string   `json:"api"`
	RAM         *int     `json:"ram"`
	Screen      string   `json:"screen"`
	Density     string   `json:"density"`
	Image       string   `json:"image"`
	Tag         string   `json:"tag"`
	ABI         string   `json:"abi"`
	PlayStore   bool     `json:"play_store"`
	OK          bool     `json:"ok"`
	Size        *int64   `json:"size"`
	Serial      *string  `json:"serial"`
	Job         bool     `json:"job"`
	RAMUsed     *int     `json:"ram_used"`
	MemoryNotes []string `json:"memory_notes"`
	Running     bool     `json:"running"`
	Booted      *bool    `json:"booted,omitempty"`
}

// listAVDs is every AVD in the AVD folder, read from its files (no avdmanager).
func listAVDs() []*AVD {
	home := avdHome()
	inis, _ := filepath.Glob(filepath.Join(home, "*.ini"))
	slices.Sort(inis)
	avds := []*AVD{}
	for _, ini := range inis {
		name := strings.TrimSuffix(filepath.Base(ini), ".ini")
		top := ReadINI(ini)
		folder := orText(top["path"], filepath.Join(home, name+".avd"))
		if !isDir(folder) && top["path.rel"] != "" {
			folder = filepath.Join(filepath.Dir(home), top["path.rel"])
		}
		config := ReadINI(filepath.Join(folder, "config.ini"))
		api := strings.ReplaceAll(orText(top["target"], config["target"]), "android-", "")
		var ram *int
		if size := strings.TrimRight(config["hw.ramSize"], "MmBb"); digits(size) {
			n, _ := strconv.Atoi(size)
			ram = &n
		}
		screen := ""
		if width, height := config["hw.lcd.width"], config["hw.lcd.height"]; width != "" && height != "" {
			screen = width + "×" + height
		}
		avds = append(avds, &AVD{Name: name, Display: orText(config["avd.ini.displayname"], strings.ReplaceAll(name, "_", " ")),
			Path: folder, API: api, RAM: ram, Screen: screen, Density: config["hw.lcd.density"], Image: config["image.sysdir.1"],
			Tag: config["tag.display"], ABI: config["abi.type"], PlayStore: config["PlayStore.enabled"] == "true", OK: isDir(folder),
			MemoryNotes: []string{}})
	}
	return avds
}

func emulatorName(serial string) string {
	result := adb(serial, 5*time.Second, "emu", "avd", "name")
	first := ""
	if result.OK() && strings.TrimSpace(result.Out) != "" {
		first = strings.TrimSpace(firstLine(strings.TrimSpace(result.Out)))
	}
	if first == "OK" {
		return ""
	}
	return first
}

func emulatorArgv(name string, light bool, ram int, cold, wipe bool) ([]string, error) {
	path := emuPath()
	if path == "" {
		return nil, errors.New("The Android emulator is not installed (sdkmanager --install emulator).")
	}
	argv := []string{path, "-avd", name, "-no-boot-anim", "-gpu", "auto"}
	switch {
	case light:
		if ram == 0 {
			ram = 2048
		}
		argv = append(argv, "-memory", strconv.Itoa(ram), "-cores", "2", "-no-audio")
	case ram != 0:
		argv = append(argv, "-memory", strconv.Itoa(ram))
	}
	if cold {
		argv = append(argv, "-no-snapshot-load")
	}
	if wipe {
		argv = append(argv, "-wipe-data")
	}
	return argv, nil
}

// emulatorMemoryCap: measured, a 2048 MB emulator uses about 3.5 GB (its RAM, qemu and the GPU). Above RAM + 2 GB
// it slows down, above RAM + 3.5 GB it is stopped, instead of the desktop.
func emulatorMemoryCap(ram int) [2]string {
	return [2]string{fmt.Sprintf("%dM", ram+2048), fmt.Sprintf("%dM", ram+3584)}
}

var (
	ramRaised    = regexp.MustCompile(`(?i)Increasing RAM size to (\d+)\s*MB`)
	ramSuggested = regexp.MustCompile(`(?i)Suggested minimum system RAM to run avd '([^']*)' is (\d+)\s*MiB \(available: (\d+)\s*MiB\)`)
)

const lowMemoryFreeMB = 5120

type emulatorLog struct {
	RAM, Suggested, Available *int
	Notes                     []string
}

// parseEmulatorLog reads what the emulator says about memory when it starts: an Android image may raise the RAM
// it was given (Android 16+ images run with 4 GB whatever -memory says) and warn that the computer has less than it
// would like.
func parseEmulatorLog(text string) emulatorLog {
	found := emulatorLog{Notes: []string{}}
	if match := ramRaised.FindStringSubmatch(text); match != nil {
		n, _ := strconv.Atoi(match[1])
		found.RAM = &n
		found.Notes = append(found.Notes, fmt.Sprintf("Runs with %d MB: this Android image raises the memory it was given.", n))
	}
	if match := ramSuggested.FindStringSubmatch(text); match != nil {
		suggested, _ := strconv.Atoi(match[2])
		available, _ := strconv.Atoi(match[3])
		found.Suggested, found.Available = &suggested, &available
		found.Notes = append(found.Notes, fmt.Sprintf("The emulator suggests a computer with %.0f GB of memory for this image; "+
			"this one has %.1f GB. It runs, but slower and with more swap.", float64(suggested)/1024, float64(available)/1024))
	}
	return found
}

func ramFile() string { return filepath.Join(plat.Cache, "emulator-ram.json") }

// rememberedRAM is the RAM each system image really ran with, learned from earlier starts: {image folder: MB}.
func rememberedRAM() map[string]any {
	data, err := os.ReadFile(ramFile())
	found := map[string]any{}
	if err != nil || json.Unmarshal(data, &found) != nil {
		return map[string]any{}
	}
	return found
}

func imageKey(image string) string {
	return strings.TrimRight(strings.ReplaceAll(image, `\`, "/"), "/")
}

func rememberRAM(image string, ram int) {
	if image == "" || ram == 0 {
		return
	}
	data := rememberedRAM()
	key := imageKey(image)
	if known, ok := data[key].(float64); ok && int(known) == ram {
		return
	}
	data[key] = ram
	if os.MkdirAll(plat.Cache, 0o755) == nil {
		if text, err := json.MarshalIndent(data, "", " "); err == nil {
			_ = os.WriteFile(ramFile(), text, 0o644)
		}
	}
}

func forcedRAM(image string) *int {
	if known, ok := rememberedRAM()[imageKey(image)].(float64); ok {
		n := int(known)
		return &n
	}
	return nil
}

func hostABI() string {
	if arch := strings.ToLower(machine()); arch == "arm64" || arch == "aarch64" {
		return "arm64-v8a"
	}
	return "x86_64"
}

// recommendedPackage is a light image: Android 15 with Google APIs but no Play Store, for this computer's CPU. It
// runs in 2 GB.
func recommendedPackage() string { return "system-images;android-35;google_apis;" + hostABI() }

func apiNumber(api string) float64 {
	head, _, _ := strings.Cut(api, "-")
	n, err := strconv.ParseFloat(strings.TrimSpace(head), 64)
	if err != nil || math.IsNaN(n) {
		return 0
	}
	return n
}

// Image is an installed system image.
type Image struct {
	Dir        string   `json:"dir"`
	Relative   string   `json:"relative"`
	API        string   `json:"api"`
	Tag        string   `json:"tag"`
	TagDisplay string   `json:"tag_display"`
	ABI        string   `json:"abi"`
	Package    string   `json:"package"`
	Label      string   `json:"label"`
	Light      bool     `json:"light"`
	ForcedRAM  *int     `json:"forced_ram"`
	Notes      []string `json:"notes"`
}

// notes says light or heavy, and why, for the New emulator list.
func (image *Image) notes() {
	api := apiNumber(image.API)
	forced := forcedRAM(image.Relative)
	raised := forced != nil && *forced > 2048
	image.Light = api >= 34 && api < 36 && image.Tag == "google_apis" && image.ABI == hostABI() && !raised
	image.ForcedRAM = forced
	image.Notes = []string{}
	if raised {
		image.Notes = append(image.Notes, fmt.Sprintf("runs with %d MB", *forced))
	} else if api >= 36 {
		image.Notes = append(image.Notes, "newer images may raise RAM to 4 GB")
	}
	if strings.Contains(image.Tag, "playstore") {
		image.Notes = append(image.Notes, "Play Store: heavier")
	}
	if family, _, _ := strings.Cut(hostABI(), "-"); image.ABI != hostABI() && !strings.HasPrefix(image.ABI, family) {
		image.Notes = append(image.Notes, "other CPU type: very slow")
	}
}

func systemImages() []Image {
	folders, _ := filepath.Glob(filepath.Join(sdk(), "system-images", "*", "*", "*"))
	slices.Sort(folders)
	images := []Image{}
	for _, folder := range folders {
		props := ReadINI(filepath.Join(folder, "source.properties"))
		if len(props) == 0 && !plat.Exists(filepath.Join(folder, "system.img")) {
			continue
		}
		parts := strings.Split(filepath.ToSlash(folder), "/")
		parts = parts[len(parts)-3:]
		tagDisplay := orText(props["SystemImage.TagDisplay"], parts[1])
		abi := orText(props["SystemImage.Abi"], parts[2])
		api := orText(props["AndroidVersion.ApiLevel"], strings.ReplaceAll(parts[0], "android-", ""))
		image := Image{Dir: folder, Relative: filepath.Join(append([]string{"system-images"}, parts...)...) + string(filepath.Separator),
			API: api, Tag: orText(props["SystemImage.TagId"], parts[1]), TagDisplay: tagDisplay, ABI: abi,
			Package: "system-images;" + strings.Join(parts, ";"), Label: fmt.Sprintf("Android API %s · %s · %s", api, tagDisplay, abi)}
		image.notes()
		images = append(images, image)
	}
	// Light ones first, then the newest.
	slices.SortStableFunc(images, func(a, b Image) int {
		if a.Light != b.Light {
			if a.Light {
				return -1
			}
			return 1
		}
		return -compareFloat(apiNumber(a.API), apiNumber(b.API))
	})
	return images
}

func compareFloat(a, b float64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// avdConfig is the two files avdmanager would write, with light defaults.
func avdConfig(name string, image Image, ram int, screen string) ([]pair, []pair) {
	found, ok := Screens.Get(screen)
	if !ok {
		found, _ = Screens.Get("phone")
	}
	size := found.(map[string]any)
	home := avdHome()
	target := "android-" + image.API
	top := []pair{{"avd.ini.encoding", "UTF-8"}, {"path", filepath.Join(home, name+".avd")},
		{"path.rel", "avd" + string(filepath.Separator) + name + ".avd"}, {"target", target}}
	play := "false"
	if strings.Contains(image.Tag, "playstore") {
		play = "true"
	}
	arch := image.ABI
	switch {
	case strings.HasPrefix(image.ABI, "arm64"):
		arch = "arm64"
	case image.ABI == "x86_64":
		arch = "x86_64"
	}
	config := []pair{
		{"AvdId", name}, {"avd.ini.displayname", strings.ReplaceAll(name, "_", " ")}, {"avd.ini.encoding", "UTF-8"},
		{"PlayStore.enabled", play}, {"abi.type", image.ABI}, {"hw.cpu.arch", arch}, {"hw.cpu.ncore", "2"},
		{"hw.ramSize", strconv.Itoa(ram)}, {"vm.heapSize", "256"}, {"hw.lcd.width", fmt.Sprint(size["width"])},
		{"hw.lcd.height", fmt.Sprint(size["height"])}, {"hw.lcd.density", fmt.Sprint(size["density"])},
		{"hw.gpu.enabled", "yes"}, {"hw.gpu.mode", "auto"}, {"hw.keyboard", "yes"}, {"hw.mainKeys", "no"}, {"hw.dPad", "no"},
		{"hw.trackBall", "no"}, {"hw.battery", "yes"}, {"hw.accelerometer", "yes"}, {"hw.gps", "yes"}, {"hw.audioInput", "no"},
		{"hw.camera.back", "emulated"}, {"hw.camera.front", "none"}, {"hw.sdCard", "no"}, {"hw.initialOrientation", "portrait"},
		{"disk.dataPartition.size", "6G"}, {"fastboot.forceColdBoot", "no"}, {"fastboot.forceFastBoot", "yes"},
		{"image.sysdir.1", image.Relative}, {"tag.id", image.Tag}, {"tag.ids", image.Tag},
		{"tag.display", image.TagDisplay}, {"tag.displaynames", image.TagDisplay}, {"target", target},
		{"showDeviceFrame", "no"}, {"runtime.network.latency", "none"}, {"runtime.network.speed", "full"},
	}
	return top, config
}

func sameFolder(a, b string) bool {
	if plat.Windows {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

func createAVD(name, imageDir string, ram int, screen string) (string, error) {
	if !avdName.MatchString(name) {
		return "", errors.New("Use letters, digits, dot, dash or underscore for the name (no spaces).")
	}
	home := avdHome()
	if plat.Exists(filepath.Join(home, name+".ini")) || plat.Exists(filepath.Join(home, name+".avd")) {
		return "", fmt.Errorf("An emulator called %s already exists.", name)
	}
	var image *Image
	for _, candidate := range systemImages() {
		if sameFolder(candidate.Dir, imageDir) {
			image = &candidate
			break
		}
	}
	if image == nil {
		return "", errors.New("That system image is not installed.")
	}
	if ram < 1024 || ram > 16384 {
		return "", errors.New("Memory must be between 1024 and 16384 MB.")
	}
	top, config := avdConfig(name, *image, ram, screen)
	if err := os.MkdirAll(home, 0o755); err != nil {
		return "", err
	}
	if err := os.Mkdir(filepath.Join(home, name+".avd"), 0o755); err != nil {
		return "", err
	}
	if err := writeINI(filepath.Join(home, name+".avd", "config.ini"), config); err != nil {
		return "", err
	}
	return name, writeINI(filepath.Join(home, name+".ini"), top)
}

func realPath(path string) string {
	if found, err := filepath.EvalSymlinks(path); err == nil {
		path = found
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	if plat.Windows {
		path = strings.ToLower(path)
	}
	return path
}

func deleteAVD(name string) error {
	home := avdHome()
	ini := filepath.Join(home, name+".ini")
	if !avdName.MatchString(name) || !plat.Exists(ini) {
		return fmt.Errorf("No emulator called %s.", name)
	}
	folder := orText(ReadINI(ini)["path"], filepath.Join(home, name+".avd"))
	// Only ever inside the AVD folder, whatever the .ini says.
	if isDir(folder) && strings.HasPrefix(realPath(folder), realPath(home)+string(filepath.Separator)) {
		if err := os.RemoveAll(folder); err != nil {
			return err
		}
	} else if own := filepath.Join(home, name+".avd"); isDir(own) {
		if err := os.RemoveAll(own); err != nil {
			return err
		}
	}
	return os.Remove(ini)
}
