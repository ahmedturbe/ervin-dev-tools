package mobile

import (
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ahmedturbe/ervin-dev-tools/internal/api"
	"github.com/ahmedturbe/ervin-dev-tools/internal/compose"
	"github.com/ahmedturbe/ervin-dev-tools/internal/config"
	"github.com/ahmedturbe/ervin-dev-tools/internal/detect"
	"github.com/ahmedturbe/ervin-dev-tools/internal/jobs"
	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
)

// The Phone & emulator page: Android phones and emulators over adb, Metro, the debug build, the project's own phone
// scripts (.edt.json "mobile"), iPhones and the iOS Simulator, and the tools all of that needs. Long things (Metro,
// an emulator, scrcpy, a build, a download, logcat) run as project jobs, so they show in the log drawer; Metro,
// emulators and screen windows keep running when the panel closes, logcat and syslog stop with it.

var (
	packageName = regexp.MustCompile(`^(system-images;android-[\w.-]+;[\w-]+;[\w-]+|emulator|platform-tools|platforms;android-[\w.-]+|build-tools;[\d.]+(-rc\d+)?)$`)
	serialChars = regexp.MustCompile(`^[\w.:\-\[\]%]+$`)
	udidChars   = regexp.MustCompile(`^[A-Za-z0-9-]+$`)
	urlScheme   = regexp.MustCompile(`^[a-z][a-z0-9+.-]*://`)
	smtpPorts   = []int{25, 465, 587, 1025, 2525}
)

// Hooks for tests.
var (
	lightMode      = func() bool { return config.Load().LightMode }
	metroRunning   = defaultMetroRunning
	publishedPorts = compose.PublishedPorts
	composePs      = compose.Ps
	self           = plat.Executable
	openTerminal   = plat.OpenTerminal
	checkXcode     = xcodeReady
	needs          = requirements
)

// work is what the page needs from a project; tests give a stand-in.
type work interface {
	Facts() detect.Facts
	Section(name string) map[string]any
	ComposeDirs() []string
	Resolve(path string) string
}

type jobRunner interface {
	Start(key string, argv []string, title string, opts jobs.Options) (jobs.Job, error)
	Stop(key string, wait bool) bool
	Running(key string) bool
	Get(key string) *jobs.Job
}

type site struct {
	work
	id   string
	jobs jobRunner
}

func siteOf(r *api.Request) (*site, error) {
	p, err := r.Project()
	if err != nil {
		return nil, err
	}
	return &site{p, p.ID, p.Jobs}, nil
}

// A slow answer (tool versions, the emulator's AVD name) kept for a while ------------------------------------------

type cacheEntry struct {
	at    time.Time
	value any
}

var (
	cacheLock sync.Mutex
	cache     = map[string]cacheEntry{}
)

func cached[T any](key string, ttl time.Duration, make func() T) T {
	cacheLock.Lock()
	hit, ok := cache[key]
	cacheLock.Unlock()
	if ok && time.Since(hit.at) < ttl {
		return hit.value.(T)
	}
	value := make()
	cacheLock.Lock()
	cache[key] = cacheEntry{time.Now(), value}
	cacheLock.Unlock()
	return value
}

func forget(prefix string) {
	cacheLock.Lock()
	defer cacheLock.Unlock()
	for key := range cache {
		if strings.HasPrefix(key, prefix) {
			delete(cache, key)
		}
	}
}

// avdOf is the AVD an emulator serial runs; kept once known (it can't change), asked again while still empty.
func avdOf(serial string) string {
	cacheLock.Lock()
	hit := cache["avd:"+serial]
	cacheLock.Unlock()
	if name, _ := hit.value.(string); name != "" {
		return name
	}
	name := emulatorName(serial)
	cacheLock.Lock()
	cache["avd:"+serial] = cacheEntry{time.Now(), name}
	cacheLock.Unlock()
	return name
}

// The project's apps and settings ----------------------------------------------------------------------------------

func settings(s work) map[string]any { return s.Section("mobile") }

func setting(s work, key string) string { return text(settings(s)[key]) }

func apps(s work) []detect.Mobile { return s.Facts().Mobile }

func pickApp(s work, rel string) *detect.Mobile {
	found := apps(s)
	if rel != "" {
		for i := range found {
			if found[i].Rel == rel {
				return &found[i]
			}
		}
	}
	for i := range found {
		if (found[i].Framework == "expo" || found[i].Framework == "react-native") && found[i].AndroidID != "" {
			return &found[i]
		}
	}
	if len(found) > 0 {
		return &found[0]
	}
	return nil
}

func appID(s work, app *detect.Mobile) string {
	if own := setting(s, "app_id"); own != "" {
		return own
	}
	if app != nil {
		return app.AndroidID
	}
	return ""
}

func reactNative(app *detect.Mobile) bool {
	return app != nil && (app.Framework == "expo" || app.Framework == "react-native")
}

func managerOf(s work, app *detect.Mobile) string {
	for _, pkg := range s.Facts().Node {
		if sameFolder(pkg.Dir.Dir, app.Dir.Dir) {
			return pkg.Manager
		}
	}
	return "npm"
}

// runner is how to run a package's own CLI (expo, react-native) with its package manager.
func runner(manager string) []string {
	switch manager {
	case "bun":
		found := orText(which("bunx"), which("bun"))
		switch {
		case found != "" && strings.HasPrefix(filepath.Base(found), "bunx"):
			return []string{found}
		case found != "":
			return []string{found, "x"}
		}
		return []string{"bunx"}
	case "pnpm":
		return []string{orText(which("pnpm"), "pnpm"), "exec"}
	case "yarn":
		return []string{orText(which("yarn"), "yarn")}
	}
	return []string{orText(which("npx"), "npx")}
}

func portOf(value any) (int, bool) {
	switch v := value.(type) {
	case float64:
		return int(v), true
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(v))
		return n, err == nil
	}
	return 0, false
}

type portLabel struct {
	Port  int    `json:"port"`
	Label string `json:"label"`
}

