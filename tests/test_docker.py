"""Docker page tests: parsing Docker's JSON lines and Podman's JSON arrays, grouping by Compose project, hiding secret
values, the safety refusals and the WSL path. The engine's command is replaced by fakes, so no Docker is needed."""

import json
import os
import sys
import tempfile
import time
import unittest

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

TMP = tempfile.mkdtemp(prefix="ervin_dev_tools-docker-test-")
os.environ.setdefault("XDG_CONFIG_HOME", os.path.join(TMP, "config"))
os.environ.setdefault("XDG_CACHE_HOME", os.path.join(TMP, "cache"))
os.environ.setdefault("XDG_DATA_HOME", os.path.join(TMP, "data"))

from ervin_dev_tools.core import compose, dockerctl, plat  # noqa: E402

# Docker 29: `docker ps -a --no-trunc --format '{{json .}}'`, one object per line.
DOCKER_PS = "\n".join(json.dumps(row) for row in [
    {"Command": "\"docker-entrypoint.sh postgres\"", "CreatedAt": "2026-11-28 21:04:21 +0100 CET", "HealthStatus": "healthy",
     "ID": "a" * 64, "Image": "postgres:17", "Labels": "com.docker.compose.project=shop,com.docker.compose.service=db,"
     "com.docker.compose.project.config_files=/w/shop/compose.yaml,/w/shop/compose.override.yaml,com.docker.compose.project.working_dir=/w/shop",
     "Mounts": "shop_pgdata", "Names": "shop-db-1", "Networks": "shop_default", "Ports": "127.0.0.1:55432->5432/tcp",
     "RunningFor": "8 days ago", "State": "running", "Status": "Up 3 hours (healthy)"},
    {"CreatedAt": "2026-11-28 21:04:25 +0100 CET", "ID": "b" * 64, "Image": "shop-api", "Labels": "com.docker.compose.project=shop,com.docker.compose.service=api",
     "Mounts": "", "Names": "shop-api-1", "Networks": "shop_default", "Ports": "0.0.0.0:8000->80/tcp, [::]:8000->80/tcp, :::8000->80/tcp, 9000/tcp",
     "State": "exited", "Status": "Exited (0) 2 hours ago"},
    {"CreatedAt": "2026-10-22 12:02:08 +0200 CEST", "ID": "c" * 64, "Image": "hello-world", "Labels": "", "Mounts": "",
     "Names": "sweet_chebyshev", "Networks": "bridge", "Ports": "", "State": "exited", "Status": "Exited (0) 6 weeks ago"},
    {"CreatedAt": "2026-11-01 10:00:00 +0100 CET", "ID": "d" * 64, "Image": "redis:8", "Labels": "com.docker.compose.project=blog",
     "Names": "blog-redis-1", "Networks": "blog_default", "Ports": "0.0.0.0:3000-3001->3000-3001/tcp", "State": "running", "Status": "Up 1 minute"},
])

# `docker container inspect` of the same containers (Env with secrets, mounts, networks).
DOCKER_INSPECT = json.dumps([
    {"Id": "a" * 64, "Name": "/shop-db-1", "Image": "sha256:" + "1" * 64, "Created": "2026-11-28T20:04:21.617542353Z",
     "State": {"Status": "running", "Running": True},
     "Config": {"Image": "postgres:17", "Labels": {"com.docker.compose.project": "shop", "com.docker.compose.service": "db",
                                                   "com.docker.compose.project.working_dir": "/w/shop"},
                "Env": ["POSTGRES_PASSWORD=hunter2", "POSTGRES_USER=shop", "API_TOKEN=tok-123", "DATABASE_URL=postgres://shop:pw-in-url@db:5432/shop",
                        "PATH=/usr/local/bin:/usr/bin", "EMPTY_SECRET="],
                "Cmd": ["postgres", "--requirepass", "flag-secret", "--auth-key=key-secret", "-c", "max_connections=200"]},
     "Mounts": [{"Type": "volume", "Name": "shop_pgdata", "Source": "/var/lib/docker/volumes/shop_pgdata/_data", "Destination": "/var/lib/postgresql/data", "RW": True},
                {"Type": "bind", "Source": "/w/shop/init", "Destination": "/docker-entrypoint-initdb.d", "RW": False}],
     "NetworkSettings": {"Networks": {"shop_default": {"IPAddress": "172.18.0.2"}}, "Ports": {"5432/tcp": [{"HostIp": "127.0.0.1", "HostPort": "55432"}]}}},
    {"Id": "b" * 64, "Name": "/shop-api-1", "Image": "sha256:" + "2" * 64, "State": {"Status": "exited"},
     "Config": {"Labels": {"com.docker.compose.project": "shop", "com.docker.compose.service": "api"}, "Env": []},
     "Mounts": [{"Type": "volume", "Name": "shop_uploads", "Destination": "/app/storage"}],
     "NetworkSettings": {"Networks": {"shop_default": {}}}},
    {"Id": "c" * 64, "Name": "/sweet_chebyshev", "Image": "sha256:" + "3" * 64, "State": {"Status": "exited"},
     "Config": {"Labels": {}, "Env": ["PATH=/bin"]}, "Mounts": [], "NetworkSettings": {"Networks": {"bridge": {}}}},
    {"Id": "d" * 64, "Name": "/blog-redis-1", "Image": "sha256:" + "4" * 64, "State": {"Status": "running"},
     "Config": {"Labels": {"com.docker.compose.project": "blog"}}, "Mounts": [], "NetworkSettings": {"Networks": {"blog_default": {}}}},
])

