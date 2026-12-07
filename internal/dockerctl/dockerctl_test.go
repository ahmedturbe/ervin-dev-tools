package dockerctl

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ahmedturbe/ervin-dev-tools/internal/compose"
	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
)

// The engine's command is replaced by a fake, so no Docker is needed. The fixtures in testdata/ are what Docker 29
// and Podman 5 print (the same ones as the Python tests).

func fixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

type answer struct {
	prefix []string
	result plat.Result
}

type fakeEngine struct {
	argv    []string
	answers []answer
	calls   [][]string
}

func (f *fakeEngine) run(_ time.Duration, argv ...string) plat.Result {
	f.calls = append(f.calls, argv)
	for _, a := range f.answers {
		prefix := append(append([]string{}, f.argv...), a.prefix...)
		if len(argv) >= len(prefix) && slices.Equal(argv[:len(prefix)], prefix) {
			return a.result
		}
	}
	return plat.Result{Code: 1, Err: "unexpected command: " + strings.Join(argv, " ")}
}

// ran are the calls whose words after the engine's command start with words.
func (f *fakeEngine) ran(words ...string) [][]string {
	found := [][]string{}
	for _, call := range f.calls {
		rest := call[len(f.argv):]
		if len(rest) >= len(words) && slices.Equal(rest[:len(words)], words) {
			found = append(found, call)
		}
	}
	return found
}

func ok(out string) plat.Result { return plat.Result{Code: 0, Out: out} }

// setup keeps the package's hooks and the platform flags, and puts them back after the test. Backup folders are
// made under the test's own home: on a Mac a temporary folder is outside the real home, where backups are refused.
func setup(t *testing.T) string {
	saved := struct {
		cli                 func() []string
		run                 func(time.Duration, ...string) plat.Result
		engine              func(bool) compose.Engine
		linux, mac, windows bool
		home                string
	}{CLI, runCommand, getEngine, plat.Linux, plat.Mac, plat.Windows, plat.Home}
	home := t.TempDir()
	plat.Home = home
	Forget()
	t.Cleanup(func() {
		CLI, runCommand, getEngine = saved.cli, saved.run, saved.engine
		plat.Linux, plat.Mac, plat.Windows, plat.Home = saved.linux, saved.mac, saved.windows, saved.home
		Forget()
	})
	return home
}

func use(t *testing.T, answers []answer, argv []string, name string) *fakeEngine {
	fake := &fakeEngine{argv: argv, answers: answers}
	// Longer prefixes first, so "system df -v" is not answered as "system df".
	slices.SortStableFunc(fake.answers, func(a, b answer) int { return len(b.prefix) - len(a.prefix) })
	runCommand = fake.run
	CLI = func() []string { return append([]string{}, argv...) }
	engine := compose.Engine{Argv: argv, Name: name, OK: true, Compose: true, ComposeArgv: append(append([]string{}, argv...), "compose"),
		Server: "29.1.0", Detail: name + " 29.1.0"}
	getEngine = func(bool) compose.Engine { return engine }
	Forget()
	return fake
}

func dockerAnswers(t *testing.T, changes ...answer) []answer {
	answers := []answer{
		{[]string{"ps"}, ok(fixture(t, "docker_ps"))},
		{[]string{"container", "inspect"}, ok(fixture(t, "docker_inspect"))},
		{[]string{"images"}, ok(fixture(t, "docker_images"))},
		{[]string{"volume", "ls"}, ok(fixture(t, "docker_volumes"))},
		{[]string{"system", "df", "-v"}, ok(fixture(t, "docker_df_v"))},
		{[]string{"system", "df"}, ok(fixture(t, "docker_df"))},
		{[]string{"network", "ls"}, ok(fixture(t, "docker_networks"))},
		{[]string{"info"}, ok(`["name=apparmor","name=seccomp,profile=builtin"]`)},
	}
	for _, change := range changes {
		replaced := false
		for i := range answers {
			if slices.Equal(answers[i].prefix, change.prefix) {
				answers[i], replaced = change, true
			}
		}
		if !replaced {
			answers = append(answers, change)
		}
	}
	return answers
}