// tunnelPorts are the ports the phone reaches as its own localhost: the project's list, else Metro and what the
// stacks publish.
func tunnelPorts(s work) []portLabel {
	known := map[int]string{8081: "Metro"}
	published := publishedPorts(s.ComposeDirs(), false)
	for _, item := range published {
		if _, ok := known[item.Port]; !ok {
			known[item.Port] = item.Service
		}
	}
	ports := []portLabel{}
	if own, ok := settings(s)["tunnels"].([]any); ok && len(own) > 0 {
		for _, value := range own {
			if port, ok := portOf(value); ok {
				ports = append(ports, portLabel{port, known[port]})
			}
		}
		return ports
	}
	for _, app := range apps(s) {
		if app.Framework == "expo" || app.Framework == "react-native" {
			ports = append(ports, portLabel{8081, "Metro"})
			break
		}
	}
	for _, item := range published {
		// Ports under 1024 can't be opened on the phone's side, and mail-sending ports are of no use to an app.
		if item.Port < 1024 || slices.Contains(smtpPorts, item.Port) {
			continue
		}
		if !slices.ContainsFunc(ports, func(p portLabel) bool { return p.Port == item.Port }) {
			ports = append(ports, portLabel{item.Port, item.Service})
		}
	}
	return ports
}

func portNumbers(ports []portLabel) []int {
	numbers := []int{}
	for _, p := range ports {
		numbers = append(numbers, p.Port)
	}
	return numbers
}

func joinPorts(ports []int) string {
	words := []string{}
	for _, port := range ports {
		words = append(words, strconv.Itoa(port))
	}
	return strings.Join(words, ", ")
}

func metroURL(s work) string {
	return orText(setting(s, "metro_status"), "http://localhost:8081/status")
}

func defaultMetroRunning(s work) bool {
	response, err := (&http.Client{Timeout: time.Second}).Get(metroURL(s))
	if err != nil {
		return false
	}
	defer response.Body.Close()
	head, _ := io.ReadAll(io.LimitReader(response.Body, 200))
	return strings.Contains(string(head), "packager-status:running")
}

func scriptArgv(path string) ([]string, error) {
	if plat.Windows && strings.HasSuffix(path, ".sh") {
		bash := which("bash")
		if bash == "" {
			return nil, api.Fail("This project's phone script is a bash script; on Windows it needs Git Bash or WSL.")
		}
		return []string{bash, path}, nil
	}
	return []string{path}, nil
}

func jobView(s *site, key string) any {
	job := s.jobs.Get(key)
	if job == nil {
		return nil
	}
	return api.M{"key": key, "running": job.Running, "url": job.URL}
}

func start(s *site, key string, argv []string, title string, opts jobs.Options) (jobs.Job, error) {
	job, err := s.jobs.Start(key, argv, title, opts)
	if err != nil {
		return job, api.Fail("%s", err.Error())
	}
	return job, nil
}

func capOf(capped bool, high, most string) *[2]string {
	if !capped {
		return nil
	}
	return &[2]string{high, most}
}

// Reading ----------------------------------------------------------------------------------------------------------

func deviceState(s *site, device Device, wanted string, avdNames map[string]string) api.M {
	item := api.M{"serial": device.Serial, "state": device.State, "kind": device.Kind, "model": device.Model, "product": device.Product,
		"device": device.Device, "transport": device.Transport, "hint": device.Hint}
	if device.State != "device" {
		return item
	}
	serial := device.Serial
	for key, value := range deviceInfo(serial) {
		item[key] = value
	}
	if device.Kind == "emulator" {
		item["avd"] = orText(avdNames[serial], avdOf(serial))
	}
	item["tunnels"] = reverseList(serial)
	if wanted != "" {
		pid := appPid(serial, wanted)
		installed := pid != "" || cached("installed:"+serial+":"+wanted, 15*time.Second, func() bool { return appInstalled(serial, wanted) })
		item["app"] = api.M{"id": wanted, "running": pid != "", "pid": nullable(pid), "installed": installed}
	}
	views := api.M{}
	for _, name := range []string{"logcat", "screen", "install", "build", "app_screen"} {
		views[name] = jobView(s, "mobile:"+name+":"+serial)
	}
	item["jobs"] = views
	return item
}

// emulatorMemory is what the emulator's own log said about memory at its last start, in plain words; the RAM an
// image really runs with is remembered, so the next start (and New emulator) can warn before it happens.
func emulatorMemory(job *jobs.Job, avd *AVD) {
	avd.RAMUsed, avd.MemoryNotes = nil, []string{}
	if job != nil && job.Log != "" {
		if file, err := os.Open(job.Log); err == nil {
			head, _ := io.ReadAll(io.LimitReader(file, 256*1024))
			file.Close()
			said := parseEmulatorLog(strings.ToValidUTF8(string(head), "�"))
			if said.RAM != nil {
				rememberRAM(avd.Image, *said.RAM)
			}
			avd.RAMUsed, avd.MemoryNotes = said.RAM, said.Notes
		}
	}
	if avd.RAMUsed == nil {
		avd.RAMUsed = forcedRAM(avd.Image)
	}
}

func firstOutLine(result plat.Result) string { return firstLine(result.Out) }