# Podman 5: `podman ps -a --format json`, one array.
PODMAN_PS = json.dumps([
    {"Command": ["redis-server"], "Created": 1764000000, "CreatedAt": "2 hours ago", "Exited": False, "Id": "e" * 64,
     "Image": "docker.io/library/redis:8", "ImageID": "5" * 64, "Labels": {"com.docker.compose.project": "notes", "com.docker.compose.service": "cache"},
     "Mounts": ["/data"], "Names": ["notes_cache_1"], "Networks": ["notes_default"],
     "Ports": [{"host_ip": "", "container_port": 6379, "host_port": 16379, "range": 1, "protocol": "tcp"}],
     "State": "running", "Status": "Up 2 hours"},
    {"Command": ["sleep", "600"], "Created": 1764000100, "Id": "f" * 64, "Image": "docker.io/library/alpine:latest",
     "ImageID": "6" * 64, "Labels": None, "Mounts": [], "Names": ["lonely"], "Networks": [], "Ports": None, "State": "exited", "Status": ""},
])

PODMAN_INSPECT = json.dumps([
    {"Id": "e" * 64, "Name": "notes_cache_1", "Image": "5" * 64, "ImageName": "docker.io/library/redis:8", "State": {"Status": "running"},
     "Config": {"Labels": {"com.docker.compose.project": "notes", "com.docker.compose.service": "cache"},
                "Env": ["REDIS_PASSWORD=red-secret"], "CreateCommand": ["podman", "run", "-e", "REDIS_PASSWORD=red-secret", "redis:8"]},
     "Mounts": [{"Type": "volume", "Name": "notes_redis", "Destination": "/data"}],
     "NetworkSettings": {"Networks": {"notes_default": {}}}},
    {"Id": "f" * 64, "Name": "lonely", "Image": "6" * 64, "State": {"Status": "exited"}, "Config": {}, "Mounts": [],
     "NetworkSettings": {"Networks": {}}},
])

DOCKER_IMAGES = "\n".join(json.dumps(row) for row in [
    {"Containers": "N/A", "CreatedAt": "2026-11-24 00:44:26 +0100 CET", "ID": "sha256:" + "1" * 64, "Repository": "postgres", "Tag": "17", "Size": "1.1GB"},
    {"Containers": "N/A", "CreatedAt": "2026-11-24 00:44:26 +0100 CET", "ID": "sha256:" + "2" * 64, "Repository": "shop-api", "Tag": "latest", "Size": "939MB"},
    {"CreatedAt": "2026-03-23 22:33:59 +0100 CET", "ID": "sha256:" + "3" * 64, "Repository": "hello-world", "Tag": "latest", "Size": "25.9kB"},
    {"CreatedAt": "2026-01-01 10:00:00 +0100 CET", "ID": "sha256:" + "7" * 64, "Repository": "<none>", "Tag": "<none>", "Size": "120MB"},
    {"CreatedAt": "2026-01-02 10:00:00 +0100 CET", "ID": "sha256:" + "8" * 64, "Repository": "<none>", "Tag": "<none>", "Size": "30MB"},
    {"CreatedAt": "2026-01-03 10:00:00 +0100 CET", "ID": "sha256:" + "9" * 64, "Repository": "alpine", "Tag": "3.20", "Size": "8.83MB"},
])

PODMAN_IMAGES = json.dumps([
    {"Id": "5" * 64, "RepoTags": ["docker.io/library/redis:8", "localhost:5000/redis:cache"], "Size": 117000000, "Created": 1760000000, "Containers": 1},
    {"Id": "6" * 64, "RepoTags": ["docker.io/library/alpine:latest"], "Size": 8830000, "Created": 1760000500},
    {"Id": "a1" * 32, "RepoTags": None, "Size": 50000000, "Created": 1750000000, "Dangling": True},
])

DOCKER_VOLUMES = "\n".join(json.dumps(row) for row in [
    {"Driver": "local", "Labels": "com.docker.compose.project=shop,com.docker.compose.volume=pgdata", "Name": "shop_pgdata", "Scope": "local", "Size": "N/A"},
    {"Driver": "local", "Labels": "com.docker.compose.project=shop", "Name": "shop_uploads", "Scope": "local"},
    {"Driver": "local", "Labels": "", "Name": "old_data", "Scope": "local"},
    {"Driver": "local", "Labels": "com.docker.volume.anonymous=", "Name": "0" * 64, "Scope": "local"},
])