func podmanAnswers(t *testing.T) []answer {
	return []answer{
		{[]string{"ps"}, ok(fixture(t, "podman_ps"))},
		{[]string{"container", "inspect"}, ok(fixture(t, "podman_inspect"))},
		{[]string{"images"}, ok(fixture(t, "podman_images"))},
		{[]string{"volume", "ls"}, ok(fixture(t, "podman_volumes"))},
		{[]string{"system", "df"}, plat.Result{Code: 1, Err: "unsupported"}},
		{[]string{"network", "ls"}, ok(fixture(t, "podman_networks"))},
	}
}

var (
	docker = []string{"docker"}
	podman = []string{"podman"}
)

func equal(t *testing.T, got, want any, note ...string) {
	t.Helper()
	a, _ := json.Marshal(got)
	b, _ := json.Marshal(want)
	if string(a) != string(b) {
		t.Errorf("%s\n got: %s\nwant: %s", strings.Join(note, " "), a, b)
	}
}

func refused(t *testing.T, err error, words string) {
	t.Helper()
	if err == nil {
		t.Fatalf("not refused (want %q)", words)
	}
	if words != "" && !strings.Contains(err.Error(), words) {
		t.Errorf("refusal %q does not say %q", err.Error(), words)
	}
}

func byName[T any](rows []T, name func(T) string) map[string]T {
	found := map[string]T{}
	for _, row := range rows {
		found[name(row)] = row
	}
	return found
}

func intp(n int) *int { return &n }

// Parsing ---------------------------------------------------------------------------------------------------------

func TestJSONLinesAndJSONArray(t *testing.T) {
	equal(t, len(JSONRows(fixture(t, "docker_ps"))), 4)
	equal(t, len(JSONRows(fixture(t, "podman_ps"))), 2)
	equal(t, JSONRows(""), []map[string]any{})
	equal(t, JSONRows("null"), []map[string]any{})
	equal(t, len(JSONRows(fixture(t, "docker_df_v"))), 1, "system df -v prints one object")
}

func TestDockerContainers(t *testing.T) {
	setup(t)
	use(t, dockerAnswers(t), docker, "Docker")
	rows, err := Containers(false)
	equal(t, err, "")
	names := byName(rows, func(c Container) string { return c.Name })
	equal(t, len(names), 4)
	db := names["shop-db-1"]
	equal(t, []string{db.State, db.Health, db.Project, db.Service, db.ProjectDir}, []string{"running", "healthy", "shop", "db", "/w/shop"})
	equal(t, db.Ports, []Port{{"127.0.0.1", intp(55432), 5432, "tcp"}})
	equal(t, db.Volumes, []string{"shop_pgdata"}, "bind mounts are not volumes")
	equal(t, db.ImageID, strings.Repeat("1", 64))
	equal(t, *db.Created, 1795896261.0)
	api := names["shop-api-1"]
	equal(t, api.Ports, []Port{{"0.0.0.0", intp(8000), 80, "tcp"}, {"", nil, 9000, "tcp"}},
		"the same port on IPv4 and IPv6 shows once; an unpublished one has no host port")
	equal(t, *names["blog-redis-1"].Ports[0].Published, 3000, "a range starts at its first port")
	equal(t, names["sweet_chebyshev"].Project, "")
	text, _ := json.Marshal(rows)
	if strings.Contains(string(text), "hunter2") || strings.Contains(string(text), `"labels"`) {
		t.Error("the list never carries the environment or the labels")
	}
}

func TestLabelsKeepCommasInsideValues(t *testing.T) {
	equal(t, Labels("a=1,files=/x/a.yml,/x/b.yml,b=2"), map[string]string{"a": "1", "files": "/x/a.yml,/x/b.yml", "b": "2"})
	equal(t, Labels(map[string]any{"a": nil}), map[string]string{"a": ""})
}