func toolsStatus(refresh bool, scrcpySetting string) []api.M {
	key := "tools:" + scrcpySetting
	if refresh {
		forget(key)
	}
	return cached(key, 60*time.Second, func() []api.M {
		found := []api.M{}
		hint := func(ok bool, words string) any {
			if ok {
				return nil
			}
			return words
		}
		adbTool := adbPath()
		adbHint := "Download Android platform-tools (developer.android.com/tools/releases/platform-tools)"
		if plat.Linux {
			adbHint += ", or sudo apt install adb"
		} else if plat.Mac {
			adbHint += ", or brew install android-platform-tools"
		}
		detail := ""
		if adbTool != "" {
			detail = firstOutLine(run(6*time.Second, adbTool, "version"))
		}
		found = append(found, api.M{"key": "adb", "name": "adb (platform-tools)", "ok": adbTool != "", "detail": detail, "hint": hint(adbTool != "", adbHint)})
		emulator := emuPath()
		detail = ""
		if emulator != "" {
			detail = firstOutLine(run(10*time.Second, emulator, "-version"))
		}
		found = append(found, api.M{"key": "emulator", "name": "Android emulator", "ok": emulator != "", "detail": detail,
			"hint": hint(emulator != "", "With the command-line tools: Install → emulator (below).")})
		sdkmanager := sdkmanagerPath()
		label := "Download"
		if sdkmanager != "" {
			label = "Update"
		}
		found = append(found, api.M{"key": "cmdline-tools", "name": "SDK command-line tools", "ok": sdkmanager != "", "detail": sdkmanager,
			"hint":   hint(sdkmanager != "", "sdkmanager and avdmanager, to install and update SDK parts without Android Studio."),
			"action": "get-cmdline-tools", "action_label": label})
		java := javaPath()
		detail = ""
		if java != "" {
			detail = firstLine(run(8*time.Second, java, "-version").Text())
		}
		javaHint := "Install Temurin 21 (adoptium.net)"
		if plat.Linux {
			javaHint = "sudo apt install openjdk-21-jdk-headless"
		} else if plat.Mac {
			javaHint = "brew install openjdk@21"
		}
		found = append(found, api.M{"key": "java", "name": "Java (for Gradle and sdkmanager)", "ok": java != "", "detail": detail, "hint": hint(java != "", javaHint)})
		scrcpy := scrcpyPath(scrcpySetting)
		downloadable := scrcpyAsset([]string{"scrcpy-linux-x86_64-v1.0.tar.gz", "scrcpy-win64-v1.0.zip", "scrcpy-winarm64-v1.0.zip"}) != ""
		detail, label = "", "Download"
		if scrcpy != "" {
			env := os.Environ()
			for name, value := range scrcpyEnv() {
				env = append(env, name+"="+value)
			}
			detail = firstOutLine(runCommand(plat.Cmd{Argv: []string{scrcpy, "--version"}, Timeout: 6 * time.Second, Env: env}))
			label = "Update"
		}
		var action any
		if downloadable {
			action = "get-scrcpy"
		}
		found = append(found, api.M{"key": "scrcpy", "name": "scrcpy (phone screen on the desktop)", "ok": scrcpy != "", "detail": detail,
			"hint": hint(scrcpy != "", scrcpyInstallHint()), "action": action, "action_label": label})
		accel := hypervisor()
		found = append(found, api.M{"key": "hypervisor", "name": "Emulator acceleration", "ok": accel.OK, "detail": accel.Detail, "hint": accel.Hint})
		if plat.Mac {
			xcode := xcodeReady()
			found = append(found, api.M{"key": "xcode", "name": "iOS Simulator (Xcode installed, stays closed)", "ok": xcode.OK,
				"detail": xcode.Detail, "hint": hint(xcode.OK, xcode.Detail)})
		} else {
			idevice := ideviceTools()
			found = append(found, api.M{"key": "idevice", "name": "libimobiledevice (iPhone on USB)", "ok": idevice, "detail": "",
				"hint": hint(idevice, ideviceHint())})
			uxplay := uxplayPath()
			found = append(found, api.M{"key": "uxplay", "name": "UxPlay (iPhone screen on the desktop)", "ok": uxplay != "", "detail": uxplay,
				"hint": hint(uxplay != "", uxplayHint())})
		}
		return found
	})
}

func iosState(s *site) api.M {
	var app *detect.Mobile
	for _, candidate := range apps(s) {
		if slices.Contains([]string{"expo", "react-native", "flutter", "ios"}, candidate.Framework) {
			app = &candidate
			break
		}
	}
	ip := lanIP()
	bundle, urls := "", []string{}
	if app != nil {
		bundle = app.IOSBundle
	}
	if ip != "" && reactNative(app) {
		urls = []string{"exp://" + ip + ":8081", "http://" + ip + ":8081"}
	}
	state := api.M{"mac": plat.Mac, "lan_ip": nullable(ip), "bundle": bundle, "metro_urls": urls, "receiver": receiverName()}
	if plat.Mac {
		state["xcode"] = xcodeReady()
		sims := cached("simulators", 3*time.Second, simulators)
		devices := cached("devicectl", 15*time.Second, macDevices)
		var framework any
		iosDir := ""
		if app != nil {
			framework = app.Framework
			if app.IOSDir != nil {
				iosDir = *app.IOSDir
			}
		}
		frameworkName := text(framework)
		state["simulators"], state["devices"], state["framework"] = sims, devices, framework
		state["requirements"] = cached(fmt.Sprintf("ios-requirements:%s:%s", frameworkName, iosDir), 60*time.Second, func() []map[string]any {
			return requirements(frameworkName, iosDir, setting(s, "ios_team"))
		})
		builds := api.M{}
		for _, device := range append(slices.Clone(devices), sims...) {
			udid := text(device["udid"])
			builds[udid] = jobView(s, "mobile:ios-build:"+udid)
		}
		state["build_jobs"] = builds
		return state
	}
	phones := usbIPhones()
	for _, phone := range phones {
		phone["syslog_job"] = jobView(s, "mobile:syslog:"+text(phone["udid"]))
	}
	state["iphones"], state["uxplay"], state["uxplay_hint"] = phones, uxplayPath() != "", uxplayHint()
	state["idevice"], state["idevice_hint"], state["mirror_job"] = ideviceTools(), ideviceHint(), jobView(s, "mobile:uxplay")
	return state
}

func apkEntry(base, path string, info fs.FileInfo) api.M {
	name, err := filepath.Rel(base, path)
	if err != nil {
		name = path
	}
	return api.M{"path": path, "name": filepath.ToSlash(name), "size": info.Size(),
		"modified": float64(info.ModTime().UnixNano()) / 1e9}
}

func apkFiles(s *site, projectPath string) []api.M {
	found := []api.M{}
	for _, app := range apps(s) {
		base := ""
		if app.AndroidDir != nil {
			base = *app.AndroidDir
		} else if app.Framework == "android" {
			base = app.Dir.Dir
		}
		if base == "" {
			continue
		}
		root := filepath.Join(base, "app", "build", "outputs", "apk")
		_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if entry.IsDir() && path != root && strings.HasPrefix(entry.Name(), ".") {
				return filepath.SkipDir
			}
			if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".apk") && !strings.HasPrefix(entry.Name(), ".") {
				if info, err := entry.Info(); err == nil {
					found = append(found, apkEntry(projectPath, path, info))
				}
			}
			return nil
		})
	}
	if own, ok := settings(s)["apks"].([]any); ok {
		for _, path := range own {
			full := s.Resolve(text(path))
			if info, err := os.Stat(full); full != "" && err == nil && info.Mode().IsRegular() {
				found = append(found, apkEntry(projectPath, full, info))
			}
		}
	}
	slices.SortStableFunc(found, func(a, b api.M) int { return compareFloat(b["modified"].(float64), a["modified"].(float64)) })
	return found
}