PODMAN_VOLUMES = json.dumps([
    {"Name": "notes_redis", "Driver": "local", "CreatedAt": "2026-11-20T10:00:00.123+01:00", "Labels": {"com.docker.compose.project": "notes"}},
    {"Name": "scratch", "Driver": "local", "Labels": {}},
])

DOCKER_DF_V = json.dumps({"Images": [], "Containers": [], "BuildCache": [], "Volumes": [
    {"Name": "shop_pgdata", "Links": "1", "Size": "148MB"}, {"Name": "old_data", "Links": "0", "Size": "2.5GB"}]})

DOCKER_DF = "\n".join(json.dumps(row) for row in [
    {"Active": "2", "Reclaimable": "5.071GB (81%)", "Size": "6.188GB", "TotalCount": "10", "Type": "Images"},
    {"Active": "1", "Reclaimable": "9.612GB (96%)", "Size": "9.911GB", "TotalCount": "9", "Type": "Local Volumes"},
])

DOCKER_NETWORKS = "\n".join(json.dumps(row) for row in [
    {"CreatedAt": "2026-12-07 13:44:51.13226618 +0100 CET", "Driver": "bridge", "ID": "n1" * 32, "Labels": "", "Name": "bridge", "Scope": "local", "Internal": "false"},
    {"Driver": "host", "ID": "n2" * 32, "Labels": "", "Name": "host", "Scope": "local"},
    {"Driver": "null", "ID": "n3" * 32, "Labels": "", "Name": "none", "Scope": "local"},
    {"Driver": "bridge", "ID": "n4" * 32, "Labels": "com.docker.compose.project=shop,com.docker.compose.network=default", "Name": "shop_default", "Scope": "local"},
    {"Driver": "bridge", "ID": "n5" * 32, "Labels": "", "Name": "leftover", "Scope": "local"},
])

PODMAN_NETWORKS = json.dumps([
    {"name": "podman", "id": "p1" * 32, "driver": "bridge", "created": "2026-11-20T10:00:00.123456789+01:00", "internal": False, "labels": {}},
    {"name": "notes_default", "id": "p2" * 32, "driver": "bridge", "labels": {"com.docker.compose.project": "notes"}},
])


class FakeEngine:
    """plat.run replaced: answers by argv prefix and records every command that ran."""

    def __init__(self, answers, argv=("docker",)):
        self.answers = [(list(argv) + list(prefix), result) for prefix, result in answers]
        self.calls = []
        self.argv = list(argv)

    def __call__(self, argv, **_kwargs):
        self.calls.append(list(argv))
        for prefix, result in self.answers:
            if argv[:len(prefix)] == prefix:
                return plat.Result(*result)
        return plat.Result(1, "", "unexpected command: " + " ".join(argv))

    def ran(self, *words):
        return [call for call in self.calls if call[len(self.argv):len(self.argv) + len(words)] == list(words)]


class DockerTestCase(unittest.TestCase):
    def use(self, answers, argv=("docker",), name="Docker"):
        self.fake = FakeEngine(answers, argv)
        plat.run = self.fake
        engine = {"argv": list(argv), "name": name, "ok": True, "compose": True, "compose_argv": list(argv) + ["compose"],
                  "server": "29.1.0", "detail": f"{name} 29.1.0"}
        compose._engine = engine
        compose.engine = lambda refresh=False: engine  # no real engine detection: CI has no docker
        dockerctl.forget()
        return self.fake

    def setUp(self):
        self.saved = (plat.run, compose._engine, compose.engine, plat.MAC, plat.LINUX, plat.WINDOWS, plat.HOME)
        # The backup folders are made under the test's own home: on a Mac a temporary folder is outside the real
        # home, where backups are refused, and nothing may land in the real one.
        plat.HOME = TMP
        dockerctl.forget()

    def tearDown(self):
        plat.run, compose._engine, compose.engine, plat.MAC, plat.LINUX, plat.WINDOWS, plat.HOME = self.saved
        dockerctl.forget()


def docker_answers(changes=None):
    answers = {
        ("ps",): (0, DOCKER_PS, ""),
        ("container", "inspect"): (0, DOCKER_INSPECT, ""),
        ("images",): (0, DOCKER_IMAGES, ""),
        ("volume", "ls"): (0, DOCKER_VOLUMES, ""),
        ("system", "df", "-v"): (0, DOCKER_DF_V, ""),
        ("system", "df"): (0, DOCKER_DF, ""),
        ("network", "ls"): (0, DOCKER_NETWORKS, ""),
        ("info",): (0, '["name=apparmor","name=seccomp,profile=builtin"]', ""),
    }
    answers.update(changes or {})
    # Longer prefixes first, so "system df -v" is not answered as "system df".
    return sorted(answers.items(), key=lambda item: -len(item[0]))


PODMAN = ("podman",)


