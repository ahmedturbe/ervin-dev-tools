package mobile

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ahmedturbe/ervin-dev-tools/internal/api"
	"github.com/ahmedturbe/ervin-dev-tools/internal/compose"
	"github.com/ahmedturbe/ervin-dev-tools/internal/detect"
	"github.com/ahmedturbe/ervin-dev-tools/internal/jobs"
	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
)

// Phone & emulator: parsers, AVD files, the SDK repository list, simctl output and the argv the page starts. No
// phone, emulator, Mac or network is needed: the system flags and tools are faked.

func equal(t *testing.T, got, want any, note ...string) {
	t.Helper()
	a, _ := json.Marshal(got)
	b, _ := json.Marshal(want)
	if string(a) != string(b) {
		t.Errorf("%s\n got: %s\nwant: %s", strings.Join(note, " "), a, b)
	}
}

func has(t *testing.T, list []string, item string) {
	t.Helper()
	if !slices.Contains(list, item) {
		t.Errorf("%q is not in %q", item, list)
	}
}

// setup keeps the hooks and system flags and puts them back after the test; the cache starts empty.
func setup(t *testing.T) {
	linux, mac, windows, cacheDir := plat.Linux, plat.Mac, plat.Windows, plat.Cache
	run, find, cpus, mem, studio, java, arch := runCommand, which, cpuCount, memory, studioJDK, javaOnPath, machine
	adbTool, emuTool, light, metro, ports, ps, me := adbPath, emuPath, lightMode, metroRunning, publishedPorts, composePs, self
	xcode, wanted, devDir, app := checkXcode, needs, developerDir, xcodeApp
	t.Cleanup(func() {
		plat.Linux, plat.Mac, plat.Windows, plat.Cache = linux, mac, windows, cacheDir
		runCommand, which, cpuCount, memory, studioJDK, javaOnPath, machine = run, find, cpus, mem, studio, java, arch
		adbPath, emuPath, lightMode, metroRunning, publishedPorts, composePs, self = adbTool, emuTool, light, metro, ports, ps, me
		checkXcode, needs, developerDir, xcodeApp = xcode, wanted, devDir, app
		forget("")
	})
	plat.Cache = t.TempDir()
	forget("")
	publishedPorts = func([]string, bool) []compose.Published { return nil }
}

func system(name string) {
	plat.Linux, plat.Mac, plat.Windows = name == "linux", name == "mac", name == "windows"
}

func fakeWhich(name string) string { return "/bin/" + name }

const devicesText = `List of devices attached
R58XC007KCL            device usb:1-2 product:a16nsxx model:SM_A165F device:a16 transport_id:2
emulator-5554          device product:sdk_gphone64_x86_64 model:sdk_gphone64_x86_64 device:emu64xa transport_id:3
192.168.0.31:5555      device product:a16nsxx model:SM_A165F device:a16 transport_id:4
adb-R58XC007KCL-Ab12Cd._adb-tls-connect._tcp device product:a16nsxx model:SM_A165F device:a16 transport_id:5
R58OTHER               unauthorized usb:1-1 transport_id:6
emulator-5556          offline transport_id:7
0123456789ABCDEF       no permissions (missing udev rules? user is in the plugdev group); see [http://developer.android.com/tools/device.html] usb:1-3 transport_id:8

`

const repository = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<sdk:sdk-repository xmlns:sdk="http://schemas.android.com/sdk/android/repo/repository2/03" xmlns:common="http://schemas.android.com/repository/android/common/02">
  <channel id="channel-0">stable</channel>
  <channel id="channel-3">canary</channel>
  <remotePackage path="cmdline-tools;latest">
    <type-details xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:type="generic:genericDetailsType"/>
    <revision><major>20</major><minor>0</minor></revision>
    <display-name>Android SDK Command-line Tools (latest)</display-name>
    <channelRef ref="channel-3"/>
    <archives><archive><complete><size>1</size><checksum type="sha1">ffff</checksum><url>commandlinetools-linux-canary_latest.zip</url></complete><host-os>linux</host-os></archive></archives>
  </remotePackage>
  <remotePackage path="cmdline-tools;latest">
    <revision><major>19</major><minor>0</minor></revision>
    <channelRef ref="channel-0"/>
    <archives>
      <archive><complete><size>164000000</size><checksum type="sha1">aaaa1111</checksum><url>commandlinetools-mac-1234_latest.zip</url></complete><host-os>macosx</host-os></archive>
      <archive><complete><size>165000000</size><checksum type="sha1">bbbb2222</checksum><url>commandlinetools-linux-1234_latest.zip</url></complete><host-os>linux</host-os></archive>
      <archive><complete><size>166000000</size><checksum type="sha1">cccc3333</checksum><url>commandlinetools-win-1234_latest.zip</url></complete><host-os>windows</host-os></archive>
    </archives>
  </remotePackage>
  <remotePackage path="platform-tools">
    <revision><major>36</major></revision>
    <archives><archive><complete><size>1</size><checksum>dddd</checksum><url>platform-tools.zip</url></complete><host-os>linux</host-os></archive></archives>
  </remotePackage>