func status(s *site, r *api.Request, projectPath string) any {
	own := settings(s)
	app := pickApp(s, r.Str("app"))
	wanted := appID(s, app)
	found, problem := devices()
	avds := listAVDs()
	avdNames := map[string]string{}
	running := map[string]string{}
	for _, device := range found {
		if device.Kind == "emulator" && device.State == "device" {
			name := avdOf(device.Serial)
			avdNames[device.Serial] = name
			if name != "" {
				running[name] = device.Serial
			}
		}
	}
	for _, avd := range avds {
		if serial, ok := running[avd.Name]; ok {
			avd.Serial = &serial
		}
		job := s.jobs.Get("mobile:emulator:" + avd.Name)
		avd.Job = job != nil && job.Running
		emulatorMemory(job, avd)
		avd.Running = avd.Serial != nil || avd.Job
		if avd.Serial != nil {
			booted := strings.TrimSpace(adb(*avd.Serial, 5*time.Second, "shell", "getprop", "sys.boot_completed").Out) == "1"
			avd.Booted = &booted
		}
	}
	states := []api.M{}
	for _, device := range found {
		states = append(states, deviceState(s, device, wanted, avdNames))
	}
	appList := []api.M{}
	for _, a := range apps(s) {
		appList = append(appList, api.M{"rel": a.Rel, "dir": a.Dir.Dir, "framework": a.Framework, "name": a.Name, "android_id": a.AndroidID,
			"ios_bundle": a.IOSBundle, "has_android_dir": a.AndroidDir != nil && *a.AndroidDir != ""})
	}
	var rel, framework any
	if app != nil {
		rel, framework = app.Rel, app.Framework
	}
	return api.M{
		"android": api.M{"adb": nullable(adbPath()), "error": problem, "devices": states},
		"apps":    appList, "app": rel, "app_id": wanted,
		"tunnel_ports": tunnelPorts(s),
		"metro":        api.M{"running": metroRunning(s), "job": jobView(s, "mobile:metro"), "status_url": metroURL(s), "framework": framework},
		"overrides": api.M{"connect": truthy(own["connect"]), "disconnect": truthy(own["disconnect"]),
			"builtin": !truthy(own["connect"]) && reactNative(app), "needs_service": own["needs_service"],
			"connect_job": jobView(s, "mobile:connect"), "disconnect_job": jobView(s, "mobile:disconnect")},
		"emulators": api.M{"emulator": nullable(emuPath()), "avds": avds, "images": systemImages(), "screens": Screens,
			"avd_home": avdHome(), "sdkmanager": sdkmanagerPath() != "", "recommended_package": recommendedPackage()},
		"memory":     memory(),
		"ios":        iosState(s),
		"tools":      toolsStatus(false, s.Resolve(setting(s, "scrcpy"))),
		"apks":       apkFiles(s, projectPath),
		"light_mode": lightMode(),
		"platform":   plat.System,
	}
}

// Android actions --------------------------------------------------------------------------------------------------

func serialOf(r *api.Request) (string, error) {
	serial, err := r.Need("serial")
	if err != nil {
		return "", err
	}
	if !serialChars.MatchString(serial) {
		return "", api.Fail("That is not a device serial.")
	}
	return serial, nil
}

// optionalSerial is the serial when one was given.
func optionalSerial(r *api.Request) (string, error) {
	if !r.Bool("serial") {
		return "", nil
	}
	return serialOf(r)
}

func check(result plat.Result, what string) error {
	if !result.OK() {
		return api.Fail("%s: %s", what, orText(cut(result.Text(), 300), "adb failed"))
	}
	return nil
}

func failedTunnels(done []tunnel) error {
	failed := []string{}
	for _, d := range done {
		if !d.OK {
			failed = append(failed, fmt.Sprintf("%d: %s", d.Port, d.Error))
		}
	}
	if len(failed) > 0 {
		return api.Fail("Some tunnels failed: %s", strings.Join(failed, "; "))
	}
	return nil
}

func tunnels(s *site, r *api.Request) (any, error) {
	serial, err := serialOf(r)
	if err != nil {
		return nil, err
	}
	ports := portNumbers(tunnelPorts(s))
	if !r.Has("on") || r.Bool("on") {
		if len(ports) == 0 {
			return nil, api.Fail(`No ports to tunnel: set "tunnels" under "mobile" in .edt.json.`)
		}
		if err := failedTunnels(addTunnels(serial, ports)); err != nil {
			return nil, err
		}
		return api.M{"message": "Tunnels on: the phone reaches " + joinPorts(ports) + " as its own localhost."}, nil
	}
	removeTunnels(serial, ports)
	return api.M{"message": "Tunnels removed."}, nil
}

func appAction(s *site, r *api.Request) (any, error) {
	serial, err := serialOf(r)
	if err != nil {
		return nil, err
	}
	action, err := r.Need("action")
	if err != nil {
		return nil, err
	}
	wanted := orText(r.Str("app_id"), appID(s, pickApp(s, r.Str("app"))))
	if action == "devmenu" {
		if err := check(devMenu(serial), "Developer menu"); err != nil {
			return nil, err
		}
		return api.M{"message": "Developer menu opened on the device."}, nil
	}
	if wanted == "" {
		return nil, api.Fail(`No app id: set "app_id" under "mobile" in .edt.json.`)
	}
	switch action {
	case "open":
		result := openApp(serial, wanted)
		if !result.OK() || strings.Contains(result.Text(), "No activities found") || strings.Contains(result.Text(), "monkey aborted") {
			return nil, api.Fail("Could not open %s: is it installed? (Build & install puts it on the device.)", wanted)
		}
		return api.M{"message": "Opened " + wanted + "."}, nil
	case "stop":
		if err := check(stopApp(serial, wanted), "Stop"); err != nil {
			return nil, err
		}
		return api.M{"message": "Stopped " + wanted + "."}, nil
	}
	return nil, api.Fail("Unknown action %s.", action)
}

func takeScreenshot(r *api.Request) (any, error) {
	serial, err := serialOf(r)
	if err != nil {
		return nil, err
	}
	if r.Bool("save") {
		saved, err := saveScreenshot(serial, orText(r.Str("name"), serial))
		if err != nil {
			return nil, api.Fail("%s", err.Error())
		}
		return api.M{"saved": saved, "message": "Saved to Pictures/device-screenshots."}, nil
	}
	png, err := screenshot(serial)
	if err != nil {
		return nil, api.Fail("%s", err.Error())
	}
	return api.M{"image": dataURL(png)}, nil
}

