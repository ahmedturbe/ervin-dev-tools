package jobs

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
)

// The jobs run this test binary again as a stand-in server: EDT_JOBS_HELPER says what it does.
func TestMain(m *testing.M) {
	switch os.Getenv("EDT_JOBS_HELPER") {
	case "server":
		fmt.Println("Local: \x1b[32mhttp://localhost:5199/\x1b[0m")
		fmt.Println("žđ 100%")
		time.Sleep(60 * time.Second)
		os.Exit(0)
	case "sleeper":
		time.Sleep(30 * time.Second)
		os.Exit(0)
	case "done":
		os.Exit(0)
	}
	temp, _ := os.MkdirTemp("", "edt-jobs-test-")
	plat.Cache = filepath.Join(temp, "cache")
	code := m.Run()
	os.RemoveAll(temp)
	os.Exit(code)
}

func helper(mode string) ([]string, Options) {
	return []string{os.Args[0]}, Options{Env: map[string]string{"EDT_JOBS_HELPER": mode}}
}

func TestStartLogURLStop(t *testing.T) {
	jobs := New(fmt.Sprint("test-", time.Now().UnixNano()))
	argv, opts := helper("server")
	if _, err := jobs.Start("server", argv, "test server", opts); err != nil {
		t.Fatal(err)
	}
	argv, opts = helper("done")
	if _, err := jobs.Start("server", argv, "again", opts); err == nil {
		t.Error("a running job was started twice")
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if job := jobs.Get("server"); job != nil && job.URL != nil {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if job := jobs.Get("server"); job == nil || job.URL == nil || *job.URL != "http://localhost:5199/" {
		t.Fatal("no URL found in the log", job)
	}
	log := jobs.ReadLog("server", 0)
	if !strings.Contains(log.Text, "žđ 100%") || strings.Contains(log.Text, "\x1b") {
		t.Errorf("%q", log.Text)
	}
	if !jobs.Stop("server", true) || jobs.Running("server") {
		t.Error("not stopped")
	}
	if text := jobs.ReadLog("server", 0).Text; !strings.Contains(text, "── stopped ──") {
		t.Errorf("%q", text)
	}
	// A later read from past the end starts again.
	if again := jobs.ReadLog("server", log.Offset+1_000_000); !again.Reset {
		t.Error("no reset")
	}
}

func TestFoundAgainAfterRestart(t *testing.T) {
	key := fmt.Sprint("test-", time.Now().UnixNano())
	argv, opts := helper("sleeper")
	if _, err := New(key).Start("sleeper", argv, "sleeper", opts); err != nil {
		t.Fatal(err)
	}
	second := New(key)
	if !second.Running("sleeper") {
		t.Error("a job of an earlier app is found again")
	}
	second.Stop("sleeper", true)
	if New(key).Running("sleeper") {
		t.Error("still running")
	}
}

func TestUTF8Cut(t *testing.T) {
	data := []byte("ab€")
	if CompleteUTF8(data[:len(data)-1]) != 2 || CompleteUTF8(data) != len(data) {
		t.Error(CompleteUTF8(data[:len(data)-1]), CompleteUTF8(data))
	}
}