func TestPodmanContainers(t *testing.T) {
	setup(t)
	fake := use(t, podmanAnswers(t), podman, "Podman")
	if !isPodman() {
		t.Fatal("not seen as Podman")
	}
	rows, err := Containers(false)
	equal(t, err, "")
	if !slices.ContainsFunc(fake.calls, func(c []string) bool {
		return slices.Equal(c, []string{"podman", "ps", "-a", "--no-trunc", "--format", "json"})
	}) {
		t.Error("Podman is asked for --format json")
	}
	cache, lonely := rows[1], rows[0]
	equal(t, []string{cache.Name, cache.Project, cache.Service, cache.State}, []string{"notes_cache_1", "notes", "cache", "running"})
	equal(t, cache.Ports, []Port{{"", intp(16379), 6379, "tcp"}})
	equal(t, cache.Volumes, []string{"notes_redis"})
	equal(t, *cache.Created, 1764000000.0)
	equal(t, []any{lonely.Name, lonely.Status, lonely.Ports, lonely.Project}, []any{"lonely", "exited", []Port{}, ""})
}

func TestGroupingByProject(t *testing.T) {
	setup(t)
	use(t, dockerAnswers(t), docker, "Docker")
	rows, _ := Containers(false)
	groups := GroupByProject(rows)
	titles := []string{}
	for _, g := range groups {
		titles = append(titles, g.Title)
	}
	equal(t, titles, []string{"blog", "shop", "Other containers"})
	shop := groups[1]
	equal(t, []any{[]string{shop.Containers[0].Name, shop.Containers[1].Name}, shop.Running, shop.Dir, shop.Compose},
		[]any{[]string{"shop-api-1", "shop-db-1"}, 1, "/w/shop", true})
	equal(t, groups[2].Compose, false)
	equal(t, GroupByProject(nil), []Group{})
}

func TestDockerImagesAndUsage(t *testing.T) {
	setup(t)
	use(t, dockerAnswers(t), docker, "Docker")
	rows, err := Images(false)
	equal(t, err, "")
	names := byName(rows, func(i Image) string { return i.Name })
	equal(t, names["postgres:17"].UsedBy, []string{"shop-db-1"})
	equal(t, *names["postgres:17"].Size, int64(1100000000))
	equal(t, names["postgres:17"].SizeText, "1.1GB")
	equal(t, names["alpine:3.20"].Containers, 0)
	equal(t, names["hello-world:latest"].UsedBy, []string{"sweet_chebyshev"}, "stopped containers count")
	dangling := 0
	for _, row := range rows {
		if row.Dangling {
			dangling++
		}
	}
	equal(t, dangling, 2)
	equal(t, rows[len(rows)-1].Dangling, true, "dangling images list last")
	equal(t, *names["postgres:17"].Created, 1795477466.0)
}

func TestPodmanImages(t *testing.T) {
	setup(t)
	use(t, podmanAnswers(t), podman, "Podman")
	rows, _ := Images(false)
	names := byName(rows, func(i Image) string { return i.Name })
	if _, ok := names["localhost:5000/redis:cache"]; !ok {
		t.Error("a registry port is not a tag")
	}
	redis := names["docker.io/library/redis:8"]
	equal(t, []any{redis.UsedBy, redis.SizeText}, []any{[]string{"notes_cache_1"}, "117MB"})
	dangling := []Image{}
	for _, row := range rows {
		if row.Dangling {
			dangling = append(dangling, row)
		}
	}
	equal(t, len(dangling), 1)
	equal(t, dangling[0].Repository, "<none>")
}

func TestVolumesWithSizesAndUsers(t *testing.T) {
	setup(t)
	use(t, dockerAnswers(t), docker, "Docker")
	rows, err := Volumes(false)
	equal(t, err, "")
	names := byName(rows, func(v Volume) string { return v.Name })
	pg := names["shop_pgdata"]
	equal(t, []any{pg.SizeText, *pg.Size, pg.UsedBy, pg.Project}, []any{"148MB", 148000000, []string{"shop-db-1"}, "shop"})
	equal(t, names["shop_uploads"].UsedBy, []string{"shop-api-1"}, "a stopped container still uses its volume")
	equal(t, names["old_data"].UsedBy, []string{})
	equal(t, names[strings.Repeat("0", 64)].Anonymous, true)
	equal(t, rows[len(rows)-1].Name, strings.Repeat("0", 64), "anonymous volumes list last")
}