</sdk:sdk-repository>
`

const simctlText = `{"devices": {
  "com.apple.CoreSimulator.SimRuntime.iOS-18-2": [
    {"udid": "A1", "name": "iPhone 16", "state": "Shutdown", "isAvailable": true},
    {"udid": "A2", "name": "iPhone 16 Pro", "state": "Booted", "isAvailable": true},
    {"udid": "A3", "name": "Old", "state": "Shutdown", "isAvailable": false}
  ],
  "com.apple.CoreSimulator.SimRuntime.watchOS-11-0": []
}}`

// adb ----------------------------------------------------------------------------------------------------------------

func TestDevices(t *testing.T) {
	found := map[string]Device{}
	for _, d := range ParseDevices(devicesText) {
		found[d.Serial] = d
	}
	equal(t, len(found), 7)
	equal(t, []string{found["R58XC007KCL"].Kind, found["R58XC007KCL"].Model}, []string{"usb", "SM A165F"})
	equal(t, found["emulator-5554"].Kind, "emulator")
	equal(t, found["192.168.0.31:5555"].Kind, "wifi")
	equal(t, found["adb-R58XC007KCL-Ab12Cd._adb-tls-connect._tcp"].Kind, "wifi")
	equal(t, found["R58OTHER"].State, "unauthorized")
	if !strings.Contains(*found["R58OTHER"].Hint, "Allow") {
		t.Error("an unauthorized phone says what to tap")
	}
	equal(t, found["emulator-5556"].State, "offline")
	equal(t, found["0123456789ABCDEF"].State, "no permissions")
	equal(t, found["R58XC007KCL"].Hint, (*string)(nil))
}

func TestDevicesEmptyAndDaemonLines(t *testing.T) {
	text := "* daemon not running; starting now at tcp:5037\n* daemon started successfully\nList of devices attached\n\n"
	equal(t, ParseDevices(text), []Device{})
}

func TestReverse(t *testing.T) {
	text := "UsbFfs tcp:8081 tcp:8081\nUsbFfs tcp:8000 tcp:8000\n(reverse) tcp:8025 tcp:8025\nhost-19 tcp:8081 tcp:8081\n"
	equal(t, ParseReverse(text), []int{8000, 8025, 8081})
	equal(t, ParseReverse(""), []int{})
}

func TestInfo(t *testing.T) {
	equal(t, ParseInfo("SM-A165F\r\n15\r\n35\r\n1\r\narm64-v8a\r\nsamsung\r\n  level: 80\r\n"), map[string]any{"model": "SM-A165F",
		"android": "15", "sdk": "35", "booted": true, "abi": "arm64-v8a", "manufacturer": "samsung", "battery": 80})
	equal(t, ParseInfo("")["booted"], false)
	equal(t, ParseInfo("x\n")["battery"], nil)
}

func TestLogcatArgv(t *testing.T) {
	setup(t)
	adbPath = func() string { return "/sdk/adb" }
	rn := logcatArgv("S", "", true)
	equal(t, rn[len(rn)-1], "*:S")
	has(t, rn, "ReactNativeJS:V")
	equal(t, logcatArgv("S", "123", false)[6], "--pid=123")
	plain := logcatArgv("S", "", false)
	equal(t, plain[len(plain)-1], "*:W")
	equal(t, plain[:3], []string{"/sdk/adb", "-s", "S"})
}

// Emulators ----------------------------------------------------------------------------------------------------------

func emulatorSetup(t *testing.T) string {
	setup(t)
	home, sdkDir := t.TempDir(), t.TempDir()
	image := filepath.Join(sdkDir, "system-images", "android-36", "google_apis", "x86_64")
	if err := os.MkdirAll(image, 0o755); err != nil {
		t.Fatal(err)
	}
	properties := "AndroidVersion.ApiLevel=36\nSystemImage.Abi=x86_64\nSystemImage.TagId=google_apis\nSystemImage.TagDisplay=Google APIs\n"
	if err := os.WriteFile(filepath.Join(image, "source.properties"), []byte(properties), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANDROID_AVD_HOME", home)
	t.Setenv("ANDROID_HOME", sdkDir)
	machine = func() string { return "x86_64" }
	return home
}

func TestImages(t *testing.T) {
	emulatorSetup(t)
	images := systemImages()
	equal(t, len(images), 1)
	equal(t, []string{images[0].API, images[0].Package}, []string{"36", "system-images;android-36;google_apis;x86_64"})
	if !strings.HasSuffix(images[0].Relative, string(filepath.Separator)) {
		t.Error("the relative image folder ends with a separator")
	}
}

func TestCreateListDelete(t *testing.T) {
	home := emulatorSetup(t)
	image := systemImages()[0]
	if _, err := createAVD("Light_Phone", image.Dir, 2048, "light"); err != nil {
		t.Fatal(err)
	}
	avds := listAVDs()
	equal(t, len(avds), 1)
	avd := avds[0]
	equal(t, []any{avd.Name, *avd.RAM, avd.Screen, avd.API, avd.PlayStore}, []any{"Light_Phone", 2048, "720×1600", "36", false})
	config := ReadINI(filepath.Join(home, "Light_Phone.avd", "config.ini"))
	equal(t, config["image.sysdir.1"], filepath.Join("system-images", "android-36", "google_apis", "x86_64")+string(filepath.Separator))
	equal(t, []string{config["hw.cpu.arch"], config["disk.dataPartition.size"]}, []string{"x86_64", "6G"})
	equal(t, ReadINI(filepath.Join(home, "Light_Phone.ini"))["target"], "android-36")
	for _, c := range [][2]string{{"Light_Phone", image.Dir}, {"bad name", image.Dir}, {"Other", "/no/such/image"}} {
		if _, err := createAVD(c[0], c[1], 2048, "phone"); err == nil {
			t.Errorf("%s was made", c[0])
		}
	}
	if err := deleteAVD("Light_Phone"); err != nil {
		t.Fatal(err)
	}
	equal(t, len(listAVDs()), 0)
	left, _ := os.ReadDir(home)
	equal(t, len(left), 0)
}

func TestDeleteNeverLeavesTheAVDFolder(t *testing.T) {
	home := emulatorSetup(t)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "Evil.ini"), []byte("path="+outside+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := deleteAVD("Evil"); err != nil {
		t.Fatal(err)
	}
	if !isDir(outside) {
		t.Error("a folder outside the AVD folder was deleted")
	}
}

func TestArgvAndCap(t *testing.T) {
	setup(t)
	emuPath = func() string { return "/sdk/emulator/emulator" }
	light, _ := emulatorArgv("Phone", true, 2048, false, false)
	equal(t, light[:3], []string{"/sdk/emulator/emulator", "-avd", "Phone"})
	for _, flag := range []string{"-memory", "2048", "-cores", "2", "-no-audio", "-no-boot-anim"} {
		has(t, light, flag)
	}
	full, _ := emulatorArgv("Phone", false, 0, true, true)
	if slices.Contains(full, "-cores") {
		t.Error("only light mode caps the cores")
	}
	has(t, full, "-no-snapshot-load")
	has(t, full, "-wipe-data")
	equal(t, emulatorMemoryCap(2048), [2]string{"4096M", "5632M"})
	emuPath = func() string { return "" }
	if _, err := emulatorArgv("Phone", true, 0, false, false); err == nil {
		t.Error("no emulator, no argv")
	}
}

// Downloads ----------------------------------------------------------------------------------------------------------

func TestRepository(t *testing.T) {
	found, err := ParseRepository([]byte(repository), "cmdline-tools;latest", "linux")
	if err != nil {
		t.Fatal(err)
	}
	equal(t, []string{found.URL, found.Checksum, found.Version}, []string{
		"https://dl.google.com/android/repository/commandlinetools-linux-1234_latest.zip", "bbbb2222", "19.0"})
	windows, _ := ParseRepository([]byte(repository), "cmdline-tools;latest", "windows")
	mac, _ := ParseRepository([]byte(repository), "cmdline-tools;latest", "macosx")
	equal(t, []string{windows.Checksum, mac.Checksum}, []string{"cccc3333", "aaaa1111"})
	none, _ := ParseRepository([]byte(repository), "nothing", "linux")
	equal(t, none, (*Archive)(nil))
}

func TestSHA256Sums(t *testing.T) {
	text := "9f969d30cc574816077edecda65719c1c70b0aee1df1ba5fa00779ac07b8fd6e  scrcpy-linux-x86_64-v5.0.1.tar.gz\nnot a line\n"
	equal(t, ParseSHA256Sums(text), map[string]string{"scrcpy-linux-x86_64-v5.0.1.tar.gz": "9f969d30cc574816077edecda65719c1c70b0aee1df1ba5fa00779ac07b8fd6e"})
}

func TestScrcpyAsset(t *testing.T) {
	setup(t)
	assets := []string{"scrcpy-linux-x86_64-v5.0.1.tar.gz", "scrcpy-win64-v5.0.1.zip", "scrcpy-winarm64-v5.0.1.zip",
		"scrcpy-macos-aarch64-v5.0.1.tar.gz", "SHA256SUMS.txt"}
	system("linux")
	machine = func() string { return "x86_64" }
	equal(t, scrcpyAsset(assets), "scrcpy-linux-x86_64-v5.0.1.tar.gz")
	system("windows")
	machine = func() string { return "arm64" }
	equal(t, scrcpyAsset(assets), "scrcpy-winarm64-v5.0.1.zip")
	system("mac")
	equal(t, scrcpyAsset(assets), "")
	if !strings.Contains(scrcpyInstallHint(), "brew") {
		t.Error("macOS uses Homebrew")
	}
}

func TestExtractRefusesEscape(t *testing.T) {
	folder := t.TempDir()
	archive := filepath.Join(folder, "bad.zip")
	file, _ := os.Create(archive)
	zipped := zip.NewWriter(file)
	w, _ := zipped.Create("../escape.txt")
	_, _ = w.Write([]byte("no"))
	_ = zipped.Close()
	_ = file.Close()
	if extract(archive, filepath.Join(folder, "out")) == nil {
		t.Error("a zip path outside the folder was taken")
	}
	if plat.Exists(filepath.Join(folder, "escape.txt")) {
		t.Error("the file escaped")
	}
	tarred := filepath.Join(folder, "bad.tar.gz")
	file, _ = os.Create(tarred)
	gz := gzip.NewWriter(file)
	tw := tar.NewWriter(gz)
	_ = tw.WriteHeader(&tar.Header{Name: "../../escape.txt", Mode: 0o644, Size: 2, Typeflag: tar.TypeReg})
	_, _ = tw.Write([]byte("no"))
	_ = tw.Close()
	_ = gz.Close()
	_ = file.Close()
	if extract(tarred, filepath.Join(folder, "out2")) == nil {
		t.Error("a tar path outside the folder was taken")
	}
}

func TestExtractKeepsExecutableBit(t *testing.T) {
	folder := t.TempDir()
	archive := filepath.Join(folder, "ok.zip")
	file, _ := os.Create(archive)
	zipped := zip.NewWriter(file)
	header := &zip.FileHeader{Name: "cmdline-tools/bin/sdkmanager"}
	header.SetMode(0o755)
	w, _ := zipped.CreateHeader(header)
	_, _ = w.Write([]byte("#!/bin/sh\n"))
	_ = zipped.Close()
	_ = file.Close()
	if err := extract(archive, filepath.Join(folder, "out")); err != nil {
		t.Fatal(err)
	}
	if !plat.Windows && !executable(filepath.Join(folder, "out", "cmdline-tools", "bin", "sdkmanager")) {
		t.Error("the executable bit was lost")
	}
}

// scrcpy -------------------------------------------------------------------------------------------------------------

func TestScrcpyArgv(t *testing.T) {
	usb := scrcpyArgv("/t/scrcpy", "S1", "usb", "mirror", "", "SM A165F")
	equal(t, usb[:3], []string{"/t/scrcpy", "-s", "S1"})
	has(t, usb, "--stay-awake")
	if slices.Contains(scrcpyArgv("/t/scrcpy", "emulator-5554", "emulator", "mirror", "", "Phone"), "--stay-awake") {
		t.Error("an emulator has no USB power")
	}
	app := scrcpyArgv("/t/scrcpy", "S1", "usb", "app", "com.x", "Phone")
	has(t, app, "--new-display")
	has(t, app, "--start-app=com.x")
}

func TestScrcpyFindsProjectFolder(t *testing.T) {
	folder := t.TempDir()
	program := filepath.Join(folder, "scrcpy"+exe())
	if err := os.WriteFile(program, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	equal(t, scrcpyPath(folder), program)
	equal(t, scrcpyPath(program), program)
}

// iOS ----------------------------------------------------------------------------------------------------------------

func TestSimctl(t *testing.T) {
	sims := ParseSimctl(simctlText)
	equal(t, []any{sims[0]["udid"], sims[1]["udid"], len(sims)}, []any{"A2", "A1", 2})
	equal(t, []any{sims[0]["booted"], sims[0]["runtime"]}, []any{true, "iOS 18.2"})
	equal(t, ParseSimctl("not json"), []map[string]any{})
}

func TestDevicectl(t *testing.T) {
	text := `{"result": {"devices": [{"identifier": "X", "deviceProperties": {"name": "Ervin iPhone", "osVersionNumber": "18.1"}, "hardwareProperties": {"udid": "U1", "marketingName": "iPhone 15"}, "connectionProperties": {"transportType": "wired", "pairingState": "paired"}}]}}`
	equal(t, ParseDevicectl(text), []map[string]any{{"udid": "U1", "name": "Ervin iPhone", "model": "iPhone 15", "ios": "18.1",
		"connection": "wired", "paired": true, "developer_mode": "", "available": true, "hint": nil}})
}

func TestNotAMac(t *testing.T) {
	setup(t)
	system("linux")
	equal(t, xcodeReady().OK, false)
	equal(t, simulators(), []map[string]any{})
}

func TestUxplayAndSyslog(t *testing.T) {
	setup(t)
	equal(t, uxplayArgv("Laptop")[1:], []string{"-n", "Laptop", "-nh"})
	equal(t, uxplayArgv("")[2], receiverName())
	argv := syslogArgv("U1", "Shop")
	equal(t, argv[len(argv)-2:], []string{"-p", "Shop"})
	system("linux")
	if !strings.Contains(uxplayHint(), "apt install uxplay") {
		t.Error("Linux installs UxPlay with apt")
	}
	system("windows")
	if !strings.Contains(uxplayHint(), "Windows") {
		t.Error("Windows gets its own UxPlay note")
	}
}

// The page's routes with a stand-in project ------------------------------------------------------------------------

type standIn struct {
	facts   detect.Facts
	section map[string]any
}

func (p *standIn) Facts() detect.Facts           { return p.facts }
func (p *standIn) Section(string) map[string]any { return p.section }
func (p *standIn) ComposeDirs() []string         { return []string{} }
func (p *standIn) Resolve(path string) string    { return path }
func (p *standIn) mobile(rel, dir, framework, androidID string) {
	p.facts.Mobile = append(p.facts.Mobile, detect.Mobile{Dir: detect.Dir{Dir: dir, Rel: rel}, Framework: framework, Name: "App",
		AndroidID: androidID})
}

type started struct {
	key, title string
	argv       []string
	opts       jobs.Options
}

type fakeJobs struct{ started []started }

func (f *fakeJobs) Start(key string, argv []string, title string, opts jobs.Options) (jobs.Job, error) {
	f.started = append(f.started, started{key, title, argv, opts})
	return jobs.Job{Key: key}, nil
}
func (f *fakeJobs) Stop(string, bool) bool { return false }
func (f *fakeJobs) Running(string) bool    { return false }
func (f *fakeJobs) Get(string) *jobs.Job   { return nil }
func (f *fakeJobs) last() started          { return f.started[len(f.started)-1] }

func expoProject(manager string) (*standIn, *site, *fakeJobs) {
	p := &standIn{section: map[string]any{}}
	p.mobile("apps/mobile", "/p/apps/mobile", "expo", "com.example.app")
	p.facts.Node = []detect.Node{{Dir: detect.Dir{Dir: "/p/apps/mobile"}, Manager: manager}}
	j := &fakeJobs{}
	return p, &site{p, "abc", j}, j
}

func request(body map[string]any) *api.Request {
	return &api.Request{Body: body, Params: map[string]string{}}
}

func TestAppAndPorts(t *testing.T) {
	setup(t)
	p, _, _ := expoProject("bun")
	app := pickApp(p, "")
	equal(t, appID(p, app), "com.example.app")
	equal(t, tunnelPorts(p), []portLabel{{8081, "Metro"}})
	p.section = map[string]any{"tunnels": []any{8000.0, "8081"}, "app_id": "com.other"}
	equal(t, portNumbers(tunnelPorts(p)), []int{8000, 8081})
	equal(t, appID(p, app), "com.other")
}

func TestRunner(t *testing.T) {
	setup(t)
	which = fakeWhich
	equal(t, runner("bun"), []string{"/bin/bunx"})
	equal(t, runner("pnpm"), []string{"/bin/pnpm", "exec"})
	equal(t, runner("npm"), []string{"/bin/npx"})
}

func TestMetroLightMode(t *testing.T) {
	setup(t)
	_, s, j := expoProject("bun")
	which = fakeWhich
	metroRunning = func(work) bool { return false }
	lightMode = func() bool { return true }
	if _, err := metro(s, request(map[string]any{"action": "start"})); err != nil {
		t.Fatal(err)
	}
	job := j.last()
	equal(t, job.argv[:3], []string{"/bin/bunx", "expo", "start"})
	equal(t, job.argv[len(job.argv)-2:], []string{"--max-workers", "4"})
	equal(t, *job.opts.MemoryCap, [2]string{"4G", "6G"})
	equal(t, []bool{job.opts.LowerPriority, job.opts.Keep}, []bool{true, true})
	if !strings.HasSuffix(job.opts.Env["TMPDIR"], filepath.Join("metro", "abc")) {
		t.Errorf("Metro's cache is in %s", job.opts.Env["TMPDIR"])
	}
}

func TestWindowsBashScript(t *testing.T) {
	setup(t)
	system("windows")
	which = func(string) string { return "" }
	if _, err := scriptArgv("/p/dev-env/phone-on.sh"); err == nil {
		t.Error("a bash script needs bash on Windows")
	}
	system("linux")
	found, _ := scriptArgv("/p/x.sh")
	equal(t, found, []string{"/p/x.sh"})
}

func TestPackageNames(t *testing.T) {
	for _, ok := range []string{"system-images;android-36;google_apis;x86_64", "emulator", "platform-tools", "platforms;android-36"} {
		if !packageName.MatchString(ok) {
			t.Error(ok)
		}
	}
	for _, bad := range []string{"system-images;android-36;google_apis;x86_64 && rm -rf /", "--licenses", "", "emulator\n"} {
		if packageName.MatchString(bad) {
			t.Errorf("%q passed", bad)
		}
	}
}

// Emulator memory ----------------------------------------------------------------------------------------------------

const emulatorLogText = `INFO         | Android emulator version 37.2.13.0
INFO         | Increasing RAM size to 4096MB
USER_WARNING | Suggested minimum system RAM to run avd 'Medium_Phone_API_37.0' is 16384 MiB (available: 13652 MiB)
INFO         | Boot completed in 21000 ms
`

func TestEmulatorLog(t *testing.T) {
	said := parseEmulatorLog(emulatorLogText)
	equal(t, []int{*said.RAM, *said.Suggested, *said.Available}, []int{4096, 16384, 13652})
	equal(t, len(said.Notes), 2)
	if !strings.Contains(said.Notes[0], "4096 MB") || !strings.Contains(said.Notes[1], "16 GB") {
		t.Errorf("notes %q", said.Notes)
	}
	equal(t, parseEmulatorLog("INFO | nothing").Notes, []string{})
}

func TestRememberedPerImage(t *testing.T) {
	setup(t)
	image := "system-images/android-37.0/google_apis_playstore/x86_64/"
	equal(t, forcedRAM(image), (*int)(nil))
	rememberRAM(image, 4096)
	equal(t, *forcedRAM(image), 4096)
	equal(t, *forcedRAM(strings.ReplaceAll(image, "/", `\`)), 4096)
	equal(t, emulatorMemoryCap(4096), [2]string{"6144M", "7680M"})
}

func TestLightImages(t *testing.T) {
	setup(t)
	image := func(api, tag, abi string) *Image {
		found := &Image{API: api, Tag: tag, ABI: abi, Relative: "system-images/android-" + api + "/" + tag + "/" + abi + "/"}
		found.notes()
		return found
	}
	machine = func() string { return "x86_64" }
	equal(t, image("35", "google_apis", "x86_64").Light, true)
	heavy := image("37.0", "google_apis_playstore", "x86_64")
	equal(t, heavy.Light, false)
	has(t, heavy.Notes, "Play Store: heavier")
	rememberRAM("system-images/android-35/google_apis/x86_64/", 4096)
	equal(t, image("35", "google_apis", "x86_64").Light, false)
	if !strings.Contains(strings.Join(image("34", "google_apis", "arm64-v8a").Notes, " "), "very slow") {
		t.Error("another CPU type is very slow")
	}
	machine = func() string { return "arm64" }
	equal(t, recommendedPackage(), "system-images;android-35;google_apis;arm64-v8a")
}

func TestMemoryCheck(t *testing.T) {
	setup(t)
	image := "system-images/android-37.0/google_apis_playstore/x86_64/"
	memory = func() *plat.Mem { return &plat.Mem{Available: 9000, Total: 13652} }
	equal(t, memoryCheck("Phone", image, 2048)["warn"], false)
	rememberRAM(image, 4096)
	memory = func() *plat.Mem { return &plat.Mem{Available: 6000, Total: 13652} }
	check := memoryCheck("Phone", image, 2048)
	equal(t, []any{check["warn"], check["ram"], check["needed"]}, []any{true, 4096, 5632})
	words := check["text"].(string)
	if !strings.Contains(words, "5.9 GB of memory is free") || !strings.Contains(words, "raised by its Android image") {
		t.Errorf("text %q", words)
	}
	memory = func() *plat.Mem { return &plat.Mem{Available: 4000, Total: 8000} }
	equal(t, memoryCheck("X", "", 2048)["warn"], true)
	memory = func() *plat.Mem { return nil }
	equal(t, memoryCheck("Phone", image, 2048)["warn"], false)
}

// Builds per system ----------------------------------------------------------------------------------------------------

func TestGradle(t *testing.T) {
	setup(t)
	system("windows")
	cpuCount = func() int { return 16 }
	argv := gradleArgv(filepath.Join("C:", "app", "android"), "expo", "x86_64", true)
	if !strings.HasSuffix(argv[0], "gradlew.bat") {
		t.Errorf("wrapper %s", argv[0])
	}
	for _, flag := range []string{"--max-workers=6", "-PreactNativeArchitectures=x86_64", "-Dorg.gradle.daemon.idletimeout=600000"} {
		has(t, argv, flag)
	}
	system("mac")
	cpuCount = func() int { return 8 }
	argv = gradleArgv("/app/android", "android", "arm64-v8a", false)
	equal(t, argv[0], filepath.Join("/app/android", "gradlew"))
	has(t, argv, "--max-workers=8")
	if slices.ContainsFunc(argv, func(a string) bool { return strings.HasPrefix(a, "-PreactNative") }) {
		t.Error("a native Android app builds every architecture")
	}
	equal(t, prebuildArgv([]string{"/bin/bunx"}), []string{"/bin/bunx", "expo", "prebuild", "--platform", "android", "--no-install"})
}

func TestJavaOnWindows(t *testing.T) {
	setup(t)
	folder := t.TempDir()
	jdk := filepath.Join(folder, "Eclipse Adoptium", "jdk-21.0.5-hotspot")
	if err := os.MkdirAll(filepath.Join(jdk, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(jdk, "bin", "java.exe"), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	system("windows")
	t.Setenv("JAVA_HOME", "")
	t.Setenv("PROGRAMFILES", folder)
	studioJDK = func() string { return "" }
	equal(t, javaHome(), jdk)
}

func TestIOSRunCommands(t *testing.T) {
	setup(t)
	argv, _ := iosRunArgv("expo", []string{"/b/bunx"}, "U1", false)
	equal(t, argv, []string{"/b/bunx", "expo", "run:ios", "--device", "U1"})
	argv, _ = iosRunArgv("expo", []string{"/b/npx"}, "U1", true)
	equal(t, argv[len(argv)-1], "--no-bundler")
	argv, _ = iosRunArgv("react-native", []string{"/b/npx"}, "U1", false)
	equal(t, argv, []string{"/b/npx", "react-native", "run-ios", "--udid", "U1"})
	argv, _ = iosRunArgv("react-native", []string{"/b/npx"}, "U1", true)
	equal(t, argv[len(argv)-1], "--no-packager")
	which = func(string) string { return "/b/flutter" }
	argv, _ = iosRunArgv("flutter", nil, "U1", false)
	equal(t, argv, []string{"/b/flutter", "run", "-d", "U1"})
	if _, err := iosRunArgv("android", nil, "U1", false); err == nil {
		t.Error("Android has no iOS run command")
	}
}

func TestNativeXcode(t *testing.T) {
	device := xcodebuildArgv("-workspace", "/a/App.xcworkspace", "App", "U1", "/cache", false)
	equal(t, device[:8], []string{"xcodebuild", "-workspace", "/a/App.xcworkspace", "-scheme", "App", "-configuration", "Debug", "-destination"})
	has(t, device, "id=U1")
	has(t, device, "-allowProvisioningUpdates")
	equal(t, device[len(device)-1], "build")
	if slices.Contains(xcodebuildArgv("-project", "/a/App.xcodeproj", "App", "S1", "/c", true), "-allowProvisioningUpdates") {
		t.Error("a simulator needs no signing")
	}
	steps := installLaunchArgv("/c/App.app", "com.x", "U1", false)
	equal(t, steps[0][:5], []string{"xcrun", "devicectl", "device", "install", "app"})
	equal(t, steps[1][len(steps[1])-1], "com.x")
	equal(t, installLaunchArgv("/c/App.app", "com.x", "S1", true)[1], []string{"xcrun", "simctl", "launch", "S1", "com.x"})
	folder := t.TempDir()
	_ = os.MkdirAll(filepath.Join(folder, "App.xcodeproj"), 0o755)
	kind, path, _ := container(folder)
	equal(t, []string{kind, path}, []string{"-project", filepath.Join(folder, "App.xcodeproj")})
	_ = os.MkdirAll(filepath.Join(folder, "App.xcworkspace"), 0o755)
	kind, _, _ = container(folder)
	equal(t, kind, "-workspace")
	app := filepath.Join(folder, "Build", "Products", "Debug-iphoneos", "App.app")
	_ = os.MkdirAll(app, 0o755)
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleName</key>
	<string>App</string>
	<key>CFBundleIdentifier</key>
	<string>com.example.app</string>
</dict>
</plist>
`
	_ = os.WriteFile(filepath.Join(app, "Info.plist"), []byte(plist), 0o644)
	equal(t, builtApp(folder, false), app)
	equal(t, builtApp(folder, true), "")
	bundle, err := bundleID(app)
	equal(t, []any{bundle, err}, []any{"com.example.app", nil})
}