def podman_answers():
    return [(("ps",), (0, PODMAN_PS, "")), (("container", "inspect"), (0, PODMAN_INSPECT, "")), (("images",), (0, PODMAN_IMAGES, "")),
            (("volume", "ls"), (0, PODMAN_VOLUMES, "")), (("system", "df"), (1, "", "unsupported")), (("network", "ls"), (0, PODMAN_NETWORKS, ""))]


class ParsingTest(DockerTestCase):
    def test_json_lines_and_json_array(self):
        self.assertEqual(len(dockerctl.json_rows(DOCKER_PS)), 4)
        self.assertEqual(len(dockerctl.json_rows(PODMAN_PS)), 2)
        self.assertEqual(dockerctl.json_rows(""), [])
        self.assertEqual(dockerctl.json_rows("null"), [])
        self.assertEqual(len(dockerctl.json_rows(DOCKER_DF_V)), 1, "system df -v prints one object")

    def test_docker_containers(self):
        self.use(docker_answers())
        rows, error = dockerctl.containers()
        self.assertEqual(error, "")
        by_name = {r["name"]: r for r in rows}
        self.assertEqual(set(by_name), {"shop-db-1", "shop-api-1", "sweet_chebyshev", "blog-redis-1"})
        db = by_name["shop-db-1"]
        self.assertEqual((db["state"], db["health"], db["project"], db["service"], db["project_dir"]), ("running", "healthy", "shop", "db", "/w/shop"))
        self.assertEqual(db["ports"], [{"host_ip": "127.0.0.1", "published": 55432, "target": 5432, "protocol": "tcp"}])
        self.assertEqual(db["volumes"], ["shop_pgdata"], "bind mounts are not volumes")
        self.assertEqual(db["image_id"], "1" * 64)
        self.assertEqual(db["created"], 1795896261.0)
        self.assertNotIn("labels", db)
        api = by_name["shop-api-1"]
        self.assertEqual([(p["published"], p["target"]) for p in api["ports"]], [(8000, 80), (None, 9000)],
                         "the same port on IPv4 and IPv6 shows once; an unpublished one has no host port")
        self.assertEqual(by_name["blog-redis-1"]["ports"][0]["published"], 3000, "a range starts at its first port")
        self.assertEqual(by_name["sweet_chebyshev"]["project"], "")
        self.assertNotIn("hunter2", json.dumps(rows), "the list never carries the environment")

    def test_labels_keep_commas_inside_values(self):
        found = dockerctl.labels("a=1,files=/x/a.yml,/x/b.yml,b=2")
        self.assertEqual(found, {"a": "1", "files": "/x/a.yml,/x/b.yml", "b": "2"})
        self.assertEqual(dockerctl.labels({"a": None}), {"a": ""})

    def test_podman_containers(self):
        self.use(podman_answers(), argv=PODMAN, name="Podman")
        self.assertTrue(dockerctl.is_podman())
        rows, error = dockerctl.containers()
        self.assertEqual(error, "")
        self.assertIn(["podman", "ps", "-a", "--no-trunc", "--format", "json"], self.fake.calls)
        cache, lonely = rows[1], rows[0]
        self.assertEqual((cache["name"], cache["project"], cache["service"], cache["state"]), ("notes_cache_1", "notes", "cache", "running"))
        self.assertEqual(cache["ports"], [{"host_ip": "", "published": 16379, "target": 6379, "protocol": "tcp"}])
        self.assertEqual(cache["volumes"], ["notes_redis"])
        self.assertEqual(cache["created"], 1764000000.0)
        self.assertEqual((lonely["name"], lonely["status"], lonely["ports"], lonely["project"]), ("lonely", "exited", [], ""))

    def test_grouping_by_project(self):
        self.use(docker_answers())
        groups = dockerctl.group_by_project(dockerctl.containers()[0])
        self.assertEqual([g["title"] for g in groups], ["blog", "shop", "Other containers"])
        shop = groups[1]
        self.assertEqual(([c["name"] for c in shop["containers"]], shop["running"], shop["dir"], shop["compose"]),
                         (["shop-api-1", "shop-db-1"], 1, "/w/shop", True))
        self.assertFalse(groups[2]["compose"])
        self.assertEqual(dockerctl.group_by_project([]), [])

    def test_docker_images_and_usage(self):
        self.use(docker_answers())
        rows, error = dockerctl.images()
        self.assertEqual(error, "")
        by_name = {r["name"]: r for r in rows if r["name"]}
        self.assertEqual(by_name["postgres:17"]["used_by"], ["shop-db-1"])
        self.assertEqual(by_name["postgres:17"]["size"], 1100000000)
        self.assertEqual(by_name["postgres:17"]["size_text"], "1.1GB")
        self.assertEqual(by_name["alpine:3.20"]["containers"], 0)
        self.assertEqual(by_name["hello-world:latest"]["used_by"], ["sweet_chebyshev"], "stopped containers count")
        self.assertEqual(sum(1 for r in rows if r["dangling"]), 2)
        self.assertTrue(rows[-1]["dangling"], "dangling images list last")
        self.assertEqual(by_name["postgres:17"]["created"], 1795477466.0)

    def test_podman_images(self):
        self.use(podman_answers(), argv=PODMAN, name="Podman")
        rows, _ = dockerctl.images()
        names = [r["name"] for r in rows]
        self.assertIn("docker.io/library/redis:8", names)
        self.assertIn("localhost:5000/redis:cache", names, "a registry port is not a tag")
        redis = next(r for r in rows if r["name"] == "docker.io/library/redis:8")
        self.assertEqual((redis["used_by"], redis["size_text"]), (["notes_cache_1"], "117MB"))
        dangling = [r for r in rows if r["dangling"]]
        self.assertEqual(len(dangling), 1)
        self.assertEqual(dangling[0]["repository"], "<none>")

    def test_volumes_with_sizes_and_users(self):
        self.use(docker_answers())
        rows, error = dockerctl.volumes()
        self.assertEqual(error, "")
        by_name = {r["name"]: r for r in rows}
        self.assertEqual((by_name["shop_pgdata"]["size_text"], by_name["shop_pgdata"]["size"], by_name["shop_pgdata"]["used_by"], by_name["shop_pgdata"]["project"]),
                         ("148MB", 148000000, ["shop-db-1"], "shop"))
        self.assertEqual(by_name["shop_uploads"]["used_by"], ["shop-api-1"], "a stopped container still uses its volume")
        self.assertEqual(by_name["old_data"]["used_by"], [])
        self.assertTrue(by_name["0" * 64]["anonymous"])
        self.assertEqual(rows[-1]["name"], "0" * 64, "anonymous volumes list last")

    def test_podman_volumes_and_networks(self):
        self.use(podman_answers(), argv=PODMAN, name="Podman")
        volumes, _ = dockerctl.volumes()
        self.assertEqual({v["name"]: v["used_by"] for v in volumes}, {"notes_redis": ["notes_cache_1"], "scratch": []})
        self.assertEqual(volumes[0]["size_text"], "", "no sizes when Podman's df can't tell")
        networks, _ = dockerctl.networks()
        by_name = {n["name"]: n for n in networks}
        self.assertTrue(by_name["podman"]["default"])
        self.assertEqual((by_name["notes_default"]["containers"], by_name["notes_default"]["project"]), (["notes_cache_1"], "notes"))

    def test_docker_networks(self):
        self.use(docker_answers())
        rows, _ = dockerctl.networks()
        self.assertEqual([r["name"] for r in rows[:3]], ["bridge", "host", "none"], "the engine's own networks first")
        by_name = {r["name"]: r for r in rows}
        self.assertEqual(by_name["shop_default"]["containers"], ["shop-api-1", "shop-db-1"])
        self.assertEqual(by_name["bridge"]["containers"], ["sweet_chebyshev"])
        self.assertEqual(by_name["leftover"]["containers"], [])
        self.assertIsNotNone(by_name["bridge"]["created"])

    def test_sizes_and_times(self):
        self.assertEqual(dockerctl.parse_size("4.1kB (virtual 49.2kB)"), 4100)
        self.assertEqual(dockerctl.parse_size("1.5GiB"), 1610612736)
        self.assertIsNone(dockerctl.parse_size("N/A"))
        self.assertEqual((dockerctl.parse_size("-1B"), dockerctl.size_text("-1B"), dockerctl.size_text("N/A")), (None, "", ""))
        self.assertEqual(dockerctl.human_size(1192000000), "1.19GB")
        self.assertEqual(dockerctl.human_size(999999), "1MB")
        self.assertEqual(dockerctl.human_size(0), "0B")
        self.assertEqual(dockerctl.parse_time("2026-11-28T20:04:21.617542353Z"), 1795896261.0)
        self.assertEqual(dockerctl.parse_time("2026-11-20T10:00:00.123+01:00"), 1795165200.0)
        self.assertIsNone(dockerctl.parse_time("2 hours ago"))

    def test_disk_summary(self):
        self.use(docker_answers({("compose", "version"): (0, "v2.39.1\n", ""), ("context", "show"): (0, "default\n", "")}))
        status = dockerctl.engine_status(refresh=True)
        self.assertEqual((status["ok"], status["compose"], status["context"], status["server"]), (True, "2.39.1", "default", "29.1.0"))
        self.assertEqual(status["disk"][0], {"type": "Images", "total": "10", "active": "2", "size": "6.188GB", "reclaimable": "5.071GB (81%)"})

    def test_engine_down_gives_hint_and_no_lists_break(self):
        self.use([(("ps",), (1, "", "Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?"))])
        rows, error = dockerctl.containers()
        self.assertEqual(rows, [])
        self.assertIn("Cannot connect", error)


