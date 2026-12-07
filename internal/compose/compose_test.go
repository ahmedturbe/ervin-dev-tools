package compose

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
	"github.com/ahmedturbe/ervin-dev-tools/internal/testutil"
)

func TestServicesAndKinds(t *testing.T) {
	data := map[string]any{"services": map[string]any{
		"db": map[string]any{"image": "postgis/postgis:18-3.6", "ports": []any{map[string]any{"published": "5432", "target": 5432.0, "host_ip": "127.0.0.1", "protocol": "tcp"}},
			"environment": map[string]any{"POSTGRES_PASSWORD": "x"}},
		"cache": map[string]any{"image": "valkey/valkey:8"},
		"mail":  map[string]any{"image": "axllent/mailpit:v1", "ports": []any{map[string]any{"published": "8025", "target": 8025.0}}},
		"api":   map[string]any{"build": map[string]any{"context": "."}, "ports": []any{map[string]any{"published": "8000", "target": 8000.0}}, "environment": []any{"A=1", "B"}},
		"gdal":  map[string]any{"image": "ghcr.io/osgeo/gdal:ubuntu", "profiles": []any{"tools"}},
	}}
	services := map[string]Service{}
	for _, s := range Services(data) {
		services[s.Name] = s
	}
	kind := func(name string) string {
		if k := services[name].Kind; k != nil {
			return *k
		}
		return ""
	}
	if kind("db") != "postgres" || kind("cache") != "redis" || kind("mail") != "mail" {
		t.Error(kind("db"), kind("cache"), kind("mail"))
	}
	if services["api"].Image != "(built here)" || testutil.JSON(services["api"].Environment) != `{"A":"1","B":""}` {
		t.Error(services["api"])
	}
	if services["db"].Ports[0].Published != 5432 {
		t.Error(services["db"].Ports)
	}
	for _, s := range PublicServices([]Service{services["db"]}) {
		if s.Environment != nil {
			t.Error("the environment (passwords) never goes to the page")
		}
	}
	if KindOf("node:22-alpine") != "" || KindOf("mariadb:11") != "mysql" {
		t.Error(KindOf("node:22-alpine"), KindOf("mariadb:11"))
	}
}

// fake answers commands by their first words; anything else is "not found".
func fake(t *testing.T, paths map[string]string, answers map[string]plat.Result) {
	savedRun, savedWhich := runCommand, which
	t.Cleanup(func() { runCommand, which = savedRun, savedWhich })
	runCommand = func(_ time.Duration, argv ...string) plat.Result {
		for prefix, result := range answers {
			words := strings.Fields(prefix)
			if len(argv) >= len(words) && slices.Equal(argv[:len(words)], words) {
				return result
			}
		}
		return plat.Result{Code: 127, Err: "not found"}
	}
	which = func(name string) string { return paths[name] }
}

func TestComposePluginIsUsedWhenItAnswers(t *testing.T) {
	fake(t, nil, map[string]plat.Result{"docker compose version": {Code: 0, Out: "2.39.1\n"}})
	if argv, version := FindCompose([]string{"docker"}); !slices.Equal(argv, []string{"docker", "compose"}) || version != "2.39.1" {
		t.Error(argv, version)
	}
}

func TestStandaloneDockerComposeWhenThePluginIsMissing(t *testing.T) {
	// Homebrew's docker-compose on Apple silicon: `docker compose` fails, `docker-compose` works.
	fake(t, map[string]string{"docker-compose": "/opt/homebrew/bin/docker-compose"},
		map[string]plat.Result{"/opt/homebrew/bin/docker-compose version": {Code: 0, Out: "v2.39.1\n"}})
	if argv, version := FindCompose([]string{"docker"}); !slices.Equal(argv, []string{"/opt/homebrew/bin/docker-compose"}) || version != "2.39.1" {
		t.Error(argv, version)
	}
}

func TestComposeV1IsNotUsed(t *testing.T) {
	fake(t, map[string]string{"docker-compose": "/usr/bin/docker-compose"},
		map[string]plat.Result{"/usr/bin/docker-compose version": {Code: 0, Out: "1.29.2\n"}})
	if argv, version := FindCompose([]string{"docker"}); argv != nil || version != "" {
		t.Error(argv, version)
	}
}