func TestXctraceAndDevicectlHints(t *testing.T) {
	text := "== Devices ==\nErvin MacBook (0000-1111-2222-3333-444455556666)\nErvin's iPhone (18.1) (00008110-001A2B3C4D5E6F70)\n== Simulators ==\niPhone 16 (18.2) (A1B2C3D4-0000-1111-2222-333344445555)\n"
	found := ParseXctrace(text)
	equal(t, len(found), 1)
	equal(t, []any{found[0]["name"], found[0]["ios"]}, []any{"Ervin's iPhone", "18.1"})
	text = `{"result": {"devices": [{"deviceProperties": {"name": "P", "developerModeStatus": "disabled"}, "hardwareProperties": {"udid": "U", "platform": "iOS"}, "connectionProperties": {"pairingState": "paired", "transportType": "localNetwork"}}, {"deviceProperties": {"name": "Watch"}, "hardwareProperties": {"udid": "W", "platform": "watchOS"}, "connectionProperties": {}}]}}`
	devices := ParseDevicectl(text)
	equal(t, len(devices), 1)
	if !strings.Contains(devices[0]["hint"].(string), "Developer Mode") {
		t.Error("Developer Mode off is explained")
	}
}

func TestMacRequirements(t *testing.T) {
	setup(t)
	system("mac")
	developerDir = func() string { return "/Library/Developer/CommandLineTools" }
	xcodeApp = func() bool { return false }
	which = func(string) string { return "" }
	found := map[string]map[string]any{}
	for _, r := range requirements("expo", "", "") {
		found[r["key"].(string)] = r
	}
	equal(t, found["xcode"]["ok"], false)
	for key, words := range map[string]string{"xcode-select": "xcode-select -s", "cocoapods": "brew install cocoapods", "team": "free Apple ID"} {
		if !strings.Contains(found[key]["hint"].(string), words) {
			t.Errorf("%s hint %q", key, found[key]["hint"])
		}
	}
	system("linux")
	equal(t, requirements("expo", "", ""), []map[string]any{})
}

