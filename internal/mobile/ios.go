package mobile

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ahmedturbe/ervin-dev-tools/internal/api"
	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
)

// iPhone and iOS Simulator, as far as each system allows.
//
//   - macOS: the iOS Simulator through `xcrun simctl`. Apple ships the Simulator only inside Xcode, so Xcode must be
//     installed, but it never has to be opened: the panel boots, stops and opens apps in simulators by itself. Real
//     iPhones show through `xcrun devicectl` (Xcode 15+).
//   - Linux and Windows: no iOS Simulator exists there. A real iPhone works: it is found over USB with
//     libimobiledevice, its screen shows on the desktop through UxPlay (an AirPlay receiver: Control Centre →
//     Screen Mirroring), its log through idevicesyslog, and an Expo / React Native app loads its JS from this
//     computer's Metro over Wi-Fi. Building the iOS app itself needs a Mac or a cloud build (EAS Build).

const uxplayWindows = "https://github.com/FDH2/UxPlay#building-uxplay-on-microsoft-windows-using-msys2-with-the-mingw-64-compiler"

var (
	developerDir = defaultDeveloperDir
	xcodeApp     = func() bool { return isDir("/Applications/Xcode.app") }
)

type ready struct {
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

func xcodeReady() ready {
	if !plat.Mac {
		return ready{false, "The iOS Simulator exists only on macOS (Apple ships it inside Xcode)."}
	}
	if which("xcrun") == "" {
		return ready{false, "No xcrun: install Xcode (or at least: xcode-select --install)."}
	}
	if !run(8*time.Second, "xcrun", "--find", "simctl").OK() {
		return ready{false, "Xcode is not installed or not selected: install Xcode from the App Store once (it never has to be opened), " +
			"then sudo xcode-select -s /Applications/Xcode.app"}
	}
	return ready{true, "Xcode's simctl (Xcode stays closed)"}
}

var runtimeKey = regexp.MustCompile(`SimRuntime\.([A-Za-z]+)-([\d-]+)$`)

// runtimeLabel: com.apple.CoreSimulator.SimRuntime.iOS-18-2 → iOS 18.2
func runtimeLabel(key string) string {
	match := runtimeKey.FindStringSubmatch(key)
	if match == nil {
		return key
	}
	return match[1] + " " + strings.ReplaceAll(match[2], "-", ".")
}

func truthy(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return v != ""
	case float64:
		return v != 0
	case []any:
		return len(v) > 0
	case map[string]any:
		return len(v) > 0
	}
	return true
}

// or is Python's `a or b`.
func or(values ...any) any {
	for _, value := range values[:len(values)-1] {
		if truthy(value) {
			return value
		}
	}
	return values[len(values)-1]
}

func object(value any) map[string]any {
	if found, ok := value.(map[string]any); ok {
		return found
	}
	return map[string]any{}
}

func text(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	}
	return fmt.Sprint(value)
}

// ParseSimctl reads `xcrun simctl list devices -j`: every available simulator with its runtime and state.
func ParseSimctl(data string) []map[string]any {
	var found struct {
		Devices map[string][]map[string]any `json:"devices"`
	}
	simulators := []map[string]any{}
	if json.Unmarshal([]byte(data), &found) != nil {
		return simulators
	}
	runtimes := []string{}
	for runtime := range found.Devices {
		runtimes = append(runtimes, runtime)
	}
	slices.Sort(runtimes)
	for _, runtime := range runtimes {
		for _, item := range found.Devices[runtime] {
			if available, ok := item["isAvailable"].(bool); ok && !available {
				continue
			}
			simulators = append(simulators, map[string]any{"udid": item["udid"], "name": item["name"],
				"state": strings.ToLower(text(item["state"])), "runtime": runtimeLabel(runtime), "booted": item["state"] == "Booted"})
		}
	}
	slices.SortStableFunc(simulators, func(a, b map[string]any) int {
		if a["booted"] != b["booted"] {
			if a["booted"] == true {
				return -1
			}
			return 1
		}
		if c := strings.Compare(a["runtime"].(string), b["runtime"].(string)); c != 0 {
			return c
		}
		return strings.Compare(text(a["name"]), text(b["name"]))
	})
	return simulators
}

func simulators() []map[string]any {
	if !xcodeReady().OK {
		return []map[string]any{}
	}
	if result := run(20*time.Second, "xcrun", "simctl", "list", "devices", "-j"); result.OK() {
		return ParseSimctl(result.Out)
	}
	return []map[string]any{}
}

