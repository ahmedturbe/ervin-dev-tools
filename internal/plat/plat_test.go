package plat

// Fixes for macOS and Windows, checked here with the system calls replaced.

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func write(t *testing.T, root, path, text string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(path))
	os.MkdirAll(filepath.Dir(full), 0o755)
	if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestMacJavaStubIsNotAJava(t *testing.T) {
	savedMac, savedWhich, savedReal, savedHome := Mac, javaWhich, javaRealPath, javaHomeAnswers
	defer func() { Mac, javaWhich, javaRealPath, javaHomeAnswers = savedMac, savedWhich, savedReal, savedHome }()
	Mac = true
	javaWhich = func(string) string { return "/usr/bin/java" }
	javaRealPath = func(path string) (string, error) { return path, nil }
	javaHomeAnswers = func() bool { return false } // "Unable to locate a Java Runtime."
	if got := JavaOnPath(); got != "" {
		t.Error("the stub was taken for a JDK:", got)
	}
	javaHomeAnswers = func() bool { return true }
	if got := JavaOnPath(); got != "/usr/bin/java" {
		t.Error("a JDK behind the stub was missed:", got)
	}
	javaWhich = func(string) string { return "/opt/jdk/bin/java" }
	javaHomeAnswers = func() bool { return false }
	if got := JavaOnPath(); got != "/opt/jdk/bin/java" {
		t.Error(got)
	}
}

func TestNvmDefaultFollowsLTSAliases(t *testing.T) {
	if Windows {
		t.Skip("nvm for Windows keeps no alias files (and * is no file name there)")
	}
	home := t.TempDir()
	for _, version := range []string{"v18.20.4", "v20.18.0", "v22.11.0", "v2.0.0"} {
		os.MkdirAll(filepath.Join(home, ".nvm", "versions", "node", version, "bin"), 0o755)
	}
	write(t, home, ".nvm/alias/default", "lts/*\n")
	write(t, home, ".nvm/alias/lts/*", "lts/jod\n")
	write(t, home, ".nvm/alias/lts/jod", "v22.11.0\n")
	saved := Home
	Home = home
	defer func() { Home = saved }()
	bin := func(version string) []string {
		return []string{filepath.Join(home, ".nvm", "versions", "node", version, "bin")}
	}
	for _, c := range [][2]string{{"", "v22.11.0"}, {"node\n", "v22.11.0"}, {"20\n", "v20.18.0"}, {"2\n", "v2.0.0"}} {
		if c[0] != "" {
			write(t, home, ".nvm/alias/default", c[0])
		}
		if got := NvmDefaultBin(); !slices.Equal(got, bin(c[1])) {
			t.Errorf("default %q: %v", c[0], got)
		}
	}
}

func TestWindowsScriptLineKeepsShellTextInOneArgument(t *testing.T) {
	line := WindowsScriptLine([]string{"docker", "compose", "exec", "db", "sh", "-c", "command -v bash >/dev/null 2>&1; exec sh", "100%"})
	if !strings.Contains(line, `"command -v bash >/dev/null 2>&1; exec sh"`) {
		t.Error(line)
	}
	if !strings.HasSuffix(line, "100%%") {
		t.Error("a % is doubled in a .cmd file:", line)
	}
}

func TestInsideAndSameFolder(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "a", "b"), 0o755)
	if !Inside(filepath.Join(root, "a", "b"), filepath.Join(root, "a")) || Inside(filepath.Join(root, "ab"), filepath.Join(root, "a")) {
		t.Error("Inside")
	}
	if !SameFolder(filepath.Join(root, "a", "..", "a"), filepath.Join(root, "a")) {
		t.Error("SameFolder")
	}
}

func TestInsideAFolderThatIsNotThereYet(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "real")
	os.MkdirAll(real, 0o755)
	link := filepath.Join(root, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skip("no symlinks here:", err)
	}
	// The home folder reached through a symlink (macOS: /var → /private/var), a backup folder not made yet.
	if !Inside(filepath.Join(link, "backups", "new"), real) || !Inside(filepath.Join(real, "backups"), link) {
		t.Error("a missing folder below a symlink is inside the symlink's target")
	}
	if Inside(filepath.Join(root, "other", "new"), link) {
		t.Error("a missing folder elsewhere is not inside")
	}
}
