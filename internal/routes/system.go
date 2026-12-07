// Package routes is the API of the smaller pages: the app itself, project folders, jobs, overview, tasks, git,
// ports and containers. The bigger pages (database, phone, Docker, project setup) register their own routes.
package routes

import (
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/ahmedturbe/ervin-dev-tools/internal/api"
	"github.com/ahmedturbe/ervin-dev-tools/internal/compose"
	"github.com/ahmedturbe/ervin-dev-tools/internal/config"
	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
)

var (
	engineChecked time.Time
	engineLock    sync.Mutex
)

func init() {
	api.Route("GET", "/api/ping", func(*api.Request) (any, error) {
		return api.M{"app": "ervin-dev-tools", "version": api.Version}, nil
	})

	api.Route("POST", "/api/quit", func(*api.Request) (any, error) {
		if api.Quit == nil {
			return nil, api.Fail("No server to stop.")
		}
		api.Quit()
		return api.M{"message": "The app's server stops now. Servers, Metro and emulators it started keep running."}, nil
	})

	// Memory and the container engine, for the header. The engine is asked again every 20 s at most.
	api.Route("GET", "/api/system", func(r *api.Request) (any, error) {
		engineLock.Lock()
		refresh := time.Since(engineChecked) > 20*time.Second || r.Bool("refresh")
		if refresh {
			engineChecked = time.Now()
		}
		engineLock.Unlock()
		engine := compose.GetEngine(refresh)
		return api.M{"memory": plat.Memory(), "engine": engine.Public(), "light_mode": config.Load().LightMode,
			"system": plat.System, "cpus": plat.CPUCount()}, nil
	})

	api.Route("GET", "/api/settings", settings)

	api.Route("POST", "/api/settings", func(r *api.Request) (any, error) {
		_, light := r.Body["light_mode"]
		window, _ := r.Body["window"].(string)
		if window != "app" && window != "browser" {
			window = ""
		}
		if !light && window == "" {
			return nil, api.Fail("Nothing to change.")
		}
		if _, err := config.Update(func(s *config.Settings) {
			if light {
				s.LightMode = r.Bool("light_mode")
			}
			if window != "" {
				s.Window = window
			}
		}); err != nil {
			return nil, err
		}
		return settings(r)
	})

	api.Route("GET", "/api/tools", tools)
}

func settings(*api.Request) (any, error) {
	s := config.Load()
	window := s.Window
	if window == "" {
		window = "app"
	}
	return api.M{"light_mode": s.LightMode, "window": window, "port": s.Port,
		"paths":   api.M{"config": plat.Config, "cache": plat.Cache, "tools": plat.Tools},
		"version": api.Version, "go": strings.TrimPrefix(runtime.Version(), "go") + " (Go)",
		"system": plat.System + " " + release()}, nil
}

func release() string {
	if plat.Windows {
		return ""
	}
	return strings.TrimSpace(plat.Run(3*time.Second, "uname", "-r").Out)
}

type tool struct {
	name     string
	commands []string
	flag     string
	purpose  string
	hints    map[string]string
}