func simctl(timeout time.Duration, args ...string) plat.Result {
	return run(timeout, append([]string{"xcrun", "simctl"}, args...)...)
}

func boot(udid string) plat.Result {
	result := simctl(120*time.Second, "boot", udid)
	if result.OK() || strings.Contains(result.Text(), "current state: Booted") {
		openSimulatorApp()
		return plat.Result{Out: result.Out}
	}
	return result
}

func openSimulatorApp() { run(15*time.Second, "open", "-a", "Simulator") }

func simulatorScreenshot(udid string) ([]byte, error) {
	folder, err := os.MkdirTemp("", "edt-shot-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(folder)
	path := filepath.Join(folder, "shot.png")
	if result := simctl(30*time.Second, "io", udid, "screenshot", path); !result.OK() {
		return nil, errors.New(orText(cut(result.Text(), 300), "simctl screenshot failed"))
	}
	return os.ReadFile(path)
}

func deviceHint(device map[string]any) any {
	if !truthy(device["paired"]) {
		return "Unlock the iPhone, plug it in and tap Trust."
	}
	if device["developer_mode"] == "disabled" {
		return "Turn on Developer Mode: Settings → Privacy & Security → Developer Mode (the iPhone restarts)."
	}
	return nil
}

// ParseDevicectl reads `xcrun devicectl list devices --json-output`: iPhones and iPads paired with this Mac, by
// USB or Wi-Fi.
func ParseDevicectl(data string) []map[string]any {
	found := []map[string]any{}
	var parsed map[string]any
	if json.Unmarshal([]byte(data), &parsed) != nil {
		return found
	}
	list, _ := object(parsed["result"])["devices"].([]any)
	for _, entry := range list {
		device := object(entry)
		props, hardware := object(device["deviceProperties"]), object(device["hardwareProperties"])
		connection := object(device["connectionProperties"])
		if platform := text(hardware["platform"]); platform != "" && platform != "iOS" && platform != "iPadOS" {
			continue
		}
		item := map[string]any{"udid": or(hardware["udid"], device["identifier"]), "name": or(props["name"], hardware["marketingName"]),
			"model": or(hardware["marketingName"], orAny(hardware["productType"], "")), "ios": orAny(props["osVersionNumber"], ""),
			"connection": orAny(connection["transportType"], ""), "paired": connection["pairingState"] == "paired",
			"developer_mode": orAny(props["developerModeStatus"], ""), "available": connection["tunnelState"] != "unavailable"}
		item["hint"] = deviceHint(item)
		found = append(found, item)
	}
	return found
}

// orAny is Python's dict.get(key, default): the value when the key is there (even empty), else the default.
func orAny(value, fallback any) any {
	if value == nil {
		return fallback
	}
	return value
}

var xctraceLine = regexp.MustCompile(`^(.+?) \((\d+(?:\.\d+)*)\) \(([0-9A-Fa-f-]{20,})\)$`)

// ParseXctrace reads `xcrun xctrace list devices` (older Xcode): the "== Devices ==" part, real iPhones only.
func ParseXctrace(data string) []map[string]any {
	found := []map[string]any{}
	section := ""
	for _, line := range splitLines(data) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "==") {
			section = strings.ToLower(strings.Trim(line, "= "))
			continue
		}
		if match := xctraceLine.FindStringSubmatch(line); match != nil && strings.HasPrefix(section, "devices") {
			found = append(found, map[string]any{"udid": match[3], "name": match[1], "model": "", "ios": match[2], "connection": "",
				"paired": true, "developer_mode": "", "available": true, "hint": nil})
		}
	}
	return found
}

func macDevices() []map[string]any {
	if !xcodeReady().OK {
		return []map[string]any{}
	}
	if folder, err := os.MkdirTemp("", "edt-devices-"); err == nil {
		defer os.RemoveAll(folder)
		out := filepath.Join(folder, "devices.json")
		if result := run(20*time.Second, "xcrun", "devicectl", "list", "devices", "--json-output", out); result.OK() {
			if data, err := os.ReadFile(out); err == nil {
				return ParseDevicectl(string(data))
			}
		}
	}
	// Xcode before 15 has no devicectl.
	return ParseXctrace(run(30*time.Second, "xcrun", "xctrace", "list", "devices").Out)
}

// Building on a Mac and running on an iPhone or a simulator ---------------------------------------------------------