func install(s *site, r *api.Request) (any, error) {
	serial, err := serialOf(r)
	if err != nil {
		return nil, err
	}
	given, err := r.Need("path")
	if err != nil {
		return nil, err
	}
	path := config.ExpandUser(strings.TrimSpace(given))
	if !strings.HasSuffix(strings.ToLower(path), ".apk") || !isFile(path) {
		return nil, api.Fail("No APK at %s.", path)
	}
	job, err := start(s, "mobile:install:"+serial, []string{orText(adbPath(), "adb"), "-s", serial, "install", "-r", path},
		"Install "+filepath.Base(path), jobs.Options{Keep: true, Kind: "mobile"})
	if err != nil {
		return nil, err
	}
	return api.M{"job": job}, nil
}

func logcat(s *site, r *api.Request) (any, error) {
	serial, err := serialOf(r)
	if err != nil {
		return nil, err
	}
	key := "mobile:logcat:" + serial
	if s.jobs.Running(key) {
		return api.M{"job": s.jobs.Get(key)}, nil
	}
	app := pickApp(s, r.Str("app"))
	pid := ""
	if !reactNative(app) {
		pid = appPid(serial, appID(s, app))
	}
	job, err := start(s, key, logcatArgv(serial, pid, reactNative(app)), "Logcat "+serial, jobs.Options{Kind: "mobile"})
	if err != nil {
		return nil, err
	}
	return api.M{"job": job}, nil
}

func wifi(r *api.Request) (any, error) {
	serial, err := serialOf(r)
	if err != nil {
		return nil, err
	}
	action, err := r.Need("action")
	if err != nil {
		return nil, err
	}
	if action == "connect" {
		target, err := wifiConnect(serial)
		if err != nil {
			return nil, api.Fail("%s", err.Error())
		}
		return api.M{"message": "Connected over Wi-Fi as " + target + ". The cable can go; tunnels work over Wi-Fi too."}, nil
	}
	if err := check(adb("", 8*time.Second, "disconnect", serial), "Disconnect"); err != nil {
		return nil, err
	}
	return api.M{"message": serial + " disconnected."}, nil
}

func screen(s *site, r *api.Request) (any, error) {
	serial, err := serialOf(r)
	if err != nil {
		return nil, err
	}
	mode := "mirror"
	if r.Str("mode") == "app" {
		mode = "app"
	}
	path := scrcpyPath(s.Resolve(setting(s, "scrcpy")))
	if path == "" {
		return nil, api.Fail("scrcpy is not installed. %s (Tools, below.)", scrcpyInstallHint())
	}
	kind, title := "usb", serial
	found, _ := devices()
	for _, device := range found {
		if device.Serial == serial {
			kind, title = device.Kind, orText(device.Model, serial)
		}
	}
	wanted := appID(s, pickApp(s, r.Str("app")))
	if mode == "app" && wanted == "" {
		return nil, api.Fail("No app id for the app-only screen.")
	}
	key, shown := "mobile:screen:"+serial, "Screen "+title
	if mode == "app" {
		key, shown = "mobile:app_screen:"+serial, shown+" (app)"
	}
	job, err := start(s, key, scrcpyArgv(path, serial, kind, mode, wanted, title), shown, jobs.Options{Env: scrcpyEnv(), Keep: true, Kind: "mobile"})
	if err != nil {
		return nil, err
	}
	return api.M{"job": job, "message": "The screen opens in its own window: the mouse is a finger, right click is Back."}, nil
}

func metro(s *site, r *api.Request) (any, error) {
	action, err := r.Need("action")
	if err != nil {
		return nil, err
	}
	if action == "stop" {
		if !s.jobs.Stop("mobile:metro", false) {
			return nil, api.Fail("Metro was not started from the panel (stop it where it was started).")
		}
		return api.M{"message": "Stopping Metro."}, nil
	}
	app := pickApp(s, r.Str("app"))
	if metroRunning(s) {
		return nil, api.Fail("Metro already answers on 8081 (started somewhere else). Stop that one first.")
	}
	job, err := startMetro(s, app)
	if err != nil {
		return nil, err
	}
	return api.M{"job": job}, nil
}

func startMetro(s *site, app *detect.Mobile) (jobs.Job, error) {
	if !reactNative(app) {
		if app != nil && app.Framework == "flutter" {
			return jobs.Job{}, api.Fail("Flutter has no Metro: run `flutter run` in the app folder (Scripts or a terminal).")
		}
		return jobs.Job{}, api.Fail("No Expo or React Native app in this folder.")
	}
	argv := append(runner(managerOf(s, app)), "react-native", "start")
	if app.Framework == "expo" {
		argv = append(runner(managerOf(s, app)), "expo", "start")
	}
	folder := filepath.Join(plat.Cache, "metro", s.id)
	_ = os.MkdirAll(folder, 0o755)
	// Metro's cache lives in the temp folder; here it survives a reboot (many systems wipe /tmp), so only the first
	// start is cold.
	env := map[string]string{"TMPDIR": folder, "TMP": folder, "TEMP": folder}
	capped := lightMode()
	if capped {
		// One worker per CPU thread freezes a small laptop on the first bundle.
		argv = append(argv, "--max-workers", "4")
	}
	return start(s, "mobile:metro", argv, "Metro ("+app.Name+")", jobs.Options{Cwd: app.Dir.Dir, Env: env, Keep: true,
		MemoryCap: capOf(capped, "4G", "6G"), LowerPriority: capped, Kind: "metro"})
}

func build(s *site, r *api.Request) (any, error) {
	serial, err := optionalSerial(r)
	if err != nil {
		return nil, err
	}
	app := pickApp(s, r.Str("app"))
	if app == nil || !slices.Contains([]string{"expo", "react-native", "android"}, app.Framework) {
		if app != nil && app.Framework == "flutter" {
			return nil, api.Fail("For Flutter use `flutter install` / `flutter run` in the app folder.")
		}
		return nil, api.Fail("No Android app to build here.")
	}
	if javaPath() == "" {
		return nil, api.Fail("Gradle needs Java 17+: see Tools below.")
	}
	argv := []string{self(), "android", "build", "--dir", app.Dir.Dir, "--framework", app.Framework}
	if serial != "" {
		argv = append(argv, "--serial", serial)
	}
	capped := lightMode()
	if capped {
		argv = append(argv, "--light")
	}
	if reactNative(app) {
		argv = append(append(argv, "--"), runner(managerOf(s, app))...)
	}
	job, err := start(s, "mobile:build:"+orText(serial, "all"), argv, "Build & install "+app.Name, jobs.Options{Cwd: app.Dir.Dir, Keep: true,
		MemoryCap: capOf(capped, "6G", "8G"), LowerPriority: capped, Kind: "build"})
	if err != nil {
		return nil, err
	}
	return api.M{"job": job, "message": "Building: the first build takes several minutes."}, nil
}