func TestPodmanVolumesAndNetworks(t *testing.T) {
	setup(t)
	use(t, podmanAnswers(t), podman, "Podman")
	volumes, _ := Volumes(false)
	users := map[string][]string{}
	for _, v := range volumes {
		users[v.Name] = v.UsedBy
	}
	equal(t, users, map[string][]string{"notes_redis": {"notes_cache_1"}, "scratch": {}})
	equal(t, volumes[0].SizeText, "", "no sizes when Podman's df can't tell")
	networks, _ := Networks(false)
	names := byName(networks, func(n Network) string { return n.Name })
	equal(t, names["podman"].Default, true)
	equal(t, []any{names["notes_default"].Containers, names["notes_default"].Project}, []any{[]string{"notes_cache_1"}, "notes"})
}

func TestDockerNetworks(t *testing.T) {
	setup(t)
	use(t, dockerAnswers(t), docker, "Docker")
	rows, _ := Networks(false)
	equal(t, []string{rows[0].Name, rows[1].Name, rows[2].Name}, []string{"bridge", "host", "none"}, "the engine's own networks first")
	names := byName(rows, func(n Network) string { return n.Name })
	equal(t, names["shop_default"].Containers, []string{"shop-api-1", "shop-db-1"})
	equal(t, names["bridge"].Containers, []string{"sweet_chebyshev"})
	equal(t, names["leftover"].Containers, []string{})
	if names["bridge"].Created == nil {
		t.Error("bridge has a creation time")
	}
}

func TestSizesAndTimes(t *testing.T) {
	equal(t, *ParseSize("4.1kB (virtual 49.2kB)"), int64(4100))
	equal(t, *ParseSize("1.5GiB"), int64(1610612736))
	equal(t, ParseSize("N/A"), (*int64)(nil))
	equal(t, ParseSize("-1B"), (*int64)(nil))
	equal(t, []string{SizeText("-1B"), SizeText("N/A")}, []string{"", ""})
	sizes := []int64{1192000000, 999999, 0}
	equal(t, []string{HumanSize(&sizes[0]), HumanSize(&sizes[1]), HumanSize(&sizes[2])}, []string{"1.19GB", "1MB", "0B"})
	equal(t, *ParseTime("2026-11-28T20:04:21.617542353Z"), 1795896261.0)
	equal(t, *ParseTime("2026-11-20T10:00:00.123+01:00"), 1795165200.0)
	equal(t, ParseTime("2 hours ago"), (*float64)(nil))
}

func TestDiskSummary(t *testing.T) {
	setup(t)
	use(t, dockerAnswers(t, answer{[]string{"compose", "version"}, ok("v2.39.1\n")}, answer{[]string{"context", "show"}, ok("default\n")}),
		docker, "Docker")
	status := EngineStatus(true)
	equal(t, []any{status["ok"], status["compose"], status["context"], status["server"]}, []any{true, "2.39.1", "default", "29.1.0"})
	equal(t, status["disk"].([]Disk)[0], Disk{"Images", "10", "2", "6.188GB", "5.071GB (81%)"})
}

func TestEngineDownGivesHintAndNoListsBreak(t *testing.T) {
	setup(t)
	use(t, []answer{{[]string{"ps"}, plat.Result{Code: 1, Err: "Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?"}}},
		docker, "Docker")
	rows, err := Containers(false)
	equal(t, rows, []Container{})
	if !strings.Contains(err, "Cannot connect") {
		t.Errorf("error %q", err)
	}
}

// Secrets ---------------------------------------------------------------------------------------------------------