class SecretsTest(unittest.TestCase):
    def test_secret_values_never_reach_the_page(self):
        data = dockerctl.mask(json.loads(DOCKER_INSPECT)[0])
        text = json.dumps(data)
        for secret in ("hunter2", "tok-123", "pw-in-url", "flag-secret", "key-secret"):
            self.assertNotIn(secret, text)
        env = data["Config"]["Env"]
        self.assertIn("POSTGRES_USER=shop", env, "other values stay")
        self.assertIn(f"POSTGRES_PASSWORD={dockerctl.HIDDEN}", env)
        self.assertIn("EMPTY_SECRET=", env, "an empty value has nothing to hide")
        self.assertIn("PATH=/usr/local/bin:/usr/bin", env)
        self.assertEqual(data["Config"]["Cmd"], ["postgres", "--requirepass", dockerctl.HIDDEN, f"--auth-key={dockerctl.HIDDEN}", "-c", "max_connections=200"])
        self.assertIn("postgres://shop:", data["Config"]["Env"][3])
        self.assertEqual(data["Config"]["Image"], "postgres:17")

    def test_podman_create_command_and_labels(self):
        data = dockerctl.mask(json.loads(PODMAN_INSPECT)[0])
        self.assertNotIn("red-secret", json.dumps(data))
        labels = dockerctl.mask({"Labels": {"traefik.basicauth.password": "x", "app": "shop"}})["Labels"]
        self.assertEqual(labels, {"traefik.basicauth.password": dockerctl.HIDDEN, "app": "shop"})

    def test_inspect_route_masks(self):
        saved = (plat.run, compose._engine)
        try:
            plat.run = FakeEngine([(("ps",), (0, DOCKER_PS, "")), (("container", "inspect"), (0, DOCKER_INSPECT, ""))])
            compose._engine = {"argv": ["docker"], "name": "Docker", "ok": True}
            dockerctl.forget()
            found = dockerctl.inspect_container("shop-db-1")
            self.assertEqual(found["name"], "shop-db-1")
            self.assertNotIn("hunter2", json.dumps(found))
        finally:
            plat.run, compose._engine = saved
            dockerctl.forget()