// connect is Connect phone / Disconnect phone. A project's own scripts (.edt.json mobile.connect / disconnect) run
// as they are; without them the panel does it itself: tunnels, Metro in light mode, then the app once Metro
// answers.
func connect(s *site, r *api.Request) (any, error) {
	action, err := r.Need("action")
	if err != nil {
		return nil, err
	}
	if action != "connect" && action != "disconnect" {
		return nil, api.Fail("Unknown action %s.", action)
	}
	if script := s.Resolve(setting(s, action)); script != "" {
		if !isFile(script) {
			return nil, api.Fail("The %s script %s is missing.", action, script)
		}
		argv, err := scriptArgv(script)
		if err != nil {
			return nil, err
		}
		title := "Connect phone"
		if action == "disconnect" {
			title = "Disconnect phone"
		}
		job, err := start(s, "mobile:"+action, argv, title, jobs.Options{Cwd: filepath.Dir(script), Keep: true, Kind: "mobile"})
		if err != nil {
			return nil, err
		}
		return api.M{"job": job}, nil
	}
	if action == "connect" {
		return connectBuiltin(s, r)
	}
	return disconnectBuiltin(s, r)
}

func readyDevices(serial string) []string {
	found, _ := devices()
	ready := []string{}
	for _, device := range found {
		if device.State == "device" {
			ready = append(ready, device.Serial)
		}
	}
	if serial != "" {
		if slices.Contains(ready, serial) {
			return []string{serial}
		}
		return []string{}
	}
	return ready
}

// requireService: a project can name the service its app talks to (e.g. backend); connecting before it runs only
// shows errors.
func requireService(s *site) error {
	service := setting(s, "needs_service")
	if service == "" {
		return nil
	}
	for _, dir := range s.ComposeDirs() {
		if states, _ := composePs(dir); states != nil && states[service].State == "running" {
			return nil
		}
	}
	return api.Fail("Start the containers first (%s is not running): Containers → Start all.", service)
}

func openWhenMetroAnswers(s *site, serial, wanted string) {
	go func() {
		for range 240 {
			if metroRunning(s) {
				openApp(serial, wanted)
				return
			}
			time.Sleep(time.Second)
		}
	}()
}

func connectBuiltin(s *site, r *api.Request) (any, error) {
	serial, err := optionalSerial(r)
	if err != nil {
		return nil, err
	}
	ready := readyDevices(serial)
	if len(ready) == 0 {
		return nil, api.Fail("No phone ready: plug it in, unlock it and allow USB debugging (or start an emulator).")
	}
	if len(ready) > 1 {
		return nil, api.Fail("More than one device is connected: connect one from its own row (Tunnels on, Start Metro, Open app).")
	}
	serial = ready[0]
	if err := requireService(s); err != nil {
		return nil, err
	}
	app := pickApp(s, r.Str("app"))
	wanted := appID(s, app)
	ports := portNumbers(tunnelPorts(s))
	if err := failedTunnels(addTunnels(serial, ports)); err != nil {
		return nil, err
	}
	var job *jobs.Job
	if !metroRunning(s) && !s.jobs.Running("mobile:metro") {
		started, err := startMetro(s, app)
		if err != nil {
			return nil, err
		}
		job = &started
	}
	if wanted != "" {
		openWhenMetroAnswers(s, serial, wanted)
	}
	message := "Tunnels on (" + joinPorts(ports) + "); "
	if job != nil {
		return api.M{"job": job, "message": message + "Metro is starting, the app opens when it answers."}, nil
	}
	return api.M{"message": message + "Metro already runs; the app opens now."}, nil
}

func disconnectBuiltin(s *site, r *api.Request) (any, error) {
	serial, err := optionalSerial(r)
	if err != nil {
		return nil, err
	}
	wanted := appID(s, pickApp(s, r.Str("app")))
	ports := portNumbers(tunnelPorts(s))
	for _, device := range readyDevices(serial) {
		if wanted != "" {
			stopApp(device, wanted)
		}
		removeTunnels(device, ports)
	}
	message := "Phone disconnected: app closed, tunnels removed."
	if s.jobs.Stop("mobile:metro", true) {
		message = "Phone disconnected: app closed, tunnels removed, Metro stopped."
	}
	return api.M{"message": message + " The containers keep running."}, nil
}

// Emulators --------------------------------------------------------------------------------------------------------

// memoryCheck: is there room for this emulator now? It needs its RAM (or what its image raises it to) plus about
// 1.5 GB for qemu and the GPU; below about 5 GB free the laptop starts swapping, so the user confirms with the
// numbers.
func memoryCheck(display, image string, ram int) api.M {
	effective := ram
	if forced := forcedRAM(image); forced != nil && *forced > effective {
		effective = *forced
	}
	needed := effective + 1536
	found := api.M{"available": nil, "total": nil, "ram": effective, "needed": needed, "warn": false, "text": ""}
	mem := memory()
	if mem == nil {
		return found
	}
	available := int(mem.Available)
	warn := available < lowMemoryFreeMB || available < needed+1024
	words := fmt.Sprintf("%.1f GB of memory is free now; %s will take about %.1f GB (it runs with %d MB", float64(available)/1024, display,
		float64(needed)/1024, effective)
	if effective > ram {
		words += ", raised by its Android image"
	}
	words += ")."
	if warn {
		words += " The computer may slow down and swap until you close it."
	}
	found["available"], found["total"], found["warn"], found["text"] = available, mem.Total, warn, words
	return found
}

func avdByName(name string) (*AVD, error) {
	for _, avd := range listAVDs() {
		if avd.Name == name {
			return avd, nil
		}
	}
	return nil, api.Fail("No emulator called %s.", name)
}

func runningSerial(name string) string {
	found, _ := devices()
	for _, device := range found {
		if device.Kind == "emulator" && (device.State == "device" || device.State == "offline") && avdOf(device.Serial) == name {
			return device.Serial
		}
	}
	return ""
}