func TestSecretValuesNeverReachThePage(t *testing.T) {
	data := Mask(JSONRows(fixture(t, "docker_inspect"))[0]).(map[string]any)
	text, _ := json.Marshal(data)
	for _, secret := range []string{"hunter2", "tok-123", "pw-in-url", "flag-secret", "key-secret"} {
		if strings.Contains(string(text), secret) {
			t.Errorf("%s reached the page", secret)
		}
	}
	configs := data["Config"].(map[string]any)
	env := []string{}
	for _, item := range configs["Env"].([]any) {
		env = append(env, item.(string))
	}
	for _, want := range []string{"POSTGRES_USER=shop", "POSTGRES_PASSWORD=" + Hidden, "EMPTY_SECRET=", "PATH=/usr/local/bin:/usr/bin"} {
		if !slices.Contains(env, want) {
			t.Errorf("Env has no %q: %v", want, env)
		}
	}
	equal(t, configs["Cmd"], []any{"postgres", "--requirepass", Hidden, "--auth-key=" + Hidden, "-c", "max_connections=200"})
	if !strings.Contains(env[3], "postgres://shop:") {
		t.Errorf("the URL keeps its user: %s", env[3])
	}
	equal(t, configs["Image"], "postgres:17")
}

func TestPodmanCreateCommandAndLabels(t *testing.T) {
	text, _ := json.Marshal(Mask(JSONRows(fixture(t, "podman_inspect"))[0]))
	if strings.Contains(string(text), "red-secret") {
		t.Error("the Podman secret reached the page")
	}
	masked := Mask(map[string]any{"Labels": map[string]any{"traefik.basicauth.password": "x", "app": "shop"}}).(map[string]any)
	equal(t, masked["Labels"], map[string]any{"traefik.basicauth.password": Hidden, "app": "shop"})
}

func TestInspectMasks(t *testing.T) {
	setup(t)
	use(t, dockerAnswers(t), docker, "Docker")
	found, err := InspectContainer("shop-db-1")
	if err != nil {
		t.Fatal(err)
	}
	equal(t, found["name"], "shop-db-1")
	if text, _ := json.Marshal(found); strings.Contains(string(text), "hunter2") {
		t.Error("inspect showed a password")
	}
}

// Refusals --------------------------------------------------------------------------------------------------------

func TestRunningContainerIsNotRemoved(t *testing.T) {
	setup(t)
	fake := use(t, dockerAnswers(t), docker, "Docker")
	_, err := RemoveContainer("shop-db-1")
	refused(t, err, "Stop it first")
	equal(t, fake.ran("rm"), [][]string{})
}

func TestStoppedContainerIsRemovedWithoutV(t *testing.T) {
	setup(t)
	fake := use(t, dockerAnswers(t, answer{[]string{"rm"}, ok(strings.Repeat("c", 64))}), docker, "Docker")
	message, err := RemoveContainer("sweet_chebyshev")
	if err != nil || !strings.Contains(message, "volumes are kept") {
		t.Fatalf("%q %v", message, err)
	}
	equal(t, fake.ran("rm"), [][]string{{"docker", "rm", strings.Repeat("c", 64)}}, "never -f or -v")
}

func TestUnknownOrOddContainer(t *testing.T) {
	setup(t)
	use(t, dockerAnswers(t), docker, "Docker")
	for _, c := range [][2]string{{"--all", "stop"}, {"gone", "stop"}, {"shop-db-1", "kill"}} {
		_, err := ContainerAction(c[0], c[1])
		refused(t, err, "")
	}
}

func TestImageInUseIsRefused(t *testing.T) {
	setup(t)
	fake := use(t, dockerAnswers(t), docker, "Docker")
	_, err := RemoveImage("sha256:"+strings.Repeat("3", 64), "hello-world:latest")
	refused(t, err, "sweet_chebyshev")
	equal(t, fake.ran("rmi"), [][]string{})
}

func TestUnusedImageIsRemovedByNameWithoutF(t *testing.T) {
	setup(t)
	fake := use(t, dockerAnswers(t, answer{[]string{"rmi"}, ok("Untagged: alpine:3.20")}), docker, "Docker")
	if _, err := RemoveImage(strings.Repeat("9", 64), "alpine:3.20"); err != nil {
		t.Fatal(err)
	}
	equal(t, fake.ran("rmi"), [][]string{{"docker", "rmi", "alpine:3.20"}})
}

