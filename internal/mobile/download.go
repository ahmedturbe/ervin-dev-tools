package mobile

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"hash"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ahmedturbe/ervin-dev-tools/internal/api"
	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
)

// Downloads and the debug build: run as jobs (`edt android …`), they print progress lines for the log drawer.

var repositoryURLs = []string{"https://dl.google.com/android/repository/repository2-3.xml",
	"https://dl.google.com/android/repository/repository2-1.xml"}

const (
	repositoryBase = "https://dl.google.com/android/repository/"
	scrcpyRelease  = "https://api.github.com/repos/Genymobile/scrcpy/releases/latest"
	userAgent      = "android-tools-fetch"
)

func say(format string, args ...any) { fmt.Printf(format+"\n", args...) }

func httpGet(url string, timeout time.Duration) ([]byte, error) {
	request, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", userAgent)
	response, err := (&http.Client{Timeout: timeout}).Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode >= 400 {
		return nil, fmt.Errorf("HTTP Error %d: %s", response.StatusCode, http.StatusText(response.StatusCode))
	}
	return io.ReadAll(response.Body)
}

// download writes a file with progress lines for the log drawer.
func download(url, target, label string) error {
	request, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return err
	}
	request.Header.Set("User-Agent", userAgent)
	// No overall time limit: a big file on a slow line takes long; a stalled connection still ends.
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, ResponseHeaderTimeout: 60 * time.Second,
		DialContext: (&net.Dialer{Timeout: 60 * time.Second}).DialContext}}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode >= 400 {
		return fmt.Errorf("HTTP Error %d: %s", response.StatusCode, http.StatusText(response.StatusCode))
	}
	file, err := os.Create(target)
	if err != nil {
		return err
	}
	defer file.Close()
	total := response.ContentLength
	var done, shown int64 = 0, -10
	buffer := make([]byte, 256*1024)
	for {
		n, readErr := response.Body.Read(buffer)
		if n > 0 {
			if _, err := file.Write(buffer[:n]); err != nil {
				return err
			}
			done += int64(n)
			if total > 0 && done*100/total >= shown+10 {
				shown = done * 100 / total
				say("  %s: %d%% of %.0f MB", label, shown, float64(total)/1048576)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	say("  %s: downloaded (%.1f MB)", label, float64(done)/1048576)
	return nil
}

func fileHash(path, algorithm string) (string, error) {
	var digest hash.Hash = sha1.New()
	if algorithm == "sha256" {
		digest = sha256.New()
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	if _, err := io.Copy(digest, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

// inside says whether a name from an archive lands inside base.
func inside(base, name string) bool {
	if filepath.IsAbs(name) || filepath.VolumeName(name) != "" {
		return false
	}
	root := filepath.Clean(base)
	target := filepath.Clean(filepath.Join(root, name))
	return target == root || strings.HasPrefix(target, root+string(filepath.Separator))
}

// extract unpacks a .zip or .tar.gz, refusing paths that would land outside target, keeping executable bits.
func extract(archive, target string) error {
	if err := os.MkdirAll(target, 0o755); err != nil {
		return err
	}
	if strings.HasSuffix(archive, ".zip") {
		return extractZip(archive, target)
	}
	return extractTar(archive, target)
}

func extractZip(archive, target string) error {
	zipped, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer zipped.Close()
	for _, member := range zipped.File {
		if !inside(target, member.Name) {
			return fmt.Errorf("Unsafe path in the archive: %s", member.Name)
		}
	}
	for _, member := range zipped.File {
		path := filepath.Join(target, member.Name)
		if member.FileInfo().IsDir() {
			if err := os.MkdirAll(path, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		mode := member.Mode().Perm()
		if mode == 0 || plat.Windows {
			mode = 0o644
		}
		if err := writeMember(path, mode, member.Open); err != nil {
			return err
		}
	}
	return nil
}

func writeMember(path string, mode os.FileMode, open func() (io.ReadCloser, error)) error {
	source, err := open()
	if err != nil {
		return err
	}
	defer source.Close()
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(file, source); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Chmod(path, mode)
}

func extractTar(archive, target string) error {
	members := []*tar.Header{}
	err := walkTar(archive, func(header *tar.Header, _ io.Reader) error {
		if !inside(target, header.Name) {
			return fmt.Errorf("Unsafe path in the archive: %s", header.Name)
		}
		switch header.Typeflag {
		case tar.TypeSymlink:
			if !inside(target, filepath.Join(filepath.Dir(header.Name), header.Linkname)) {
				return fmt.Errorf("Unsafe path in the archive: %s", header.Name)
			}
		case tar.TypeLink:
			if !inside(target, header.Linkname) {
				return fmt.Errorf("Unsafe path in the archive: %s", header.Name)
			}
		case tar.TypeChar, tar.TypeBlock, tar.TypeFifo:
			return fmt.Errorf("Device file in the archive: %s", header.Name)
		}
		members = append(members, header)
		return nil
	})
	if err != nil {
		return err
	}
	return walkTar(archive, func(header *tar.Header, content io.Reader) error {
		path := filepath.Join(target, header.Name)
		switch header.Typeflag {
		case tar.TypeDir:
			return os.MkdirAll(path, 0o755)
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(header.Mode).Perm() &^ 0o022
			if mode == 0 {
				mode = 0o644
			}
			return writeMember(path, mode, func() (io.ReadCloser, error) { return io.NopCloser(content), nil })
		case tar.TypeSymlink:
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
			return os.Symlink(header.Linkname, path)
		case tar.TypeLink:
			return os.Link(filepath.Join(target, header.Linkname), path)
		}
		return nil
	})
}

func walkTar(archive string, visit func(*tar.Header, io.Reader) error) error {
	file, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer file.Close()
	unzipped, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	reader := tar.NewReader(unzipped)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if err := visit(header, reader); err != nil {
			return err
		}
	}
}

var sha256Line = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ParseSHA256Sums reads a SHA256SUMS file: {file name: hash}.
func ParseSHA256Sums(text string) map[string]string {
	sums := map[string]string{}
	for _, line := range splitLines(text) {
		parts := strings.Fields(line)
		if len(parts) == 2 && sha256Line.MatchString(parts[0]) {
			sums[strings.TrimLeft(parts[1], "*")] = parts[0]
		}
	}
	return sums
}

// moveInto moves every entry of folder into tools, replacing what is there.
func moveInto(folder, tools string) error {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		destination := filepath.Join(tools, entry.Name())
		if err := os.RemoveAll(destination); err != nil {
			return err
		}
		if err := os.Rename(filepath.Join(folder, entry.Name()), destination); err != nil {
			return err
		}
	}
	return nil
}

// getScrcpy installs the latest official scrcpy release for this computer, its SHA-256 checked against the
// release's own list.
func getScrcpy(tools string) (string, error) {
	say("Asking GitHub for the latest scrcpy release…")
	data, err := httpGet(scrcpyRelease, 30*time.Second)
	if err != nil {
		return "", err
	}
	var release struct {
		Tag    string `json:"tag_name"`
		Assets []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(data, &release); err != nil {
		return "", err
	}
	assets := map[string]string{}
	names := []string{}
	for _, asset := range release.Assets {
		assets[asset.Name] = asset.URL
		names = append(names, asset.Name)
	}
	name := scrcpyAsset(names)
	if name == "" {
		return "", errors.New("No official scrcpy build for this computer. " + scrcpyInstallHint())
	}
	sumsName := ""
	for _, candidate := range names {
		if strings.HasPrefix(strings.ToUpper(candidate), "SHA256SUMS") {
			sumsName = candidate
			break
		}
	}
	if sumsName == "" {
		return "", errors.New("The release has no SHA256SUMS file to check the download against.")
	}
	sumsText, err := httpGet(assets[sumsName], 30*time.Second)
	if err != nil {
		return "", err
	}
	sums := ParseSHA256Sums(strings.ToValidUTF8(string(sumsText), "�"))
	if sums[name] == "" {
		return "", fmt.Errorf("%s is not in the release's SHA256SUMS.", name)
	}
	if err := os.MkdirAll(tools, 0o755); err != nil {
		return "", err
	}
	temporary, err := os.MkdirTemp(tools, "download-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(temporary)
	archive := filepath.Join(temporary, name)
	say("Downloading %s (%s)", name, release.Tag)
	if err := download(assets[name], archive, name); err != nil {
		return "", err
	}
	got, err := fileHash(archive, "sha256")
	if err != nil {
		return "", err
	}
	if got != sums[name] {
		return "", fmt.Errorf("Checksum mismatch for %s: expected %s, got %s. Nothing was installed.", name, sums[name], got)
	}
	say("  SHA-256 matches the release.")
	unpacked := filepath.Join(temporary, "unpacked")
	if err := extract(archive, unpacked); err != nil {
		return "", err
	}
	if err := moveInto(unpacked, tools); err != nil {
		return "", err
	}
	found, _ := filepath.Glob(filepath.Join(tools, "scrcpy*", "scrcpy"+exe()))
	slices.Sort(found)
	if len(found) == 0 {
		return "", errors.New("Unpacked, but no scrcpy program was found in it.")
	}
	path := found[len(found)-1]
	say("scrcpy is ready: %s", path)
	return path, nil
}

func hostOS() string {
	switch {
	case plat.Mac:
		return "macosx"
	case plat.Windows:
		return "windows"
	}
	return "linux"
}

// node is an XML element with its attributes (by local name), text and children.
type node struct {
	name     string
	attrs    map[string]string
	text     string
	children []*node
}

func parseXML(data []byte) (*node, error) {
	decoder := xml.NewDecoder(strings.NewReader(string(data)))
	var root *node
	stack := []*node{}
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := token.(type) {
		case xml.StartElement:
			n := &node{name: t.Name.Local, attrs: map[string]string{}}
			for _, attr := range t.Attr {
				if attr.Name.Space == "" || attr.Name.Space == "xmlns" {
					n.attrs[attr.Name.Local] = attr.Value
				}
			}
			if len(stack) > 0 {
				parent := stack[len(stack)-1]
				parent.children = append(parent.children, n)
			} else {
				root = n
			}
			stack = append(stack, n)
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].text += string(t)
			}
		}
	}
	if root == nil {
		return nil, errors.New("no element")
	}
	return root, nil
}

// all is the element and every element under it, in document order.
func (n *node) all() []*node {
	found := []*node{n}
	for _, child := range n.children {
		found = append(found, child.all()...)
	}
	return found
}

func (n *node) child(name string) *node {
	for _, child := range n.children {
		if child.name == name {
			return child
		}
	}
	return nil
}

// Archive is a package's download in Google's SDK repository.
type Archive struct {
	URL, Checksum, Type, Version string
	Size                         int64
}

// ParseRepository finds the archive of a package for this computer in Google's SDK repository XML.
func ParseRepository(data []byte, pkg, osName string) (*Archive, error) {
	if osName == "" {
		osName = hostOS()
	}
	root, err := parseXML(data)
	if err != nil {
		return nil, err
	}
	for _, remote := range root.all() {
		if remote.name != "remotePackage" || remote.attrs["path"] != pkg {
			continue
		}
		otherChannel := false
		for _, child := range remote.children {
			if ref, ok := child.attrs["ref"]; child.name == "channelRef" && ok && ref != "channel-0" {
				otherChannel = true
			}
		}
		if otherChannel {
			continue
		}
		version := []string{}
		if revision := remote.child("revision"); revision != nil {
			for _, part := range revision.children {
				if part.name == "major" || part.name == "minor" || part.name == "micro" {
					version = append(version, part.text)
				}
			}
		}
		for _, archive := range remote.all() {
			if archive.name != "archive" {
				continue
			}
			values := map[string]*node{}
			for _, element := range archive.all() {
				values[element.name] = element
			}
			if host := values["host-os"]; host != nil && strings.TrimSpace(host.text) != osName {
				continue
			}
			complete := values["complete"]
			if complete == nil {
				continue
			}
			checksum, url := complete.child("checksum"), complete.child("url")
			if url == nil || checksum == nil {
				continue
			}
			var size int64
			if sizeNode := complete.child("size"); sizeNode != nil {
				size, _ = strconv.ParseInt(strings.TrimSpace(sizeNode.text), 10, 64)
			}
			return &Archive{URL: repositoryBase + strings.TrimSpace(url.text), Checksum: strings.ToLower(strings.TrimSpace(checksum.text)),
				Type: orText(checksum.attrs["type"], "sha1"), Size: size, Version: strings.Join(version, ".")}, nil
		}
	}
	return nil, nil
}

// getCmdlineTools installs Google's SDK command-line tools (sdkmanager, avdmanager) into the SDK, so Android
// Studio isn't needed to install or update system images, the emulator or platform-tools.
func getCmdlineTools(sdkDir string) (string, error) {
	if sdkDir == "" {
		sdkDir = sdk()
	}
	var found *Archive
	for _, url := range repositoryURLs {
		say("Reading %s", url)
		data, err := httpGet(url, 60*time.Second)
		if err == nil {
			found, err = ParseRepository(data, "cmdline-tools;latest", "")
		}
		if err != nil {
			say("  could not read it: %s", err)
			continue
		}
		if found != nil {
			break
		}
	}
	if found == nil {
		return "", errors.New("Google's SDK list has no command-line tools for this computer.")
	}
	folder := filepath.Join(sdkDir, "cmdline-tools")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return "", err
	}
	temporary, err := os.MkdirTemp(folder, "download-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(temporary)
	name := found.URL[strings.LastIndex(found.URL, "/")+1:]
	archive := filepath.Join(temporary, name)
	say("Downloading command-line tools %s", found.Version)
	if err := download(found.URL, archive, name); err != nil {
		return "", err
	}
	algorithm := "sha1"
	if found.Type == "sha256" {
		algorithm = "sha256"
	}
	got, err := fileHash(archive, algorithm)
	if err != nil {
		return "", err
	}
	if got != found.Checksum {
		return "", fmt.Errorf("Checksum mismatch: expected %s, got %s. Nothing was installed.", found.Checksum, got)
	}
	say("  %s matches Google's list.", strings.ToUpper(found.Type))
	unpacked := filepath.Join(temporary, "unpacked")
	if err := extract(archive, unpacked); err != nil {
		return "", err
	}
	source := filepath.Join(unpacked, "cmdline-tools")
	if !isDir(source) {
		return "", errors.New("The archive has no cmdline-tools folder.")
	}
	latest := filepath.Join(folder, "latest")
	if err := os.RemoveAll(latest); err != nil {
		return "", err
	}
	if err := os.Rename(source, latest); err != nil {
		return "", err
	}
	tool := filepath.Join(latest, "bin", "sdkmanager")
	if plat.Windows {
		tool += ".bat"
	}
	say("Command-line tools are ready: %s", tool)
	if javaPath() == "" {
		say("Note: sdkmanager needs Java 17 or newer (e.g. sudo apt install openjdk-21-jdk-headless, brew install openjdk, or Temurin).")
	}
	return tool, nil
}

// Debug build (run as a job) ---------------------------------------------------------------------------------------

func gitClean(folder, name string) bool {
	if which("git") == "" {
		return false
	}
	tracked := runCommand(plat.Cmd{Argv: []string{"git", "--no-optional-locks", "ls-files", "--error-unmatch", name}, Dir: folder, Timeout: 8 * time.Second})
	return tracked.OK() && runCommand(plat.Cmd{Argv: []string{"git", "--no-optional-locks", "diff", "--quiet", "--", name}, Dir: folder, Timeout: 8 * time.Second}).OK()
}

func prebuildArgv(runner []string) []string {
	return append(slices.Clone(runner), "expo", "prebuild", "--platform", "android", "--no-install")
}

// gradleArgv is gradlew (gradlew.bat on Windows) :app:installDebug, capped in light mode and built for one CPU
// architecture.
func gradleArgv(androidDir, framework, abi string, light bool) []string {
	gradlew := filepath.Join(androidDir, "gradlew")
	if plat.Windows {
		gradlew += ".bat"
	}
	workers := cpuCount()
	if light {
		workers = max(2, min(6, cpuCount()/2))
	}
	argv := []string{gradlew, ":app:installDebug", fmt.Sprintf("--max-workers=%d", workers), "-Dorg.gradle.jvmargs=-Xmx4g -XX:MaxMetaspaceSize=1g"}
	if light {
		// The Gradle daemon holds a few GB; let it go after ten idle minutes instead of three hours.
		argv = append(argv, "-Dorg.gradle.daemon.idletimeout=600000")
	}
	if (framework == "expo" || framework == "react-native") && abi != "" {
		// One CPU architecture instead of four: a much shorter native build.
		argv = append(argv, "-PreactNativeArchitectures="+abi)
	}
	return argv
}

// call runs a command with its output in the job's log, like Python's subprocess.call.
func call(argv []string, dir string, env []string) int {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir, cmd.Env = dir, env
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return max(1, exit.ExitCode())
		}
		say("%s", err)
		return 127
	}
	return 0
}

func withEnv(env []string, values map[string]string) []string {
	found := slices.Clone(env)
	for key, value := range values {
		found = append(found, key+"="+value)
	}
	return found
}

// buildApp prebuilds when an Expo app has no android/ folder yet, then runs gradlew :app:installDebug on the
// chosen device. The same on Linux, macOS and Windows: only the wrapper's name and the JDK's place differ.
func buildApp(appDir, framework string, runner []string, serial string, light bool) int {
	androidDir := filepath.Join(appDir, "android")
	if framework == "android" {
		androidDir = appDir
	}
	extra := map[string]string{}
	if serial != "" {
		extra["ANDROID_SERIAL"] = serial
	}
	if home := javaHome(); home != "" {
		extra["JAVA_HOME"] = home
	}
	env := withEnv(os.Environ(), extra)
	if framework == "expo" && !isDir(androidDir) {
		// Prebuild writes android.package into app.json; keep that out of a clean tracked file so pulls stay clean.
		clean := gitClean(appDir, "app.json")
		say("== expo prebuild (first build: makes the android/ folder)")
		code := call(prebuildArgv(runner), appDir, withEnv(env, map[string]string{"CI": "1"}))
		if clean {
			runCommand(plat.Cmd{Argv: []string{"git", "restore", "app.json"}, Dir: appDir, Timeout: 10 * time.Second})
		}
		if code != 0 {
			return code
		}
	}
	abi := ""
	if serial != "" {
		abi = strings.TrimSpace(adb(serial, 6*time.Second, "shell", "getprop", "ro.product.cpu.abi").Out)
	}
	argv := gradleArgv(androidDir, framework, abi, light)
	gradlew := argv[0]
	if !isFile(gradlew) {
		say("No Gradle wrapper in %s", androidDir)
		return 1
	}
	if !plat.Windows && !executable(gradlew) {
		_ = os.Chmod(gradlew, 0o755)
	}
	if javaHome() == "" && javaOnPath() == "" {
		say("No Java found: install a JDK 17+ (see Tools) or set JAVA_HOME.")
		return 1
	}
	shown := slices.Clone(argv)
	shown[0] = filepath.Base(shown[0])
	say("== %s", strings.Join(shown, " "))
	return call(argv, androidDir, env)
}

// lanIP is this computer's address on the local network (a UDP socket is only pointed at a public address;
// nothing is sent).
func lanIP() string {
	conn, err := net.Dial("udp", "192.0.2.1:9")
	if err != nil {
		return ""
	}
	defer conn.Close()
	address := conn.LocalAddr().(*net.UDPAddr).IP.String()
	if strings.HasPrefix(address, "127.") {
		return ""
	}
	return address
}

// androidCommand is `edt android get-scrcpy | get-cmdline-tools [--sdk DIR] | build --dir DIR --framework NAME
// [--serial S] [--light] [-- runner…]`.
func androidCommand(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "edt android: get-scrcpy, get-cmdline-tools or build")
		return 2
	}
	flags := flag.NewFlagSet("edt android "+args[0], flag.ContinueOnError)
	sdkDir := flags.String("sdk", "", "")
	dir := flags.String("dir", "", "")
	framework := flags.String("framework", "", "")
	serial := flags.String("serial", "", "")
	light := flags.Bool("light", false, "")
	if err := flags.Parse(args[1:]); err != nil {
		return 2
	}
	var err error
	switch args[0] {
	case "get-scrcpy":
		_, err = getScrcpy(plat.Tools)
	case "get-cmdline-tools":
		_, err = getCmdlineTools(*sdkDir)
	case "build":
		if *dir == "" || *framework == "" {
			fmt.Fprintln(os.Stderr, "edt android build: --dir and --framework are needed")
			return 2
		}
		return buildApp(*dir, *framework, flags.Args(), *serial, *light)
	default:
		fmt.Fprintf(os.Stderr, "edt android: unknown command %s\n", args[0])
		return 2
	}
	if err != nil {
		say("Stopped: %s", err)
		return 1
	}
	return 0
}

func init() { api.Command("android", androidCommand) }