func emulator(s *site, r *api.Request) (any, error) {
	action, err := r.Need("action")
	if err != nil {
		return nil, err
	}
	name := r.Str("name")
	if action == "create" {
		image, err := r.Need("image")
		if err != nil {
			return nil, err
		}
		made, err := createAVD(name, image, r.Int("ram", 2048), orText(r.Str("screen"), "phone"))
		if err != nil {
			return nil, api.Fail("%s", err.Error())
		}
		return api.M{"message": "Emulator " + made + " made. Start it from the list."}, nil
	}
	avd, err := avdByName(name)
	if err != nil {
		return nil, err
	}
	key := "mobile:emulator:" + name
	capped := lightMode()
	ram := r.Int("ram", 0)
	if ram == 0 {
		ram = 2048
		if avd.RAM != nil {
			ram = *avd.RAM
		}
		if capped {
			ram = min(ram, 2048)
		}
	}
	switch action {
	case "check":
		return memoryCheck(avd.Display, avd.Image, ram), nil
	case "start":
		check := memoryCheck(avd.Display, avd.Image, ram)
		if runningSerial(name) != "" || s.jobs.Running(key) {
			return nil, api.Fail("%s is already running.", name)
		}
		if check["warn"] == true && !r.Bool("confirm_memory") {
			return nil, api.FailStatus(409, "%s Press Start again and confirm to start it anyway.", check["text"])
		}
		wipe := r.Bool("wipe")
		if wipe && r.Str("confirm") != name {
			return nil, api.Fail("Wiping deletes everything on the emulator; confirm with its name.")
		}
		argv, err := emulatorArgv(name, capped, ram, r.Bool("cold"), wipe)
		if err != nil {
			return nil, api.Fail("%s", err.Error())
		}
		effective := check["ram"].(int)
		var memoryCap *[2]string
		if capped {
			// An image that raises its RAM (Android 16+ to 4 GB) gets its cap from what it really uses.
			found := emulatorMemoryCap(effective)
			memoryCap = &found
		}
		job, err := start(s, key, argv, "Emulator "+avd.Display, jobs.Options{Keep: true, Kind: "emulator", MemoryCap: memoryCap, LowerPriority: capped})
		if err != nil {
			return nil, err
		}
		message := fmt.Sprintf("Starting %s with %d MB", avd.Display, ram)
		if effective > ram {
			message += fmt.Sprintf(" (this image raises it to %d MB)", effective)
		}
		if capped {
			message += ", light"
		}
		return api.M{"job": job, "message": message + ": its window opens in a moment."}, nil
	case "stop":
		if serial := runningSerial(name); serial != "" {
			adb(serial, 10*time.Second, "emu", "kill")
			forget("avd:" + serial)
			return api.M{"message": "Stopping " + avd.Display + " (it saves its state for a quick start next time)."}, nil
		}
		if s.jobs.Stop(key, false) {
			return api.M{"message": "Stopping " + avd.Display + "."}, nil
		}
		return nil, api.Fail("%s is not running.", name)
	case "delete":
		if runningSerial(name) != "" || s.jobs.Running(key) {
			return nil, api.Fail("Stop the emulator first.")
		}
		if r.Str("confirm") != name {
			return nil, api.Fail("Confirm with the emulator's name.")
		}
		if err := deleteAVD(name); err != nil {
			return nil, api.Fail("%s", err.Error())
		}
		return api.M{"message": "Emulator " + name + " deleted."}, nil
	}
	return nil, api.Fail("Unknown action %s.", action)
}

// SDK tools --------------------------------------------------------------------------------------------------------

func toolAction(s *site, r *api.Request) (any, error) {
	action, err := r.Need("action")
	if err != nil {
		return nil, err
	}
	if action == "get-scrcpy" || action == "get-cmdline-tools" {
		title := "Download Android command-line tools"
		if action == "get-scrcpy" {
			title = "Download scrcpy"
		}
		job, err := start(s, "mobile:"+action, []string{self(), "android", action}, title, jobs.Options{Keep: true, Kind: "download"})
		if err != nil {
			return nil, err
		}
		forget("tools:")
		return api.M{"job": job}, nil
	}
	sdkmanager := sdkmanagerPath()
	if (action == "licenses" || action == "install") && sdkmanager == "" {
		return nil, api.Fail("Download the SDK command-line tools first (Tools).")
	}
	switch action {
	case "licenses":
		// Licenses are read and accepted by the user in a terminal, never accepted silently.
		if !openTerminal(plat.Home, []string{sdkmanager, "--licenses"}, "Android SDK licenses") {
			return nil, api.Fail("No terminal found. Run this yourself: %s --licenses", sdkmanager)
		}
		return api.M{"message": "A terminal shows the Android SDK licenses: read them and answer y to accept."}, nil
	case "install":
		given, err := r.Need("package")
		if err != nil {
			return nil, err
		}
		pkg := strings.TrimSpace(given)
		if !packageName.MatchString(pkg) {
			return nil, api.Fail("Use an SDK package name like system-images;android-36;google_apis;x86_64, emulator or platform-tools.")
		}
		var env map[string]string
		if java := javaHome(); java != "" {
			env = map[string]string{"JAVA_HOME": java}
		}
		job, err := start(s, "mobile:sdk-install", []string{sdkmanager, "--install", pkg}, "Install "+pkg, jobs.Options{Keep: true, Kind: "download", Env: env})
		if err != nil {
			return nil, err
		}
		return api.M{"job": job, "message": "If it stops at a license, press Licenses, accept, and install again."}, nil
	}
	return nil, api.Fail("Unknown action %s.", action)
}

// iOS --------------------------------------------------------------------------------------------------------------

func udidOf(r *api.Request) (string, error) {
	udid, err := r.Need("udid")
	if err != nil {
		return "", err
	}
	if !udidChars.MatchString(udid) {
		return "", api.Fail("That is not a device id.")
	}
	return udid, nil
}