func TestDanglingSummaryAndPruneIsDanglingOnly(t *testing.T) {
	setup(t)
	fake := use(t, dockerAnswers(t, answer{[]string{"image", "prune"},
		ok("Deleted Images:\ndeleted: sha256:" + strings.Repeat("7", 64) + "\n\nTotal reclaimed space: 150MB\n")}), docker, "Docker")
	found, err := Dangling()
	if err != nil {
		t.Fatal(err)
	}
	equal(t, found, map[string]any{"count": 2, "size": 150000000, "size_text": "150MB"})
	if message, _ := PruneDangling(); !strings.Contains(message, "150MB") {
		t.Errorf("prune said %q", message)
	}
	equal(t, fake.ran("image", "prune"), [][]string{{"docker", "image", "prune", "-f"}}, "never -a")
}

func TestVolumeInUseIsRefused(t *testing.T) {
	setup(t)
	fake := use(t, dockerAnswers(t), docker, "Docker")
	_, err := RemoveVolume("shop_uploads", "shop_uploads")
	refused(t, err, "shop-api-1")
	equal(t, fake.ran("volume", "rm"), [][]string{})
}

func TestVolumeNeedsItsNameTyped(t *testing.T) {
	setup(t)
	fake := use(t, dockerAnswers(t, answer{[]string{"volume", "rm"}, ok("old_data")}), docker, "Docker")
	_, err := RemoveVolume("old_data", "yes")
	refused(t, err, "")
	equal(t, fake.ran("volume", "rm"), [][]string{})
	if _, err := RemoveVolume("old_data", "old_data"); err != nil {
		t.Fatal(err)
	}
	equal(t, fake.ran("volume", "rm"), [][]string{{"docker", "volume", "rm", "old_data"}}, "never -f")
}

func TestNothingIsRemovedWhenUsersCantBeChecked(t *testing.T) {
	setup(t)
	fake := use(t, dockerAnswers(t, answer{[]string{"ps"}, plat.Result{Code: 1, Err: "Cannot connect to the Docker daemon"}}), docker, "Docker")
	_, err := RemoveVolume("old_data", "old_data")
	refused(t, err, "Could not check")
	equal(t, fake.ran("volume", "rm"), [][]string{})
}

func TestDefaultNetworksStay(t *testing.T) {
	setup(t)
	fake := use(t, dockerAnswers(t), docker, "Docker")
	for _, name := range []string{"bridge", "host", "none", "podman"} {
		_, err := RemoveNetwork(name)
		refused(t, err, "")
	}
	_, err := RemoveNetwork("shop_default")
	refused(t, err, "shop-api-1")
	equal(t, fake.ran("network", "rm"), [][]string{})
}

func TestUnusedNetworkIsRemoved(t *testing.T) {
	setup(t)
	fake := use(t, dockerAnswers(t, answer{[]string{"network", "rm"}, ok("leftover")}), docker, "Docker")
	if _, err := RemoveNetwork("leftover"); err != nil {
		t.Fatal(err)
	}
	equal(t, fake.ran("network", "rm"), [][]string{{"docker", "network", "rm", "leftover"}})
}

func TestRestoreNeverIntoAnExistingVolume(t *testing.T) {
	home := setup(t)
	fake := use(t, dockerAnswers(t), docker, "Docker")
	folder, _ := os.MkdirTemp(home, "b")
	backup := filepath.Join(folder, "shop_pgdata-20261207-101500.tar.gz")
	_ = os.WriteFile(backup, []byte{0x1f, 0x8b}, 0o644)
	_, err := Restore(backup, "shop_pgdata")
	refused(t, err, "exists already")
	_, err = Restore(filepath.Join(folder, "missing.tar.gz"), "fresh")
	refused(t, err, "")
	_, err = Restore(backup, "-v")
	refused(t, err, "")
	plan, err := Restore(backup, "shop_pgdata_restored")
	if err != nil {
		t.Fatal(err)
	}
	equal(t, plan.Argv, []string{"docker", "run", "--rm", "-v", "shop_pgdata_restored:/to", "-v", folder + ":/from:ro", "alpine",
		"tar", "xzf", "/from/shop_pgdata-20261207-101500.tar.gz", "-C", "/to"})
	equal(t, fake.ran("run"), [][]string{}, "a plan runs nothing")
}

