package config

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
	"github.com/ahmedturbe/ervin-dev-tools/internal/testutil"
)

func TestMain(m *testing.M) {
	temp, _ := os.MkdirTemp("", "edt-config-test-")
	plat.Config = filepath.Join(temp, "config")
	UserFile = filepath.Join(plat.Config, "workspaces.json")
	code := m.Run()
	os.RemoveAll(temp)
	os.Exit(code)
}

func count(settings Settings, folder string) int {
	n := 0
	for _, w := range settings.Workspaces {
		if plat.SameFolder(w.Path, folder) {
			n++
		}
	}
	return n
}

func TestWorkspacesAndOverrides(t *testing.T) {
	folder := t.TempDir()
	testutil.Write(t, folder, ".edt.json", `{"name": "Mine", "variables": {"INFRA": "infra"},
		"containers": {"compose_dirs": ["${INFRA}"], "start": "${FOLDER}/up.sh"}}`)
	if _, err := AddWorkspace(folder, ""); err != nil {
		t.Fatal(err)
	}
	AddWorkspace(folder, "")
	if n := count(Load(), folder); n != 1 {
		t.Error("added twice is still once:", n)
	}
	containers := ProjectOverrides(folder)["containers"].(map[string]any)
	if testutil.JSON(containers["compose_dirs"]) != `["infra"]` || containers["start"] != folder+"/up.sh" {
		t.Error(containers)
	}
	if got := Resolve(folder, "infra"); got != filepath.Join(folder, "infra") {
		t.Error(got)
	}
	RemoveWorkspace(folder)
	if count(Load(), folder) != 0 {
		t.Error("not removed")
	}
}

func TestTheSameFolderIsAddedOnce(t *testing.T) {
	root := t.TempDir()
	work := filepath.Join(root, "work")
	os.Mkdir(work, 0o755)
	other := work
	if runtime.GOOS != "windows" {
		other = filepath.Join(root, "link")
		os.Symlink(work, other)
	}
	AddWorkspace(work, "")
	settings, err := AddWorkspace(other, "")
	if err != nil {
		t.Fatal(err)
	}
	if count(settings, work) != 1 || settings.Last == nil || *settings.Last != work {
		t.Error(settings)
	}
}

func TestABrokenFileIsReported(t *testing.T) {
	folder := t.TempDir()
	testutil.Write(t, folder, ".edt.json", "{not json")
	if _, ok := ProjectOverrides(folder)["_error"]; !ok {
		t.Error("no _error")
	}
}