class RefusalTest(DockerTestCase):
    def test_running_container_is_not_removed(self):
        fake = self.use(docker_answers())
        with self.assertRaises(dockerctl.DockerError) as caught:
            dockerctl.remove_container("shop-db-1")
        self.assertIn("Stop it first", str(caught.exception))
        self.assertEqual(fake.ran("rm"), [])

    def test_stopped_container_is_removed_without_v(self):
        fake = self.use(docker_answers({("rm",): (0, "c" * 64, "")}))
        message = dockerctl.remove_container("sweet_chebyshev")
        self.assertIn("volumes are kept", message)
        self.assertEqual(fake.ran("rm"), [["docker", "rm", "c" * 64]], "never -f or -v")

    def test_unknown_or_odd_container(self):
        self.use(docker_answers())
        with self.assertRaises(dockerctl.DockerError):
            dockerctl.container_action("--all", "stop")
        with self.assertRaises(dockerctl.DockerError):
            dockerctl.container_action("gone", "stop")
        with self.assertRaises(dockerctl.DockerError):
            dockerctl.container_action("shop-db-1", "kill")

    def test_image_in_use_is_refused(self):
        fake = self.use(docker_answers())
        with self.assertRaises(dockerctl.DockerError) as caught:
            dockerctl.remove_image("sha256:" + "3" * 64, "hello-world:latest")
        self.assertIn("sweet_chebyshev", str(caught.exception), "a stopped container counts")
        self.assertEqual(fake.ran("rmi"), [])

    def test_unused_image_is_removed_by_name_without_f(self):
        fake = self.use(docker_answers({("rmi",): (0, "Untagged: alpine:3.20", "")}))
        dockerctl.remove_image("9" * 64, "alpine:3.20")
        self.assertEqual(fake.ran("rmi"), [["docker", "rmi", "alpine:3.20"]])

    def test_dangling_summary_and_prune_is_dangling_only(self):
        fake = self.use(docker_answers({("image", "prune"): (0, "Deleted Images:\ndeleted: sha256:" + "7" * 64 + "\n\nTotal reclaimed space: 150MB\n", "")}))
        self.assertEqual(dockerctl.dangling(), {"count": 2, "size": 150000000, "size_text": "150MB"})
        self.assertIn("150MB", dockerctl.prune_dangling())
        self.assertEqual(fake.ran("image", "prune"), [["docker", "image", "prune", "-f"]], "never -a")

    def test_volume_in_use_is_refused(self):
        fake = self.use(docker_answers())
        with self.assertRaises(dockerctl.DockerError) as caught:
            dockerctl.remove_volume("shop_uploads", "shop_uploads")
        self.assertIn("shop-api-1", str(caught.exception))
        self.assertEqual(fake.ran("volume", "rm"), [])

    def test_volume_needs_its_name_typed(self):
        fake = self.use(docker_answers({("volume", "rm"): (0, "old_data", "")}))
        with self.assertRaises(dockerctl.DockerError):
            dockerctl.remove_volume("old_data", "yes")
        self.assertEqual(fake.ran("volume", "rm"), [])
        dockerctl.remove_volume("old_data", "old_data")
        self.assertEqual(fake.ran("volume", "rm"), [["docker", "volume", "rm", "old_data"]], "never -f")

    def test_nothing_is_removed_when_users_cant_be_checked(self):
        fake = self.use(docker_answers({("ps",): (1, "", "Cannot connect to the Docker daemon")}))
        with self.assertRaises(dockerctl.DockerError) as caught:
            dockerctl.remove_volume("old_data", "old_data")
        self.assertIn("Could not check", str(caught.exception))
        self.assertEqual(fake.ran("volume", "rm"), [])

    def test_default_networks_stay(self):
        fake = self.use(docker_answers())
        for name in ("bridge", "host", "none", "podman"):
            with self.assertRaises(dockerctl.DockerError):
                dockerctl.remove_network(name)
        with self.assertRaises(dockerctl.DockerError) as caught:
            dockerctl.remove_network("shop_default")
        self.assertIn("shop-api-1", str(caught.exception))
        self.assertEqual(fake.ran("network", "rm"), [])

    def test_unused_network_is_removed(self):
        fake = self.use(docker_answers({("network", "rm"): (0, "leftover", "")}))
        dockerctl.remove_network("leftover")
        self.assertEqual(fake.ran("network", "rm"), [["docker", "network", "rm", "leftover"]])

    def test_restore_never_into_an_existing_volume(self):
        fake = self.use(docker_answers())
        folder = tempfile.mkdtemp(dir=TMP)
        backup = os.path.join(folder, "shop_pgdata-20261207-101500.tar.gz")
        with open(backup, "wb") as file:
            file.write(b"\x1f\x8b")
        with self.assertRaises(dockerctl.DockerError) as caught:
            dockerctl.restore_plan(backup, "shop_pgdata")
        self.assertIn("exists already", str(caught.exception))
        with self.assertRaises(dockerctl.DockerError):
            dockerctl.restore_plan(os.path.join(folder, "missing.tar.gz"), "fresh")
        with self.assertRaises(dockerctl.DockerError):
            dockerctl.restore_plan(backup, "-v")
        plan = dockerctl.restore_plan(backup, "shop_pgdata_restored")
        self.assertEqual(plan["argv"], ["docker", "run", "--rm", "-v", "shop_pgdata_restored:/to", "-v", f"{folder}:/from:ro", "alpine",
                                        "tar", "xzf", "/from/shop_pgdata-20261207-101500.tar.gz", "-C", "/to"])
        self.assertEqual(fake.ran("run"), [], "a plan runs nothing")

    def test_backup_plan_mounts_the_volume_read_only(self):
        plat.LINUX, plat.MAC, plat.WINDOWS = True, False, False
        self.use(docker_answers())
        folder = os.path.join(tempfile.mkdtemp(dir=TMP), "backups")
        plan = dockerctl.backup_plan("shop_pgdata", folder)
        self.assertTrue(os.path.isdir(folder), "the folder is made")
        argv = plan["argv"]
        self.assertEqual(argv[:8], ["docker", "run", "--rm", "-v", "shop_pgdata:/from:ro", "-v", f"{folder}:/to", "alpine"])
        self.assertTrue(plan["file"].startswith(os.path.join(folder, "shop_pgdata-")) and plan["file"].endswith(".tar.gz"))
        if hasattr(os, "getuid"):
            self.assertEqual(argv[-1], f"{os.getuid()}:{os.getgid()}", "the file is handed to the user on Docker Engine")
        with self.assertRaises(dockerctl.DockerError):
            dockerctl.backup_plan("no_such_volume", folder)

    def test_backups_outside_home_refused_on_macos(self):
        plat.MAC, plat.LINUX = True, False
        with self.assertRaises(dockerctl.DockerError):
            dockerctl.backup_folder("/Volumes/External/backups")
        self.assertEqual(dockerctl.backup_folder(None), dockerctl.default_backup_folder())

    def test_backups_listing(self):
        folder = tempfile.mkdtemp(dir=TMP)
        for name, age in (("a-20260101-000000.tar.gz", 100), ("b.tgz", 10), ("notes.txt", 0)):
            path = os.path.join(folder, name)
            with open(path, "w", encoding="utf-8") as file:
                file.write("x")
            os.utime(path, (time.time() - age, time.time() - age))
        found = dockerctl.backups(folder)
        self.assertEqual([f["name"] for f in found["files"]], ["b.tgz", "a-20260101-000000.tar.gz"])
        self.assertFalse(dockerctl.backups(os.path.join(folder, "nope"))["exists"])

    def test_pull_names(self):
        self.use(docker_answers())
        self.assertEqual(dockerctl.pull_argv("ghcr.io/owner/app:1.2"), ["docker", "pull", "ghcr.io/owner/app:1.2"])
        for bad in ("--all-tags", "", "a b", "x;rm"):
            with self.assertRaises(dockerctl.DockerError):
                dockerctl.pull_argv(bad)