func defaultDeveloperDir() string {
	if which("xcode-select") == "" {
		return ""
	}
	return strings.TrimSpace(run(5*time.Second, "xcode-select", "-p").Out)
}

var developmentTeam = regexp.MustCompile(`DEVELOPMENT_TEAM\s*=\s*"?([A-Z0-9]{10})"?;`)

func signingTeam(iosDir string) string {
	projects, _ := filepath.Glob(filepath.Join(iosDir, "*.xcodeproj", "project.pbxproj"))
	for _, project := range projects {
		if data, err := os.ReadFile(project); err == nil {
			if match := developmentTeam.FindSubmatch(data); match != nil {
				return string(match[1])
			}
		}
	}
	return ""
}

func requirement(key, name string, ok bool, detail string, hint string) map[string]any {
	var shown any
	if !ok {
		shown = hint
	}
	return map[string]any{"key": key, "name": name, "ok": ok, "detail": detail, "hint": shown}
}

// requirements is what building for an iPhone needs, each with what to do when it's missing. Xcode must be
// installed, but it never has to be opened.
func requirements(framework, iosDir, team string) []map[string]any {
	found := []map[string]any{}
	if !plat.Mac {
		return found
	}
	path := developerDir()
	xcode := xcodeApp() || (strings.Contains(path, "Xcode") && strings.HasSuffix(path, "Developer"))
	found = append(found, requirement("xcode", "Xcode installed (stays closed)", xcode, path,
		"Install Xcode from the App Store once; it never has to be opened."))
	selected := path != "" && !strings.Contains(path, "CommandLineTools")
	found = append(found, requirement("xcode-select", "xcode-select points at Xcode", selected, path,
		"sudo xcode-select -s /Applications/Xcode.app/Contents/Developer"))
	if selected {
		version := run(20*time.Second, "xcodebuild", "-version")
		detail := ""
		if version.OK() && version.Out != "" {
			detail = firstLine(version.Out)
		}
		found = append(found, requirement("xcodebuild", "xcodebuild (license accepted)", version.OK(), detail,
			"sudo xcodebuild -license accept, then: xcodebuild -runFirstLaunch"))
	}
	if framework == "expo" || framework == "react-native" {
		pod := which("pod")
		hint := "brew install cocoapods"
		if framework == "expo" {
			hint = "Expo installs it on the first run:ios, or: brew install cocoapods"
		}
		found = append(found, requirement("cocoapods", "CocoaPods", pod != "", pod, hint))
	}
	if framework == "flutter" {
		flutter := which("flutter")
		found = append(found, requirement("flutter", "Flutter", flutter != "", flutter, "Install Flutter (brew install --cask flutter)."))
	}
	if team == "" {
		team = signingTeam(iosDir)
	}
	found = append(found, requirement("team", "Signing team (for a real iPhone)", team != "", team,
		"Add your Apple ID once in Xcode → Settings → Accounts (a free Apple ID works: its builds "+
			"run for 7 days) and pick it as the team; simulators need no team."))
	return found
}

// iosRunArgv builds, installs and opens the app on an iPhone or a simulator with the app's own tool. Its Metro is
// reused when one already runs, instead of a second one fighting over port 8081.
func iosRunArgv(framework string, runner []string, udid string, metroRunning bool) ([]string, error) {
	switch framework {
	case "expo":
		argv := append(slices.Clone(runner), "expo", "run:ios", "--device", udid)
		if metroRunning {
			argv = append(argv, "--no-bundler")
		}
		return argv, nil
	case "react-native":
		argv := append(slices.Clone(runner), "react-native", "run-ios", "--udid", udid)
		if metroRunning {
			argv = append(argv, "--no-packager")
		}
		return argv, nil
	case "flutter":
		return []string{orText(which("flutter"), "flutter"), "run", "-d", udid}, nil
	}
	return nil, fmt.Errorf("No iOS run command for %s", framework)
}

// container is the workspace (CocoaPods projects) or else the project to build.
func container(iosDir string) (string, string, error) {
	for _, kind := range [][2]string{{"-workspace", "*.xcworkspace"}, {"-project", "*.xcodeproj"}} {
		found, _ := filepath.Glob(filepath.Join(iosDir, kind[1]))
		slices.Sort(found)
		if len(found) > 0 {
			return kind[0], found[0], nil
		}
	}
	return "", "", fmt.Errorf("No .xcworkspace or .xcodeproj in %s", iosDir)
}

