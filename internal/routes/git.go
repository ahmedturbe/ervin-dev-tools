package routes

import (
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ahmedturbe/ervin-dev-tools/internal/api"
	"github.com/ahmedturbe/ervin-dev-tools/internal/detect"
	"github.com/ahmedturbe/ervin-dev-tools/internal/jobs"
	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
	"github.com/ahmedturbe/ervin-dev-tools/internal/project"
)

// Git: every repo in the project folder at a glance (branch, ahead/behind, changed files, last commit), and the
// safe actions only: fetch and a fast-forward pull. Nothing that rewrites history or throws away changes.
//
// Reads use --no-optional-locks, so looking at a repo never takes its lock or rewrites its index.

var aheadBehind = regexp.MustCompile(`^# branch\.ab \+(\d+) -(\d+)`)

// ParseStatus reads `git status --porcelain=v2 --branch`: branch, upstream, ahead, behind and the counts of
// staged, changed, untracked and conflicting files.
func ParseStatus(text string) api.M {
	branch, upstream := "", ""
	ahead, behind, staged, changed, untracked, conflicts := 0, 0, 0, 0, 0, 0
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "# branch.head "):
			branch = strings.TrimSpace(line[14:])
		case strings.HasPrefix(line, "# branch.upstream "):
			upstream = strings.TrimSpace(line[18:])
		case strings.HasPrefix(line, "# branch.ab "):
			if match := aheadBehind.FindStringSubmatch(line); match != nil {
				ahead, _ = strconv.Atoi(match[1])
				behind, _ = strconv.Atoi(match[2])
			}
		case strings.HasPrefix(line, "1 ") || strings.HasPrefix(line, "2 "):
			if fields := strings.SplitN(line, " ", 3); len(fields) > 1 && len(fields[1]) >= 2 {
				if fields[1][0] != '.' {
					staged++
				}
				if fields[1][1] != '.' {
					changed++
				}
			}
		case strings.HasPrefix(line, "u "):
			conflicts++
		case strings.HasPrefix(line, "? "):
			untracked++
		}
	}
	return api.M{"branch": branch, "upstream": upstream, "ahead": ahead, "behind": behind, "staged": staged,
		"changed": changed, "untracked": untracked, "conflicts": conflicts}
}

var remoteCredentials = regexp.MustCompile(`(https?://)[^/@\s]+@`)

// SafeRemote is a remote without a token or password in it (https://user:token@host/…).
func SafeRemote(url string) string {
	return remoteCredentials.ReplaceAllString(strings.TrimSpace(url), "$1")
}

// cutText is the first n characters of a text.
func cutText(text string, n int) string {
	runes := []rune(text)
	if len(runes) > n {
		return string(runes[:n])
	}
	return text
}

func gitRead(git, folder string, timeout time.Duration, args ...string) plat.Result {
	return plat.Run(timeout, append([]string{git, "--no-optional-locks", "-C", folder}, args...)...)
}

func repoInfo(folder, rel string) api.M {
	git := plat.Which("git")
	if git == "" {
		return api.M{"dir": folder, "rel": rel, "error": "git is not installed"}
	}
	status := gitRead(git, folder, 15*time.Second, "status", "--porcelain=v2", "--branch")
	if !status.OK() {
		return api.M{"dir": folder, "rel": rel, "error": cutText(status.Text(), 300)}
	}
	info := merge(api.M{"dir": folder, "rel": rel}, ParseStatus(status.Out))
	last := gitRead(git, folder, 8*time.Second, "log", "-1", "--format=%h%x1f%s%x1f%an%x1f%ct")
	if text := strings.TrimSpace(last.Out); last.OK() && text != "" {
		if parts := strings.Split(text, "\x1f"); len(parts) == 4 {
			when, _ := strconv.Atoi(parts[3])
			info["last"] = api.M{"hash": parts[0], "subject": parts[1], "author": parts[2], "when": when}
		}
	}
	info["remote"] = ""
	if remote := gitRead(git, folder, 5*time.Second, "remote", "get-url", "origin"); remote.OK() {
		info["remote"] = SafeRemote(remote.Out)
	}
	info["stashes"] = 0
	if stashes := gitRead(git, folder, 5*time.Second, "stash", "list"); stashes.OK() {
		info["stashes"] = len(lines(stashes.Out))
	}
	return info
}

func findRepo(p *project.Project, folder string) (detect.Dir, error) {
	for _, repo := range p.Facts().Git {
		if repo.Dir == folder {
			return repo, nil
		}
	}
	return detect.Dir{}, api.Fail("That repo is not part of this project.")
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9_.-]+`)

func init() {
	api.Route("GET", "/api/git", func(r *api.Request) (any, error) {
		p, err := r.Project()
		if err != nil {
			return nil, err
		}
		items := p.Facts().Git
		found := make([]api.M, len(items))
		var wait sync.WaitGroup
		slots := make(chan struct{}, 6)
		for i, repo := range items {
			wait.Add(1)
			go func() {
				defer wait.Done()
				slots <- struct{}{}
				defer func() { <-slots }()
				found[i] = repoInfo(repo.Dir, repo.Rel)
			}()
		}
		wait.Wait()
		return api.M{"repos": found}, nil
	})

	api.Route("POST", "/api/git/action", func(r *api.Request) (any, error) {
		p, err := r.Project()
		if err != nil {
			return nil, err
		}
		folder, err := r.Need("dir")
		if err != nil {
			return nil, err
		}
		repo, err := findRepo(p, folder)
		if err != nil {
			return nil, err
		}
		name, err := r.Need("action")
		if err != nil {
			return nil, err
		}
		git := plat.Which("git")
		var argv []string
		var verb string
		switch name {
		case "fetch":
			argv, verb = []string{git, "-C", repo.Dir, "fetch", "--prune"}, "Fetching"
		case "pull":
			argv, verb = []string{git, "-C", repo.Dir, "pull", "--ff-only"}, "Pulling"
		default:
			return nil, api.Fail("Only fetch and pull (fast-forward) are offered here.")
		}
		label := repo.Rel
		if label == "." {
			label = p.Name()
		}
		key := "git-" + unsafeName.ReplaceAllString(repo.Rel, "-") + "-" + name
		job, err := p.Jobs.Start(key, argv, verb+" "+label, jobs.Options{Cwd: repo.Dir,
			Env: map[string]string{"GIT_TERMINAL_PROMPT": "0"}, Kind: "git"})
		if err != nil {
			return nil, api.Fail("%s", err.Error())
		}
		return api.M{"job": job}, nil
	})

	api.Route("GET", "/api/git/changes", func(r *api.Request) (any, error) {
		p, err := r.Project()
		if err != nil {
			return nil, err
		}
		folder, err := r.Need("dir")
		if err != nil {
			return nil, err
		}
		repo, err := findRepo(p, folder)
		if err != nil {
			return nil, err
		}
		git := plat.Which("git")
		status := gitRead(git, repo.Dir, 10*time.Second, "status", "--short", "--branch")
		stat := gitRead(git, repo.Dir, 15*time.Second, "diff", "--stat", "HEAD")
		log := gitRead(git, repo.Dir, 10*time.Second, "log", "--oneline", "--decorate", "-15")
		return api.M{"status": status.Out, "diffstat": stat.Out, "log": log.Out}, nil
	})
}