func TestIOSBuildRoute(t *testing.T) {
	setup(t)
	p := &standIn{section: map[string]any{}}
	p.facts.Mobile = []detect.Mobile{{Dir: detect.Dir{Dir: "/p", Rel: "."}, Framework: "expo", Name: "App", IOSBundle: "com.x"}}
	p.facts.Node = []detect.Node{{Dir: detect.Dir{Dir: "/p"}, Manager: "npm"}}
	j := &fakeJobs{}
	s := &site{p, "p1", j}
	body := map[string]any{"action": "build", "udid": "U1", "target": "device"}
	system("linux")
	if _, err := iosAction(s, request(body)); err == nil {
		t.Error("no Mac, no iOS build")
	}
	ok := []map[string]any{}
	for _, key := range []string{"xcode", "xcode-select", "xcodebuild", "team"} {
		ok = append(ok, map[string]any{"key": key, "ok": true, "name": key, "hint": nil})
	}
	system("mac")
	checkXcode = func() ready { return ready{true, ""} }
	needs = func(string, string, string) []map[string]any { return ok }
	metroRunning = func(work) bool { return true }
	lightMode = func() bool { return true }
	which = fakeWhich
	if _, err := iosAction(s, request(body)); err != nil {
		t.Fatal(err)
	}
	job := j.last()
	equal(t, job.argv, []string{"/bin/npx", "expo", "run:ios", "--device", "U1", "--no-bundler"})
	equal(t, []bool{job.opts.LowerPriority, job.opts.Keep}, []bool{true, true})
	missing := append(slices.Clone(ok[:3]), map[string]any{"key": "team", "ok": false, "name": "Signing team", "hint": "Add your Apple ID"})
	needs = func(string, string, string) []map[string]any { return missing }
	if _, err := iosAction(s, request(body)); err == nil || !strings.Contains(err.Error(), "Signing team: Add your Apple ID") {
		t.Errorf("a missing team stops a device build: %v", err)
	}
}