class WslTest(DockerTestCase):
    def test_windows_paths_as_wsl_sees_them(self):
        self.assertEqual(dockerctl.wsl_path(r"C:\Users\x\ervin-dev-tools-backups"), "/mnt/c/Users/x/ervin-dev-tools-backups")
        self.assertEqual(dockerctl.wsl_path("D:/data/"), "/mnt/d/data")
        self.assertEqual(dockerctl.wsl_path("C:\\"), "/mnt/c")
        self.assertEqual(dockerctl.wsl_path(r"\\wsl$\Ubuntu\home\x\backups"), "/home/x/backups")
        self.assertEqual(dockerctl.wsl_path(r"\\wsl.localhost\Ubuntu-24.04\home\x"), "/home/x")
        self.assertEqual(dockerctl.wsl_path("/home/x/backups"), "/home/x/backups")

    def test_backup_through_wsl_uses_the_wsl_path(self):
        plat.WINDOWS, plat.LINUX, plat.MAC = True, False, False
        self.use(docker_answers(), argv=("wsl", "-e", "docker"), name="Docker in WSL")
        self.assertTrue(dockerctl.in_wsl())
        self.assertEqual(dockerctl.engine_path(r"C:\Users\x\backups"), "/mnt/c/Users/x/backups")
        folder = tempfile.mkdtemp(dir=TMP)
        plan = dockerctl.backup_plan("old_data", folder)
        self.assertEqual(plan["argv"][:3], ["wsl", "-e", "docker"])
        self.assertIn(f"{dockerctl.wsl_path(folder)}:/to", plan["argv"])
        tail = plan["argv"][-7:]
        self.assertEqual((tail[0], tail[1:3], tail[4:]), ("alpine", ["tar", "czf"], ["-C", "/from", "."]))
        self.assertTrue(tail[3].startswith("/to/old_data-") and tail[3].endswith(".tar.gz"))
        self.assertNotIn("chown", " ".join(plan["argv"]), "no chown through WSL")

    def test_a_mac_backup_stays_in_the_home_folder(self):
        self.use(docker_answers())
        plat.MAC, plat.LINUX, plat.WINDOWS = True, False, False
        outside = tempfile.mkdtemp()
        with self.assertRaises(dockerctl.DockerError) as caught:
            dockerctl.backup_plan("shop_pgdata", outside)
        self.assertIn("home folder", str(caught.exception))
        self.assertTrue(dockerctl.backup_plan("shop_pgdata", tempfile.mkdtemp(dir=TMP))["file"].endswith(".tar.gz"))

    def test_podman_backup_names_the_registry(self):
        self.use(podman_answers(), argv=PODMAN, name="Podman")
        plan = dockerctl.backup_plan("scratch", tempfile.mkdtemp(dir=TMP))
        self.assertIn("docker.io/library/alpine", plan["argv"])
        self.assertNotIn("chown", " ".join(plan["argv"]), "rootless Podman writes the file as the user already")


