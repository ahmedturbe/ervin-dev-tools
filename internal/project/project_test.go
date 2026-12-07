package project

// Presets are the user's own files in the config folder; none ship with the tool.

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ahmedturbe/ervin-dev-tools/internal/config"
	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
	"github.com/ahmedturbe/ervin-dev-tools/internal/presets"
	"github.com/ahmedturbe/ervin-dev-tools/internal/testutil"
)

const shopPreset = `{"match": {"compose_name": "shop"}, "name": "Shop",
	"containers": {"compose_dirs": ["${COMPOSE_DIR}"], "services": ["postgres", "api"]},
	"mobile": {"app_id": "com.example.shop", "tunnels": [8000, 8081]}}`

func TestMain(m *testing.M) {
	temp, _ := os.MkdirTemp("", "edt-project-test-")
	plat.Config, plat.Cache = filepath.Join(temp, "config"), filepath.Join(temp, "cache")
	config.UserFile = filepath.Join(plat.Config, "workspaces.json")
	os.MkdirAll(filepath.Join(plat.Config, "presets"), 0o755)
	os.WriteFile(filepath.Join(plat.Config, "presets", "shop.json"), []byte(shopPreset), 0o644)
	code := m.Run()
	os.RemoveAll(temp)
	os.Exit(code)
}

func TestAUserPresetIsKnownByItsComposeName(t *testing.T) {
	root := t.TempDir()
	testutil.Write(t, root, "infra-renamed/docker-compose.yml", "name: shop\nservices: {}\n")
	testutil.Write(t, root, "web/package.json", `{"name": "x", "dependencies": {"expo": "54"}}`)
	p := newProject(root, "")
	if p.Name() != "Shop" || p.preset != "shop" {
		t.Error(p.Name(), p.preset)
	}
	if dirs := p.ComposeDirs(); !slices.Equal(dirs, []string{filepath.Join(root, "infra-renamed")}) {
		t.Error(dirs)
	}
	if id := p.Section("mobile")["app_id"]; id != "com.example.shop" {
		t.Error(id)
	}
}

func TestOwnFileWinsKeyByKey(t *testing.T) {
	root := t.TempDir()
	testutil.Write(t, root, "compose.yml", "name: shop\nservices: {}\n")
	testutil.Write(t, root, ".edt.json", `{"name": "Mine", "mobile": {"tunnels": [9000]}}`)
	p := newProject(root, "")
	mobile := p.Section("mobile")
	if p.Name() != "Mine" || testutil.JSON(mobile["tunnels"]) != "[9000]" {
		t.Error(p.Name(), mobile)
	}
	if mobile["app_id"] != "com.example.shop" {
		t.Error("the rest of the preset stays:", mobile)
	}
}

func TestOtherProjectsGetNoPreset(t *testing.T) {
	root := t.TempDir()
	testutil.Write(t, root, "compose.yml", "name: blog\nservices: {}\n")
	p := newProject(root, "")
	if p.preset != "" || len(p.Overrides()) != 0 {
		t.Error(p.preset, p.Overrides())
	}
}

func TestNoPresetsShipWithTheTool(t *testing.T) {
	names := []string{}
	for _, preset := range presets.All() {
		names = append(names, preset["_preset"].(string))
	}
	if !slices.Equal(names, []string{"shop"}) {
		t.Error("only the user's own preset:", names)
	}
}