func iosAction(s *site, r *api.Request) (any, error) {
	action, err := r.Need("action")
	if err != nil {
		return nil, err
	}
	switch action {
	case "mirror":
		if uxplayPath() == "" {
			return nil, api.Fail("UxPlay is not installed: %s", uxplayHint())
		}
		job, err := start(s, "mobile:uxplay", uxplayArgv(""), "iPhone screen (UxPlay)", jobs.Options{Keep: true, Kind: "mobile"})
		if err != nil {
			return nil, err
		}
		return api.M{"job": job, "message": "On the iPhone: Control Centre → Screen Mirroring → " + receiverName() + " (same Wi-Fi)."}, nil
	case "syslog":
		udid, err := udidOf(r)
		if err != nil {
			return nil, err
		}
		key := "mobile:syslog:" + udid
		if s.jobs.Running(key) {
			return api.M{"job": s.jobs.Get(key)}, nil
		}
		job, err := start(s, key, syslogArgv(udid, setting(s, "ios_process")), "iPhone log", jobs.Options{Kind: "mobile"})
		if err != nil {
			return nil, err
		}
		return api.M{"job": job}, nil
	}
	if !plat.Mac {
		if action == "build" {
			return nil, api.Fail("Building the iOS app needs a Mac (Xcode), or a cloud build: EAS Build for Expo apps.")
		}
		return nil, api.Fail("The iOS Simulator runs only on macOS.")
	}
	if xcode := checkXcode(); !xcode.OK {
		return nil, api.Fail("%s", xcode.Detail)
	}
	if action == "open-simulator" {
		openSimulatorApp()
		return api.M{"message": "Simulator opened."}, nil
	}
	udid, err := udidOf(r)
	if err != nil {
		return nil, err
	}
	var result plat.Result
	switch action {
	case "build":
		return iosBuild(s, r, udid)
	case "boot":
		result = boot(udid)
	case "shutdown":
		result = simctl(60*time.Second, "shutdown", udid)
	case "openurl":
		url, err := r.Need("url")
		if err != nil {
			return nil, err
		}
		if !urlScheme.MatchString(url) {
			return nil, api.Fail("Use a full URL like exp://127.0.0.1:8081.")
		}
		result = simctl(30*time.Second, "openurl", udid, url)
	case "install":
		given, err := r.Need("path")
		if err != nil {
			return nil, err
		}
		path := config.ExpandUser(given)
		if !strings.HasSuffix(path, ".app") || !isDir(path) {
			return nil, api.Fail("Pick a simulator build: a folder ending in .app.")
		}
		result = simctl(300*time.Second, "install", udid, path)
	case "screenshot":
		png, err := simulatorScreenshot(udid)
		if err != nil {
			return nil, api.Fail("%s", err.Error())
		}
		return api.M{"image": dataURL(png)}, nil
	default:
		return nil, api.Fail("Unknown action %s.", action)
	}
	forget("simulators")
	if !result.OK() {
		return nil, api.Fail("%s", orText(cut(result.Text(), 300), "simctl "+action+" failed"))
	}
	return api.M{"message": "Done."}, nil
}

// iosBuild builds the project's app on this Mac and runs it on an iPhone or a booted simulator, with the app's own
// tool (expo run:ios, react-native run-ios, flutter run) or xcodebuild + devicectl for a native Xcode app.
func iosBuild(s *site, r *api.Request, udid string) (any, error) {
	app := pickApp(s, r.Str("app"))
	if app == nil || !slices.Contains([]string{"expo", "react-native", "flutter", "ios"}, app.Framework) {
		return nil, api.Fail("No iOS app in this folder.")
	}
	simulator := r.Str("target") == "simulator"
	iosDir := ""
	if app.IOSDir != nil {
		iosDir = *app.IOSDir
	}
	missing := []string{}
	for _, need := range needs(app.Framework, iosDir, setting(s, "ios_team")) {
		key := text(need["key"])
		if need["ok"] != true && (slices.Contains([]string{"xcode", "xcode-select", "xcodebuild", "flutter"}, key) || (key == "team" && !simulator)) {
			missing = append(missing, fmt.Sprintf("%s: %s", text(need["name"]), pyText(need["hint"])))
		}
	}
	if len(missing) > 0 {
		return nil, api.Fail("Missing first: %s", strings.Join(missing, "; "))
	}
	capped := lightMode()
	key := "mobile:ios-build:" + udid
	where := "iPhone"
	if simulator {
		where = "simulator"
	}
	title := fmt.Sprintf("Build & run on %s (%s)", where, app.Name)
	var argv []string
	cwd := app.Dir.Dir
	if app.Framework == "ios" {
		derived := filepath.Join(plat.Cache, "xcode", s.id)
		argv = []string{self(), "ios", "build-native", "--dir", orText(iosDir, app.Dir.Dir), "--udid", udid, "--derived", derived}
		if scheme := setting(s, "ios_scheme"); scheme != "" {
			argv = append(argv, "--scheme", scheme)
		}
		if simulator {
			argv = append(argv, "--simulator")
		}
	} else {
		var err error
		argv, err = iosRunArgv(app.Framework, runner(managerOf(s, app)), udid, metroRunning(s))
		if err != nil {
			return nil, api.Fail("%s", err.Error())
		}
	}
	job, err := start(s, key, argv, title, jobs.Options{Cwd: cwd, Keep: true, LowerPriority: capped, Kind: "build"})
	if err != nil {
		return nil, err
	}
	return api.M{"job": job, "message": "Building with Xcode's tools: the first build takes several minutes."}, nil
}

// pyText is a value the way Python's f-string writes it (None for nothing).
func pyText(value any) string {
	if value == nil {
		return "None"
	}
	return text(value)
}

// Registering the routes -------------------------------------------------------------------------------------------

func withSite(work func(*site, *api.Request) (any, error)) api.Handler {
	return func(r *api.Request) (any, error) {
		s, err := siteOf(r)
		if err != nil {
			return nil, err
		}
		return work(s, r)
	}
}

func init() {
	api.Route("GET", "/api/mobile", func(r *api.Request) (any, error) {
		p, err := r.Project()
		if err != nil {
			return nil, err
		}
		return status(&site{p, p.ID, p.Jobs}, r, p.Path), nil
	})
	api.Route("GET", "/api/mobile/tools", withSite(func(s *site, _ *api.Request) (any, error) {
		return api.M{"tools": toolsStatus(true, s.Resolve(setting(s, "scrcpy")))}, nil
	}))
	api.Route("POST", "/api/mobile/tunnels", withSite(tunnels))
	api.Route("POST", "/api/mobile/app", withSite(appAction))
	api.Route("POST", "/api/mobile/screenshot", func(r *api.Request) (any, error) { return takeScreenshot(r) })
	api.Route("POST", "/api/mobile/install", withSite(install))
	api.Route("POST", "/api/mobile/logcat", withSite(logcat))
	api.Route("POST", "/api/mobile/wifi", withSite(func(_ *site, r *api.Request) (any, error) { return wifi(r) }))
	api.Route("POST", "/api/mobile/screen", withSite(screen))
	api.Route("POST", "/api/mobile/metro", withSite(metro))
	api.Route("POST", "/api/mobile/build", withSite(build))
	api.Route("POST", "/api/mobile/connect", withSite(connect))
	api.Route("POST", "/api/mobile/emulator", withSite(emulator))
	api.Route("POST", "/api/mobile/tools", withSite(toolAction))
	api.Route("POST", "/api/mobile/ios", withSite(iosAction))
}