class EngineControlTest(DockerTestCase):
    def test_linux_start_opens_a_terminal_with_sudo(self):
        plan = dockerctl.engine_plan("start", "systemd")
        self.assertEqual((plan["argv"], plan["terminal"]), (["sudo", "systemctl", "start", "docker"], True))
        plan = dockerctl.engine_plan("start", "wsl")
        self.assertEqual((plan["argv"], plan["terminal"]), (["wsl", "-e", "sudo", "service", "docker", "start"], True))
        self.assertFalse(dockerctl.engine_plan("start", "systemd-user")["terminal"])

    def test_colima_and_podman_machine(self):
        plan = dockerctl.engine_plan("start", "colima", cpu="2", memory="4", disk="60")
        self.assertEqual(plan["argv"], ["colima", "start", "--cpu", "2", "--memory", "4", "--disk", "60"])
        self.assertFalse(plan["terminal"])
        self.assertEqual(dockerctl.engine_plan("stop", "colima")["argv"], ["colima", "stop"])
        self.assertEqual(dockerctl.engine_plan("stop", "podman-machine")["argv"], ["podman", "machine", "stop"])
        with self.assertRaises(dockerctl.DockerError):
            dockerctl.engine_plan("start", "colima", cpu="2; rm", memory="4", disk="60")
        with self.assertRaises(dockerctl.DockerError):
            dockerctl.engine_plan("stop", "systemd")

    def test_linux_engine_down_offers_the_terminal(self):
        plat.LINUX, plat.MAC, plat.WINDOWS = True, False, False
        found = dockerctl.control({"argv": ["docker"], "name": "Docker", "ok": False})
        self.assertIn(found["kind"], ("systemd", "systemd-user"))
        self.assertEqual(dockerctl.control({"argv": ["docker"], "name": "Docker", "ok": True})["kind"], "")


if __name__ == "__main__":
    unittest.main()