func TestBackupPlanMountsTheVolumeReadOnly(t *testing.T) {
	home := setup(t)
	plat.Linux, plat.Mac, plat.Windows = true, false, false
	use(t, dockerAnswers(t), docker, "Docker")
	folder := filepath.Join(home, "x", "backups")
	plan, err := Backup("shop_pgdata", folder)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(folder); err != nil || !info.IsDir() {
		t.Error("the folder is made")
	}
	equal(t, plan.Argv[:8], []string{"docker", "run", "--rm", "-v", "shop_pgdata:/from:ro", "-v", folder + ":/to", "alpine"})
	if !strings.HasPrefix(plan.File, filepath.Join(folder, "shop_pgdata-")) || !strings.HasSuffix(plan.File, ".tar.gz") {
		t.Errorf("file %s", plan.File)
	}
	if owner := plan.Argv[len(plan.Argv)-1]; owner != fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()) {
		t.Errorf("the file is handed to the user on Docker Engine, not %s", owner)
	}
	_, err = Backup("no_such_volume", folder)
	refused(t, err, "")
}

func TestBackupsOutsideHomeRefusedOnMacOS(t *testing.T) {
	setup(t)
	plat.Mac, plat.Linux = true, false
	_, err := backupFolder("/Volumes/External/backups")
	refused(t, err, "home folder")
	found, _ := backupFolder("")
	equal(t, found, DefaultBackupFolder())
}

func TestBackupsListing(t *testing.T) {
	folder := t.TempDir()
	for _, file := range []struct {
		name string
		age  time.Duration
	}{{"a-20260101-000000.tar.gz", 100 * time.Second}, {"b.tgz", 10 * time.Second}, {"notes.txt", 0}} {
		path := filepath.Join(folder, file.name)
		_ = os.WriteFile(path, []byte("x"), 0o644)
		when := time.Now().Add(-file.age)
		_ = os.Chtimes(path, when, when)
	}
	names := []string{}
	for _, file := range Backups(folder)["files"].([]map[string]any) {
		names = append(names, file["name"].(string))
	}
	equal(t, names, []string{"b.tgz", "a-20260101-000000.tar.gz"})
	equal(t, Backups(filepath.Join(folder, "nope"))["exists"], false)
}

func TestPullNames(t *testing.T) {
	setup(t)
	use(t, dockerAnswers(t), docker, "Docker")
	argv, err := PullArgv("ghcr.io/owner/app:1.2")
	if err != nil {
		t.Fatal(err)
	}
	equal(t, argv, []string{"docker", "pull", "ghcr.io/owner/app:1.2"})
	for _, bad := range []string{"--all-tags", "", "a b", "x;rm"} {
		_, err := PullArgv(bad)
		refused(t, err, "")
	}
}

// WSL -------------------------------------------------------------------------------------------------------------