// The tools the app can use: name, commands to try, version flag, what it is for, how to get it per system.
var toolList = []tool{
	{"Git", []string{"git"}, "--version", "the Git page, pull and fetch",
		map[string]string{"Linux": "sudo apt install git", "Darwin": "xcode-select --install (or brew install git)", "Windows": "winget install Git.Git"}},
	{"Docker CLI", []string{"docker"}, "--version", "containers (any engine: Docker Engine, Colima, OrbStack, Rancher)",
		map[string]string{"Linux": "sudo apt install docker.io docker-compose-v2", "Darwin": "brew install colima docker docker-compose && colima start",
			"Windows": "Docker Engine inside WSL 2, or Rancher Desktop"}},
	{"Podman", []string{"podman"}, "--version", "containers, instead of Docker",
		map[string]string{"Linux": "sudo apt install podman", "Darwin": "brew install podman", "Windows": "winget install RedHat.Podman"}},
	{"Colima", []string{"colima"}, "version", "a light Docker engine for macOS, no Docker Desktop", map[string]string{"Darwin": "brew install colima"}},
	{"WSL", []string{"wsl"}, "--version", "Docker Engine inside Linux on Windows, no Docker Desktop", map[string]string{"Windows": "wsl --install"}},
	{"Node.js", []string{"node"}, "--version", "Node scripts, Expo and React Native",
		map[string]string{"Linux": "nvm install --lts", "Darwin": "brew install node", "Windows": "winget install OpenJS.NodeJS.LTS"}},
	{"bun", []string{"bun"}, "--version", "bun projects",
		map[string]string{"Linux": "curl -fsSL https://bun.sh/install | bash", "Darwin": "brew install oven-sh/bun/bun", "Windows": `powershell -c "irm bun.sh/install.ps1 | iex"`}},
	{"pnpm", []string{"pnpm"}, "--version", "pnpm projects",
		map[string]string{"Linux": "npm install -g pnpm", "Darwin": "brew install pnpm", "Windows": "npm install -g pnpm"}},
	{"Yarn", []string{"yarn"}, "--version", "yarn projects",
		map[string]string{"Linux": "npm install -g yarn", "Darwin": "brew install yarn", "Windows": "npm install -g yarn"}},
	{"Python", []string{"python3", "python", "py"}, "--version", "Python projects and .py scripts", map[string]string{}},
	{"PHP", []string{"php"}, "--version", "PHP scripts on this computer (not needed when PHP runs in a container)", map[string]string{"Darwin": "brew install php"}},
	{"Composer", []string{"composer"}, "--version", "Composer scripts", map[string]string{"Darwin": "brew install composer"}},
	{"make", []string{"make"}, "--version", "Makefile targets",
		map[string]string{"Linux": "sudo apt install make", "Darwin": "xcode-select --install", "Windows": "winget install GnuWin32.Make"}},
	{"Java (JDK)", []string{"java"}, "-version", "Gradle builds and the Android SDK tools",
		map[string]string{"Linux": "sudo apt install openjdk-17-jdk-headless", "Darwin": "brew install openjdk@17", "Windows": "winget install EclipseAdoptium.Temurin.17.JDK"}},
	{"VS Code", []string{"code", "codium", "cursor"}, "--version", "the Open in editor buttons", map[string]string{}},
}

var versionNumber = regexp.MustCompile(`\d+\.\d+(\.\d+)?`)

func toolVersion(t tool) api.M {
	for _, command := range t.commands {
		// macOS's /usr/bin/java is only a "please install a JDK" stub: asking it for a version opens that dialog.
		path := plat.Which(command)
		if command == "java" {
			path = plat.JavaOnPath()
		}
		if path == "" {
			continue
		}
		result := plat.Run(6*time.Second, path, t.flag)
		text := strings.TrimSpace(result.Out)
		if text == "" {
			text = strings.TrimSpace(result.Err)
		}
		version := ""
		for i, line := range strings.Split(text, "\n") {
			if i >= 3 {
				break
			}
			if match := versionNumber.FindString(line); match != "" {
				version = match
				break
			}
		}
		return api.M{"found": true, "path": path, "version": version}
	}
	return api.M{"found": false}
}

func tools(*api.Request) (any, error) {
	var relevant []tool
	for _, t := range toolList {
		_, here := t.hints[plat.System]
		always := t.name == "Python" || t.name == "Git" || t.name == "Node.js" || t.name == "Java (JDK)" || t.name == "VS Code"
		if (len(t.hints) == 0 || here || always) && !(t.name == "Colima" && !plat.Mac) && !(t.name == "WSL" && !plat.Windows) {
			relevant = append(relevant, t)
		}
	}
	found := make([]api.M, len(relevant))
	var wait sync.WaitGroup
	for i, t := range relevant {
		wait.Add(1)
		go func() {
			defer wait.Done()
			info := toolVersion(t)
			info["name"], info["for"], info["hint"] = t.name, t.purpose, t.hints[plat.System]
			found[i] = info
		}()
	}
	wait.Wait()
	return api.M{"tools": found, "engine": compose.GetEngine(true).Public(), "engine_hint": compose.InstallHint(), "system": plat.System}, nil
}
