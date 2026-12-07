package presets

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
	"github.com/ahmedturbe/ervin-dev-tools/internal/testutil"
)

func TestDiscoveryFindsAProjectOnceHoweverItIsReached(t *testing.T) {
	if plat.Windows {
		t.Skip("symlinks need extra rights on Windows")
	}
	home := t.TempDir()
	testutil.Write(t, home, ".config/presets/shop.json", `{"match": {"compose_name": "shop"}, "name": "Shop"}`)
	testutil.Write(t, home, "projects/shop/infra/compose.yml", "name: shop\nservices: {}\n")
	testutil.Write(t, home, "projects/shop/api/composer.json", "{}")
	os.Symlink(filepath.Join(home, "projects"), filepath.Join(home, "code"))
	savedHome, savedConfig, savedTool := plat.Home, plat.Config, toolHome
	defer func() { plat.Home, plat.Config, toolHome = savedHome, savedConfig, savedTool }()
	// The app's own folder is searched too; here it is inside the stand-in home, not the test binary's /tmp.
	plat.Home, plat.Config, toolHome = home, filepath.Join(home, ".config"), filepath.Join(home, "apps", "edt")
	keys := []string{}
	for _, found := range Discover(4000) {
		keys = append(keys, plat.FolderKey(found.Path))
		if found.Preset != "shop" || found.Name != "Shop" {
			t.Error(found)
		}
	}
	if want := []string{plat.FolderKey(filepath.Join(home, "projects", "shop"))}; !slices.Equal(keys, want) {
		t.Error(keys, want)
	}
}