func firstScheme(flagName, path string) string {
	result := run(60*time.Second, "xcodebuild", "-list", "-json", flagName, path)
	var data map[string]any
	if json.Unmarshal([]byte(result.Out), &data) != nil {
		return ""
	}
	info := object(or(data["workspace"], data["project"]))
	schemes := []string{}
	if list, ok := info["schemes"].([]any); ok {
		for _, scheme := range list {
			schemes = append(schemes, text(scheme))
		}
	}
	name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if slices.Contains(schemes, name) {
		return name
	}
	if len(schemes) > 0 {
		return schemes[0]
	}
	return ""
}

func xcodebuildArgv(flagName, path, scheme, udid, derived string, simulator bool) []string {
	argv := []string{"xcodebuild", flagName, path, "-scheme", scheme, "-configuration", "Debug", "-destination", "id=" + udid,
		"-derivedDataPath", derived}
	if !simulator {
		// Lets Xcode make or renew the development certificate and profile for the signing team.
		argv = append(argv, "-allowProvisioningUpdates")
	}
	return append(argv, "build")
}

func builtApp(derived string, simulator bool) string {
	folder := "Debug-iphoneos"
	if simulator {
		folder = "Debug-iphonesimulator"
	}
	apps, _ := filepath.Glob(filepath.Join(derived, "Build", "Products", folder, "*.app"))
	newest, newestTime := "", time.Time{}
	for _, app := range apps {
		if info, err := os.Stat(app); err == nil && (newest == "" || info.ModTime().After(newestTime)) {
			newest, newestTime = app, info.ModTime()
		}
	}
	return newest
}

// bundleID is CFBundleIdentifier of a built app's Info.plist: XML read here, a binary plist through plutil.
func bundleID(app string) (string, error) {
	path := filepath.Join(app, "Info.plist")
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if bytes.HasPrefix(data, []byte("bplist")) {
		converted := run(10*time.Second, "plutil", "-convert", "xml1", "-o", "-", path)
		if !converted.OK() {
			return "", errors.New(orText(converted.Text(), "plutil could not read Info.plist"))
		}
		data = []byte(converted.Out)
	}
	return plistString(data, "CFBundleIdentifier"), nil
}

// plistString is a top-level string value of an XML plist.
func plistString(data []byte, key string) string {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	depth, lastKey, element := 0, "", ""
	for {
		token, err := decoder.Token()
		if err == io.EOF || err != nil {
			return ""
		}
		switch t := token.(type) {
		case xml.StartElement:
			depth++
			element = t.Name.Local
		case xml.EndElement:
			depth--
			if t.Name.Local != "key" {
				lastKey = ""
			}
			element = ""
		case xml.CharData:
			// <plist><dict><key>: the top dict's entries are at depth 3.
			if depth == 3 && element == "key" {
				lastKey = string(t)
			} else if depth == 3 && element == "string" && lastKey == key {
				return string(t)
			}
		}
	}
}

func installLaunchArgv(app, bundle, udid string, simulator bool) [][]string {
	if simulator {
		return [][]string{{"xcrun", "simctl", "install", udid, app}, {"xcrun", "simctl", "launch", udid, bundle}}
	}
	return [][]string{{"xcrun", "devicectl", "device", "install", "app", "--device", udid, app},
		{"xcrun", "devicectl", "device", "process", "launch", "--device", udid, bundle}}
}

// buildNative builds a native Xcode app with xcodebuild, then installs and opens it with devicectl (iPhone) or
// simctl (simulator).
func buildNative(iosDir, udid string, simulator bool, derived, scheme string) (int, error) {
	flagName, path, err := container(iosDir)
	if err != nil {
		return 1, err
	}
	if scheme == "" {
		scheme = firstScheme(flagName, path)
	}
	if scheme == "" {
		say(`No scheme found: set "ios_scheme" under "mobile" in the project's settings file.`)
		return 1, nil
	}
	argv := xcodebuildArgv(flagName, path, scheme, udid, derived, simulator)
	say("== %s", strings.Join(argv, " "))
	if code := call(argv, "", nil); code != 0 {
		return code, nil
	}
	app := builtApp(derived, simulator)
	if app == "" {
		say("Built, but no .app was found in the build folder.")
		return 1, nil
	}
	bundle, err := bundleID(app)
	if err != nil {
		return 1, err
	}
	for _, step := range installLaunchArgv(app, bundle, udid, simulator) {
		say("== %s", strings.Join(step, " "))
		if code := call(step, "", nil); code != 0 {
			return code, nil
		}
	}
	where := "iPhone"
	if simulator {
		where = "simulator"
	}
	say("%s is running on the %s.", bundle, where)
	return 0, nil
}

