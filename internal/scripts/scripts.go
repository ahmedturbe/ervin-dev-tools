// Package scripts turns "a script or a command" from `.edt.json` into something that runs on this system: a .sh
// file goes through bash (Git Bash on Windows), a .ps1 through PowerShell, a .py through Python, a plain string
// through the system shell.
package scripts

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
)

// Python is the Python on this computer, "" when there is none.
func Python() string {
	for _, name := range []string{"python3", "python", "py"} {
		if found := plat.Which(name); found != "" {
			return found
		}
	}
	return ""
}

// ArgvFor is the command line for a command from `.edt.json`: a list as it is, a script file by its kind, other
// text through the shell.
func ArgvFor(command any, folder string) ([]string, error) {
	if list, ok := command.([]any); ok {
		argv := make([]string, len(list))
		for i, part := range list {
			argv[i] = fmt.Sprint(part)
		}
		return argv, nil
	}
	if list, ok := command.([]string); ok {
		return list, nil
	}
	text := strings.TrimSpace(fmt.Sprint(command))
	path := text
	if !filepath.IsAbs(path) {
		path = filepath.Join(folder, text)
	}
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
		lower := strings.ToLower(path)
		switch {
		case strings.HasSuffix(lower, ".py"):
			python := Python()
			if python == "" {
				return nil, fmt.Errorf("%s is a Python script: install Python 3 first.", filepath.Base(path))
			}
			return []string{python, path}, nil
		case strings.HasSuffix(lower, ".ps1"):
			return []string{"powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", path}, nil
		case strings.HasSuffix(lower, ".cmd") || strings.HasSuffix(lower, ".bat"):
			return []string{"cmd", "/c", path}, nil
		case strings.HasSuffix(lower, ".sh") || !plat.Windows:
			if plat.Windows {
				bash := plat.GitBash()
				if bash == "" {
					return nil, fmt.Errorf("%s is a bash script: install Git for Windows (it brings bash) or run the app inside WSL.", filepath.Base(path))
				}
				return []string{bash, path}, nil
			}
			if info.Mode()&0o111 != 0 {
				return []string{path}, nil
			}
			return []string{"bash", path}, nil
		}
		return []string{path}, nil
	}
	if plat.Windows {
		return []string{"cmd", "/c", text}, nil
	}
	return []string{"sh", "-c", text}, nil
}