func TestWindowsPathsAsWSLSeesThem(t *testing.T) {
	for path, want := range map[string]string{`C:\Users\x\ervin-dev-tools-backups`: "/mnt/c/Users/x/ervin-dev-tools-backups",
		"D:/data/": "/mnt/d/data", `C:\`: "/mnt/c", `\\wsl$\Ubuntu\home\x\backups`: "/home/x/backups",
		`\\wsl.localhost\Ubuntu-24.04\home\x`: "/home/x", "/home/x/backups": "/home/x/backups"} {
		equal(t, WSLPath(path), want, path)
	}
}

func TestBackupThroughWSLUsesTheWSLPath(t *testing.T) {
	home := setup(t)
	plat.Windows, plat.Linux, plat.Mac = true, false, false
	use(t, dockerAnswers(t), []string{"wsl", "-e", "docker"}, "Docker in WSL")
	if !inWSL() {
		t.Fatal("not seen as WSL")
	}
	equal(t, enginePath(`C:\Users\x\backups`), "/mnt/c/Users/x/backups")
	folder, _ := os.MkdirTemp(home, "b")
	plan, err := Backup("old_data", folder)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, plan.Argv[:3], []string{"wsl", "-e", "docker"})
	if !slices.Contains(plan.Argv, WSLPath(folder)+":/to") {
		t.Errorf("no WSL path in %v", plan.Argv)
	}
	tail := plan.Argv[len(plan.Argv)-7:]
	equal(t, []any{tail[0], tail[1:3], tail[4:]}, []any{"alpine", []string{"tar", "czf"}, []string{"-C", "/from", "."}})
	if !strings.HasPrefix(tail[3], "/to/old_data-") || !strings.HasSuffix(tail[3], ".tar.gz") {
		t.Errorf("file %s", tail[3])
	}
	if strings.Contains(strings.Join(plan.Argv, " "), "chown") {
		t.Error("no chown through WSL")
	}
}

func TestAMacBackupStaysInTheHomeFolder(t *testing.T) {
	home := setup(t)
	use(t, dockerAnswers(t), docker, "Docker")
	plat.Mac, plat.Linux, plat.Windows = true, false, false
	_, err := Backup("shop_pgdata", t.TempDir())
	refused(t, err, "home folder")
	inside, _ := os.MkdirTemp(home, "b")
	if plan, err := Backup("shop_pgdata", inside); err != nil || !strings.HasSuffix(plan.File, ".tar.gz") {
		t.Errorf("%v %v", plan, err)
	}
}

func TestPodmanBackupNamesTheRegistry(t *testing.T) {
	home := setup(t)
	use(t, podmanAnswers(t), podman, "Podman")
	folder, _ := os.MkdirTemp(home, "b")
	plan, err := Backup("scratch", folder)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(plan.Argv, "docker.io/library/alpine") || strings.Contains(strings.Join(plan.Argv, " "), "chown") {
		t.Errorf("rootless Podman gets the full image name and no chown: %v", plan.Argv)
	}
}

// Engine ----------------------------------------------------------------------------------------------------------

func TestLinuxStartOpensATerminalWithSudo(t *testing.T) {
	plan, _ := EnginePlan("start", "systemd", nil, nil, nil)
	equal(t, []any{plan.Argv, plan.Terminal}, []any{[]string{"sudo", "systemctl", "start", "docker"}, true})
	plan, _ = EnginePlan("start", "wsl", nil, nil, nil)
	equal(t, []any{plan.Argv, plan.Terminal}, []any{[]string{"wsl", "-e", "sudo", "service", "docker", "start"}, true})
	plan, _ = EnginePlan("start", "systemd-user", nil, nil, nil)
	equal(t, plan.Terminal, false)
}

func TestColimaAndPodmanMachine(t *testing.T) {
	setup(t)
	plan, err := EnginePlan("start", "colima", "2", "4", "60")
	if err != nil && plat.CPUCount() >= 2 {
		t.Fatal(err)
	}
	if err == nil {
		equal(t, plan.Argv, []string{"colima", "start", "--cpu", "2", "--memory", "4", "--disk", "60"})
		equal(t, plan.Terminal, false)
	}
	plan, _ = EnginePlan("stop", "colima", nil, nil, nil)
	equal(t, plan.Argv, []string{"colima", "stop"})
	plan, _ = EnginePlan("stop", "podman-machine", nil, nil, nil)
	equal(t, plan.Argv, []string{"podman", "machine", "stop"})
	_, err = EnginePlan("start", "colima", "2; rm", "4", "60")
	refused(t, err, "")
	_, err = EnginePlan("stop", "systemd", nil, nil, nil)
	refused(t, err, "")
}

func TestLinuxEngineDownOffersTheTerminal(t *testing.T) {
	setup(t)
	plat.Linux, plat.Mac, plat.Windows = true, false, false
	found := Control(compose.Engine{Argv: docker, Name: "Docker"})
	if kind := found["kind"]; kind != "systemd" && kind != "systemd-user" {
		t.Errorf("kind %v", kind)
	}
	equal(t, Control(compose.Engine{Argv: docker, Name: "Docker", OK: true})["kind"], "")
}