// Real iPhones with libimobiledevice (Linux, Windows; also works on macOS) -----------------------------------------

func ideviceTools() bool { return which("idevice_id") != "" && which("ideviceinfo") != "" }

// usbIPhones are iPhones and iPads on USB. An untrusted one shows with a hint instead of its details.
func usbIPhones() []map[string]any {
	phones := []map[string]any{}
	if !ideviceTools() {
		return phones
	}
	for _, line := range splitLines(run(8*time.Second, "idevice_id", "-l").Out) {
		udid := strings.TrimSpace(line)
		if udid == "" {
			continue
		}
		values := map[string]string{}
		for _, line := range splitLines(run(8*time.Second, "ideviceinfo", "-u", udid, "-s").Out) {
			if key, value, ok := strings.Cut(line, ": "); ok {
				values[key] = value
			}
		}
		details := run(8*time.Second, "ideviceinfo", "-u", udid, "-k", "DeviceName")
		trusted := details.OK() && strings.TrimSpace(details.Out) != ""
		name := orText(values["DeviceName"], "iPhone")
		if _, ok := values["DeviceName"]; ok {
			name = values["DeviceName"]
		}
		var hint any = "Unlock the iPhone and tap Trust (or run idevicepair pair)."
		if trusted {
			name, hint = strings.TrimSpace(details.Out), nil
		}
		phones = append(phones, map[string]any{"udid": udid, "name": name, "model": values["ProductType"], "ios": values["ProductVersion"],
			"trusted": trusted, "hint": hint})
	}
	return phones
}

func uxplayPath() string { return which("uxplay") }

// receiverName is the name the iPhone's Screen Mirroring list shows: this computer's own name.
func receiverName() string {
	host, _ := os.Hostname()
	name, _, _ := strings.Cut(host, ".")
	return cut(orText(name, "This computer"), 40)
}

func uxplayArgv(name string) []string {
	// -nh: the name without "@hostname", so it's easy to find in the iPhone's Screen Mirroring list.
	return []string{orText(uxplayPath(), "uxplay"), "-n", orText(name, receiverName()), "-nh"}
}

func uxplayHint() string {
	switch {
	case plat.Linux:
		return fmt.Sprintf("sudo apt install uxplay (Debian, Ubuntu, Mint) — then the iPhone's Screen Mirroring shows “%s”.", receiverName())
	case plat.Windows:
		return "Build or download UxPlay for Windows and install Bonjour: " + uxplayWindows
	}
	return "On a Mac, use QuickTime (File → New Movie Recording → iPhone) or the Simulator."
}

func syslogArgv(udid, process string) []string {
	argv := []string{orText(which("idevicesyslog"), "idevicesyslog"), "-u", udid}
	if process != "" {
		argv = append(argv, "-p", process)
	}
	return argv
}

func ideviceHint() string {
	switch {
	case plat.Linux:
		return "sudo apt install libimobiledevice-utils usbmuxd"
	case plat.Mac:
		return "brew install libimobiledevice (optional: Xcode already sees iPhones)"
	}
	return "Install Apple Devices (or iTunes) for the USB driver, then a libimobiledevice build for Windows."
}

// iosCommand is `edt ios build-native --dir DIR --udid ID --derived DIR [--scheme NAME] [--simulator]`.
func iosCommand(args []string) int {
	if len(args) == 0 || args[0] != "build-native" {
		fmt.Fprintln(os.Stderr, "edt ios: build-native")
		return 2
	}
	flags := flag.NewFlagSet("edt ios build-native", flag.ContinueOnError)
	dir := flags.String("dir", "", "")
	udid := flags.String("udid", "", "")
	derived := flags.String("derived", "", "")
	scheme := flags.String("scheme", "", "")
	simulator := flags.Bool("simulator", false, "")
	if err := flags.Parse(args[1:]); err != nil || *dir == "" || *udid == "" || *derived == "" {
		return 2
	}
	code, err := buildNative(*dir, *udid, *simulator, *derived, *scheme)
	if err != nil {
		say("Stopped: %s", err)
		return 1
	}
	return code
}

func init() { api.Command("ios", iosCommand) }
