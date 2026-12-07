"""Phone & emulator: parsers, AVD files, the SDK repository list, simctl output and the argv the page starts."""

import io
import os
import sys
import tarfile
import tempfile
import unittest
import zipfile
from unittest import mock

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

from ervin_dev_tools.core import android, ios, plat  # noqa: E402

DEVICES = """List of devices attached
R58XC007KCL            device usb:1-2 product:a16nsxx model:SM_A165F device:a16 transport_id:2
emulator-5554          device product:sdk_gphone64_x86_64 model:sdk_gphone64_x86_64 device:emu64xa transport_id:3
192.168.0.31:5555      device product:a16nsxx model:SM_A165F device:a16 transport_id:4
adb-R58XC007KCL-Ab12Cd._adb-tls-connect._tcp device product:a16nsxx model:SM_A165F device:a16 transport_id:5
R58OTHER               unauthorized usb:1-1 transport_id:6
emulator-5556          offline transport_id:7
0123456789ABCDEF       no permissions (missing udev rules? user is in the plugdev group); see [http://developer.android.com/tools/device.html] usb:1-3 transport_id:8

"""

REPOSITORY = """<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<sdk:sdk-repository xmlns:sdk="http://schemas.android.com/sdk/android/repo/repository2/03" xmlns:common="http://schemas.android.com/repository/android/common/02">
  <channel id="channel-0">stable</channel>
  <channel id="channel-3">canary</channel>
  <remotePackage path="cmdline-tools;latest">
    <type-details xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:type="generic:genericDetailsType"/>
    <revision><major>20</major><minor>0</minor></revision>
    <display-name>Android SDK Command-line Tools (latest)</display-name>
    <channelRef ref="channel-3"/>
    <archives><archive><complete><size>1</size><checksum type="sha1">ffff</checksum><url>commandlinetools-linux-canary_latest.zip</url></complete><host-os>linux</host-os></archive></archives>
  </remotePackage>
  <remotePackage path="cmdline-tools;latest">
    <revision><major>19</major><minor>0</minor></revision>
    <channelRef ref="channel-0"/>
    <archives>
      <archive><complete><size>164000000</size><checksum type="sha1">aaaa1111</checksum><url>commandlinetools-mac-1234_latest.zip</url></complete><host-os>macosx</host-os></archive>
      <archive><complete><size>165000000</size><checksum type="sha1">bbbb2222</checksum><url>commandlinetools-linux-1234_latest.zip</url></complete><host-os>linux</host-os></archive>
      <archive><complete><size>166000000</size><checksum type="sha1">cccc3333</checksum><url>commandlinetools-win-1234_latest.zip</url></complete><host-os>windows</host-os></archive>
    </archives>
  </remotePackage>
  <remotePackage path="platform-tools">
    <revision><major>36</major></revision>
    <archives><archive><complete><size>1</size><checksum>dddd</checksum><url>platform-tools.zip</url></complete><host-os>linux</host-os></archive></archives>
  </remotePackage>
</sdk:sdk-repository>
"""

SIMCTL = """{"devices": {
  "com.apple.CoreSimulator.SimRuntime.iOS-18-2": [
    {"udid": "A1", "name": "iPhone 16", "state": "Shutdown", "isAvailable": true},
    {"udid": "A2", "name": "iPhone 16 Pro", "state": "Booted", "isAvailable": true},
    {"udid": "A3", "name": "Old", "state": "Shutdown", "isAvailable": false}
  ],
  "com.apple.CoreSimulator.SimRuntime.watchOS-11-0": []
}}"""


class AdbParsing(unittest.TestCase):
    def test_devices(self):
        found = {d["serial"]: d for d in android.parse_devices(DEVICES)}
        self.assertEqual(len(found), 7)
        self.assertEqual(found["R58XC007KCL"]["kind"], "usb")
        self.assertEqual(found["R58XC007KCL"]["model"], "SM A165F")
        self.assertEqual(found["emulator-5554"]["kind"], "emulator")
        self.assertEqual(found["192.168.0.31:5555"]["kind"], "wifi")
        self.assertEqual(found["adb-R58XC007KCL-Ab12Cd._adb-tls-connect._tcp"]["kind"], "wifi")
        self.assertEqual(found["R58OTHER"]["state"], "unauthorized")
        self.assertIn("Allow", found["R58OTHER"]["hint"])
        self.assertEqual(found["emulator-5556"]["state"], "offline")
        self.assertEqual(found["0123456789ABCDEF"]["state"], "no permissions")
        self.assertIsNone(found["R58XC007KCL"]["hint"])

    def test_devices_empty_and_daemon_lines(self):
        text = "* daemon not running; starting now at tcp:5037\n* daemon started successfully\nList of devices attached\n\n"
        self.assertEqual(android.parse_devices(text), [])

    def test_reverse(self):
        text = "UsbFfs tcp:8081 tcp:8081\nUsbFfs tcp:8000 tcp:8000\n(reverse) tcp:8025 tcp:8025\nhost-19 tcp:8081 tcp:8081\n"
        self.assertEqual(android.parse_reverse(text), [8000, 8025, 8081])
        self.assertEqual(android.parse_reverse(""), [])

    def test_info(self):
        info = android.parse_info("SM-A165F\r\n15\r\n35\r\n1\r\narm64-v8a\r\nsamsung\r\n  level: 80\r\n")
        self.assertEqual(info, {"model": "SM-A165F", "android": "15", "sdk": "35", "booted": True, "abi": "arm64-v8a",
                                "manufacturer": "samsung", "battery": 80})
        self.assertFalse(android.parse_info("")["booted"])
        self.assertIsNone(android.parse_info("x\n")["battery"])

    def test_logcat_argv(self):
        with mock.patch.object(android, "adb_path", return_value="/sdk/adb"):
            self.assertEqual(android.logcat_argv("S", react_native=True)[-1], "*:S")
            self.assertIn("ReactNativeJS:V", android.logcat_argv("S", react_native=True))
            self.assertEqual(android.logcat_argv("S", pid="123")[-1], "--pid=123")
            self.assertEqual(android.logcat_argv("S")[-1], "*:W")
            self.assertEqual(android.logcat_argv("S")[:3], ["/sdk/adb", "-s", "S"])


class Emulator(unittest.TestCase):
    def setUp(self):
        self.home = tempfile.mkdtemp()
        self.sdk = tempfile.mkdtemp()
        image = os.path.join(self.sdk, "system-images", "android-36", "google_apis", "x86_64")
        os.makedirs(image)
        with open(os.path.join(image, "source.properties"), "w") as file:
            file.write("AndroidVersion.ApiLevel=36\nSystemImage.Abi=x86_64\nSystemImage.TagId=google_apis\nSystemImage.TagDisplay=Google APIs\n")
        self.env = mock.patch.dict(os.environ, {"ANDROID_AVD_HOME": self.home, "ANDROID_HOME": self.sdk})
        self.env.start()

    def tearDown(self):
        self.env.stop()
        import shutil
        shutil.rmtree(self.home, ignore_errors=True)
        shutil.rmtree(self.sdk, ignore_errors=True)

    def test_images(self):
        images = android.system_images()
        self.assertEqual(len(images), 1)
        self.assertEqual(images[0]["api"], "36")
        self.assertEqual(images[0]["package"], "system-images;android-36;google_apis;x86_64")
        self.assertTrue(images[0]["relative"].endswith(os.sep))

    def test_create_list_delete(self):
        image = android.system_images()[0]
        android.create_avd("Light_Phone", image["dir"], 2048, "light")
        avds = android.list_avds()
        self.assertEqual(len(avds), 1)
        avd = avds[0]
        self.assertEqual((avd["name"], avd["ram"], avd["screen"], avd["api"], avd["play_store"]), ("Light_Phone", 2048, "720×1600", "36", False))
        config = android.read_ini(os.path.join(self.home, "Light_Phone.avd", "config.ini"))
        self.assertEqual(config["image.sysdir.1"], os.path.join("system-images", "android-36", "google_apis", "x86_64") + os.sep)
        self.assertEqual(config["hw.cpu.arch"], "x86_64")
        self.assertEqual(config["disk.dataPartition.size"], "6G")
        top = android.read_ini(os.path.join(self.home, "Light_Phone.ini"))
        self.assertEqual(top["target"], "android-36")
        with self.assertRaises(ValueError):
            android.create_avd("Light_Phone", image["dir"])
        with self.assertRaises(ValueError):
            android.create_avd("bad name", image["dir"])
        with self.assertRaises(ValueError):
            android.create_avd("Other", "/no/such/image")
        android.delete_avd("Light_Phone")
        self.assertEqual(android.list_avds(), [])
        self.assertEqual(os.listdir(self.home), [])

    def test_delete_never_leaves_the_avd_folder(self):
        outside = tempfile.mkdtemp()
        with open(os.path.join(self.home, "Evil.ini"), "w") as file:
            file.write(f"path={outside}\n")
        android.delete_avd("Evil")
        self.assertTrue(os.path.isdir(outside))
        os.rmdir(outside)

    def test_argv_and_cap(self):
        with mock.patch.object(android, "emulator_path", return_value="/sdk/emulator/emulator"):
            light = android.emulator_argv("Phone", light=True, ram=2048)
            self.assertEqual(light[:3], ["/sdk/emulator/emulator", "-avd", "Phone"])
            for flag in ("-memory", "2048", "-cores", "2", "-no-audio", "-no-boot-anim"):
                self.assertIn(flag, light)
            full = android.emulator_argv("Phone", light=False, cold=True, wipe=True)
            self.assertNotIn("-cores", full)
            self.assertIn("-no-snapshot-load", full)
            self.assertIn("-wipe-data", full)
        self.assertEqual(android.emulator_memory_cap(2048), ("4096M", "5632M"))
        with mock.patch.object(android, "emulator_path", return_value=None):
            with self.assertRaises(RuntimeError):
                android.emulator_argv("Phone")


class Downloads(unittest.TestCase):
    def test_repository(self):
        found = android.parse_repository(REPOSITORY, os_name="linux")
        self.assertEqual(found["url"], "https://dl.google.com/android/repository/commandlinetools-linux-1234_latest.zip")
        self.assertEqual(found["sha1"], "bbbb2222")
        self.assertEqual(found["version"], "19.0")
        self.assertEqual(android.parse_repository(REPOSITORY, os_name="windows")["sha1"], "cccc3333")
        self.assertEqual(android.parse_repository(REPOSITORY, os_name="macosx")["sha1"], "aaaa1111")
        self.assertIsNone(android.parse_repository(REPOSITORY, package="nothing"))

    def test_sha256sums(self):
        text = "9f969d30cc574816077edecda65719c1c70b0aee1df1ba5fa00779ac07b8fd6e  scrcpy-linux-x86_64-v5.0.1.tar.gz\nnot a line\n"
        self.assertEqual(android.parse_sha256sums(text), {"scrcpy-linux-x86_64-v5.0.1.tar.gz": "9f969d30cc574816077edecda65719c1c70b0aee1df1ba5fa00779ac07b8fd6e"})

    def test_scrcpy_asset(self):
        assets = ["scrcpy-linux-x86_64-v5.0.1.tar.gz", "scrcpy-win64-v5.0.1.zip", "scrcpy-winarm64-v5.0.1.zip",
                  "scrcpy-macos-aarch64-v5.0.1.tar.gz", "SHA256SUMS.txt"]
        with mock.patch.multiple(plat, LINUX=True, MAC=False, WINDOWS=False), mock.patch.object(os, "uname", return_value=mock.Mock(machine="x86_64"), create=True):
            self.assertEqual(android.scrcpy_asset_name(assets), "scrcpy-linux-x86_64-v5.0.1.tar.gz")
        with mock.patch.multiple(plat, LINUX=False, MAC=True, WINDOWS=False):
            self.assertIsNone(android.scrcpy_asset_name(assets))
            self.assertIn("brew", android.scrcpy_install_hint())

    def test_extract_refuses_escape(self):
        folder = tempfile.mkdtemp()
        archive = os.path.join(folder, "bad.zip")
        with zipfile.ZipFile(archive, "w") as zipped:
            zipped.writestr("../escape.txt", "no")
        with self.assertRaises(RuntimeError):
            android.extract(archive, os.path.join(folder, "out"))
        self.assertFalse(os.path.exists(os.path.join(folder, "escape.txt")))
        tarred = os.path.join(folder, "bad.tar.gz")
        with tarfile.open(tarred, "w:gz") as tar:
            info = tarfile.TarInfo("../../escape.txt")
            info.size = 2
            tar.addfile(info, io.BytesIO(b"no"))
        with self.assertRaises(RuntimeError):
            android.extract(tarred, os.path.join(folder, "out2"))

    def test_extract_keeps_executable_bit(self):
        folder = tempfile.mkdtemp()
        archive = os.path.join(folder, "ok.zip")
        with zipfile.ZipFile(archive, "w") as zipped:
            info = zipfile.ZipInfo("cmdline-tools/bin/sdkmanager")
            info.external_attr = 0o755 << 16
            zipped.writestr(info, "#!/bin/sh\n")
        android.extract(archive, os.path.join(folder, "out"))
        path = os.path.join(folder, "out", "cmdline-tools", "bin", "sdkmanager")
        if not plat.WINDOWS:
            self.assertTrue(os.access(path, os.X_OK))


class Scrcpy(unittest.TestCase):
    def test_argv(self):
        usb = android.scrcpy_argv("/t/scrcpy", "S1", "usb", title="SM A165F")
        self.assertEqual(usb[:3], ["/t/scrcpy", "-s", "S1"])
        self.assertIn("--stay-awake", usb)
        emulator = android.scrcpy_argv("/t/scrcpy", "emulator-5554", "emulator")
        self.assertNotIn("--stay-awake", emulator)
        app = android.scrcpy_argv("/t/scrcpy", "S1", "usb", mode="app", app_id="com.x")
        self.assertIn("--new-display", app)
        self.assertIn("--start-app=com.x", app)

    def test_finds_project_folder(self):
        folder = tempfile.mkdtemp()
        program = os.path.join(folder, "scrcpy" + android.EXE)
        with open(program, "w") as file:
            file.write("")
        os.chmod(program, 0o755)
        self.assertEqual(android.scrcpy_path(folder), program)
        self.assertEqual(android.scrcpy_path(program), program)


class Ios(unittest.TestCase):
    def test_simctl(self):
        sims = ios.parse_simctl(SIMCTL)
        self.assertEqual([s["udid"] for s in sims], ["A2", "A1"])
        self.assertTrue(sims[0]["booted"])
        self.assertEqual(sims[0]["runtime"], "iOS 18.2")
        self.assertEqual(ios.parse_simctl("not json"), [])

    def test_devicectl(self):
        text = '{"result": {"devices": [{"identifier": "X", "deviceProperties": {"name": "Ervin iPhone", "osVersionNumber": "18.1"}, "hardwareProperties": {"udid": "U1", "marketingName": "iPhone 15"}, "connectionProperties": {"transportType": "wired", "pairingState": "paired"}}]}}'
        self.assertEqual(ios.parse_devicectl(text), [{"udid": "U1", "name": "Ervin iPhone", "model": "iPhone 15", "ios": "18.1", "connection": "wired",
                                                      "paired": True, "developer_mode": "", "available": True, "hint": None}])

    def test_not_a_mac(self):
        with mock.patch.object(plat, "MAC", False):
            self.assertFalse(ios.xcode_ready()["ok"])
            self.assertEqual(ios.simulators(), [])

    def test_uxplay_and_syslog(self):
        self.assertEqual(ios.uxplay_argv("Laptop")[1:], ["-n", "Laptop", "-nh"])
        self.assertEqual(ios.uxplay_argv()[2], ios.receiver_name())
        self.assertEqual(ios.syslog_argv("U1", "Shop")[-2:], ["-p", "Shop"])
        with mock.patch.multiple(plat, LINUX=True, MAC=False, WINDOWS=False):
            self.assertIn("apt install uxplay", ios.uxplay_hint())
        with mock.patch.multiple(plat, LINUX=False, MAC=False, WINDOWS=True):
            self.assertIn("Windows", ios.uxplay_hint())


class MobileApi(unittest.TestCase):
    """The page's routes with a stand-in project, so no server, Docker or device is needed."""

    def setUp(self):
        from ervin_dev_tools.api import mobile
        self.mobile = mobile
        self.project = mock.Mock()
        self.project.facts = {"mobile": [{"rel": "apps/mobile", "dir": "/p/apps/mobile", "framework": "expo", "name": "App",
                                          "android_id": "com.example.app", "ios_bundle": "", "android_dir": None, "ios_dir": None}],
                              "node": [{"dir": "/p/apps/mobile", "manager": "bun"}]}
        self.project.compose_dirs.return_value = []
        self.project.section.return_value = {}

    def test_app_and_ports(self):
        app = self.mobile.pick_app(self.project)
        self.assertEqual(self.mobile.app_id(self.project, app), "com.example.app")
        self.assertEqual(self.mobile.tunnel_ports(self.project), [{"port": 8081, "label": "Metro"}])
        self.project.section.return_value = {"tunnels": [8000, "8081"], "app_id": "com.other"}
        self.assertEqual([p["port"] for p in self.mobile.tunnel_ports(self.project)], [8000, 8081])
        self.assertEqual(self.mobile.app_id(self.project, app), "com.other")

    def test_runner(self):
        with mock.patch.object(plat, "which", side_effect=lambda name: f"/bin/{name}"):
            self.assertEqual(self.mobile.runner("bun"), ["/bin/bunx"])
            self.assertEqual(self.mobile.runner("pnpm"), ["/bin/pnpm", "exec"])
            self.assertEqual(self.mobile.runner("npm"), ["/bin/npx"])

    def test_metro_light_mode(self):
        request = mock.Mock()
        request.project.return_value = self.project
        request.need.return_value = "start"
        request.get.return_value = None
        self.project.id = "abc"
        self.project.jobs.start.return_value = {"key": "mobile:metro"}
        with mock.patch.object(self.mobile, "metro_running", return_value=False), \
                mock.patch.object(self.mobile, "light", return_value=True), \
                mock.patch.object(plat, "which", side_effect=lambda name: f"/bin/{name}"), \
                mock.patch.object(plat, "CACHE", tempfile.mkdtemp()):
            self.mobile.metro(request)
        args, kwargs = self.project.jobs.start.call_args
        self.assertEqual(args[1][:3], ["/bin/bunx", "expo", "start"])
        self.assertEqual(args[1][-2:], ["--max-workers", "4"])
        self.assertEqual(kwargs["memory_cap"], ("4G", "6G"))
        self.assertTrue(kwargs["lower_priority"])
        self.assertTrue(kwargs["keep"])
        self.assertTrue(kwargs["env"]["TMPDIR"].endswith(os.path.join("metro", "abc")))

    def test_windows_bash_script(self):
        with mock.patch.object(plat, "WINDOWS", True), mock.patch.object(plat, "which", return_value=None):
            with self.assertRaises(self.mobile.ApiError):
                self.mobile.script_argv("/p/dev-env/phone-on.sh")
        with mock.patch.object(plat, "WINDOWS", False):
            self.assertEqual(self.mobile.script_argv("/p/x.sh"), ["/p/x.sh"])

    def test_package_names(self):
        for ok in ("system-images;android-36;google_apis;x86_64", "emulator", "platform-tools", "platforms;android-36"):
            self.assertTrue(self.mobile.PACKAGE.match(ok), ok)
        for bad in ("system-images;android-36;google_apis;x86_64 && rm -rf /", "--licenses", ""):
            self.assertFalse(self.mobile.PACKAGE.match(bad), bad)


EMULATOR_LOG = """INFO         | Android emulator version 37.2.13.0
INFO         | Increasing RAM size to 4096MB
USER_WARNING | Suggested minimum system RAM to run avd 'Medium_Phone_API_37.0' is 16384 MiB (available: 13652 MiB)
INFO         | Boot completed in 21000 ms
"""


class EmulatorMemory(unittest.TestCase):
    def setUp(self):
        self.cache = mock.patch.object(plat, "CACHE", tempfile.mkdtemp())
        self.cache.start()

    def tearDown(self):
        self.cache.stop()

    def test_log(self):
        said = android.parse_emulator_log(EMULATOR_LOG)
        self.assertEqual((said["ram"], said["suggested"], said["available"]), (4096, 16384, 13652))
        self.assertEqual(len(said["notes"]), 2)
        self.assertIn("4096 MB", said["notes"][0])
        self.assertIn("16 GB", said["notes"][1])
        self.assertEqual(android.parse_emulator_log("INFO | nothing")["notes"], [])

    def test_remembered_per_image(self):
        image = "system-images/android-37.0/google_apis_playstore/x86_64/"
        self.assertIsNone(android.forced_ram(image))
        android.remember_ram(image, 4096)
        self.assertEqual(android.forced_ram(image), 4096)
        self.assertEqual(android.forced_ram(image.replace("/", "\\")), 4096)
        self.assertEqual(android.emulator_memory_cap(4096), ("6144M", "7680M"))

    def test_light_images(self):
        def image(api, tag, abi):
            return {"api": api, "tag": tag, "abi": abi, "relative": f"system-images/android-{api}/{tag}/{abi}/"}
        with mock.patch.object(android, "host_abi", return_value="x86_64"):
            self.assertTrue(android.image_notes(image("35", "google_apis", "x86_64"))["light"])
            heavy = android.image_notes(image("37.0", "google_apis_playstore", "x86_64"))
            self.assertFalse(heavy["light"])
            self.assertIn("Play Store: heavier", heavy["notes"])
            android.remember_ram("system-images/android-35/google_apis/x86_64/", 4096)
            self.assertFalse(android.image_notes(image("35", "google_apis", "x86_64"))["light"])
            self.assertIn("very slow", " ".join(android.image_notes(image("34", "google_apis", "arm64-v8a"))["notes"]))
        with mock.patch.object(android, "host_abi", return_value="arm64-v8a"):
            self.assertEqual(android.recommended_package(), "system-images;android-35;google_apis;arm64-v8a")

    def test_memory_check(self):
        from ervin_dev_tools.api import mobile
        avd = {"display": "Phone", "image": "system-images/android-37.0/google_apis_playstore/x86_64/"}
        with mock.patch.object(plat, "memory", return_value={"available": 9000, "total": 13652}):
            self.assertFalse(mobile.memory_check(avd, 2048)["warn"])
        android.remember_ram(avd["image"], 4096)
        with mock.patch.object(plat, "memory", return_value={"available": 6000, "total": 13652}):
            check = mobile.memory_check(avd, 2048)
            self.assertTrue(check["warn"])
            self.assertEqual((check["ram"], check["needed"]), (4096, 5632))
            self.assertIn("5.9 GB of memory is free", check["text"])
            self.assertIn("raised by its Android image", check["text"])
        with mock.patch.object(plat, "memory", return_value={"available": 4000, "total": 8000}):
            self.assertTrue(mobile.memory_check({"display": "X", "image": ""}, 2048)["warn"])
        with mock.patch.object(plat, "memory", return_value=None):
            self.assertFalse(mobile.memory_check(avd, 2048)["warn"])


class BuildsPerSystem(unittest.TestCase):
    """Nothing of this can run on Linux; the commands are checked per system with the system flags faked."""

    def test_gradle(self):
        with mock.patch.multiple(plat, WINDOWS=True, MAC=False, LINUX=False), mock.patch.object(plat, "cpu_count", return_value=16):
            argv = android.gradle_argv(os.path.join("C:", "app", "android"), "expo", "x86_64", light=True)
            self.assertTrue(argv[0].endswith("gradlew.bat"))
            self.assertIn("--max-workers=6", argv)
            self.assertIn("-PreactNativeArchitectures=x86_64", argv)
            self.assertIn("-Dorg.gradle.daemon.idletimeout=600000", argv)
        with mock.patch.multiple(plat, WINDOWS=False, MAC=True, LINUX=False), mock.patch.object(plat, "cpu_count", return_value=8):
            argv = android.gradle_argv("/app/android", "android", "arm64-v8a", light=False)
            self.assertEqual(argv[0], os.path.join("/app/android", "gradlew"))
            self.assertIn("--max-workers=8", argv)
            self.assertFalse(any(a.startswith("-PreactNative") for a in argv))
        self.assertEqual(android.prebuild_argv(["/bin/bunx"]), ["/bin/bunx", "expo", "prebuild", "--platform", "android", "--no-install"])

    def test_java_on_a_mac(self):
        brew = "/opt/homebrew/opt/openjdk@17/libexec/openjdk.jdk/Contents/Home"
        with mock.patch.multiple(plat, WINDOWS=False, MAC=True, LINUX=False), mock.patch.dict(os.environ, {"JAVA_HOME": ""}), \
                mock.patch.object(plat, "studio_jdk", return_value=None), mock.patch.object(android, "EXE", ""), \
                mock.patch.object(os.path, "isfile", side_effect=lambda path: path == os.path.join(brew, "bin", "java")), \
                mock.patch.object(os.path, "exists", return_value=False):
            self.assertEqual(android.java_home(), brew)

    def test_java_on_windows(self):
        folder = tempfile.mkdtemp()
        jdk = os.path.join(folder, "Eclipse Adoptium", "jdk-21.0.5-hotspot")
        os.makedirs(os.path.join(jdk, "bin"))
        with mock.patch.multiple(plat, WINDOWS=True, MAC=False, LINUX=False), mock.patch.object(android, "EXE", ".exe"), \
                mock.patch.dict(os.environ, {"JAVA_HOME": "", "PROGRAMFILES": folder}), mock.patch.object(plat, "studio_jdk", return_value=None):
            open(os.path.join(jdk, "bin", "java.exe"), "w").close()
            self.assertEqual(android.java_home(), jdk)

    def test_ios_run_commands(self):
        self.assertEqual(ios.run_argv("expo", ["/b/bunx"], "U1"), ["/b/bunx", "expo", "run:ios", "--device", "U1"])
        self.assertEqual(ios.run_argv("expo", ["/b/npx"], "U1", metro_running=True)[-1], "--no-bundler")
        self.assertEqual(ios.run_argv("react-native", ["/b/npx"], "U1"), ["/b/npx", "react-native", "run-ios", "--udid", "U1"])
        self.assertEqual(ios.run_argv("react-native", ["/b/npx"], "U1", True)[-1], "--no-packager")
        with mock.patch.object(plat, "which", return_value="/b/flutter"):
            self.assertEqual(ios.run_argv("flutter", [], "U1"), ["/b/flutter", "run", "-d", "U1"])
        with self.assertRaises(ValueError):
            ios.run_argv("android", [], "U1")

    def test_native_xcode(self):
        device = ios.xcodebuild_argv("-workspace", "/a/App.xcworkspace", "App", "U1", "/cache", simulator=False)
        self.assertEqual(device[:8], ["xcodebuild", "-workspace", "/a/App.xcworkspace", "-scheme", "App", "-configuration", "Debug", "-destination"])
        self.assertIn("id=U1", device)
        self.assertIn("-allowProvisioningUpdates", device)
        self.assertEqual(device[-1], "build")
        self.assertNotIn("-allowProvisioningUpdates", ios.xcodebuild_argv("-project", "/a/App.xcodeproj", "App", "S1", "/c", simulator=True))
        steps = ios.install_launch_argv("/c/App.app", "com.x", "U1", simulator=False)
        self.assertEqual(steps[0][:5], ["xcrun", "devicectl", "device", "install", "app"])
        self.assertEqual(steps[1][-1], "com.x")
        self.assertEqual(ios.install_launch_argv("/c/App.app", "com.x", "S1", simulator=True)[1], ["xcrun", "simctl", "launch", "S1", "com.x"])
        folder = tempfile.mkdtemp()
        os.makedirs(os.path.join(folder, "App.xcodeproj"))
        self.assertEqual(ios.container(folder), ("-project", os.path.join(folder, "App.xcodeproj")))
        os.makedirs(os.path.join(folder, "App.xcworkspace"))
        self.assertEqual(ios.container(folder)[0], "-workspace")
        app = os.path.join(folder, "Build", "Products", "Debug-iphoneos", "App.app")
        os.makedirs(app)
        import plistlib
        with open(os.path.join(app, "Info.plist"), "wb") as file:
            plistlib.dump({"CFBundleIdentifier": "com.example.app"}, file)
        self.assertEqual(ios.built_app(folder, simulator=False), app)
        self.assertIsNone(ios.built_app(folder, simulator=True))
        self.assertEqual(ios.bundle_id(app), "com.example.app")

    def test_xctrace_and_devicectl_hints(self):
        text = "== Devices ==\nErvin MacBook (0000-1111-2222-3333-444455556666)\nErvin's iPhone (18.1) (00008110-001A2B3C4D5E6F70)\n== Simulators ==\niPhone 16 (18.2) (A1B2C3D4-0000-1111-2222-333344445555)\n"
        found = ios.parse_xctrace(text)
        self.assertEqual([(d["name"], d["ios"]) for d in found], [("Ervin's iPhone", "18.1")])
        text = '{"result": {"devices": [{"deviceProperties": {"name": "P", "developerModeStatus": "disabled"}, "hardwareProperties": {"udid": "U", "platform": "iOS"}, "connectionProperties": {"pairingState": "paired", "transportType": "localNetwork"}}, {"deviceProperties": {"name": "Watch"}, "hardwareProperties": {"udid": "W", "platform": "watchOS"}, "connectionProperties": {}}]}}'
        found = ios.parse_devicectl(text)
        self.assertEqual(len(found), 1)
        self.assertIn("Developer Mode", found[0]["hint"])

    def test_mac_requirements(self):
        with mock.patch.object(plat, "MAC", True), mock.patch.object(ios, "developer_dir", return_value="/Library/Developer/CommandLineTools"), \
                mock.patch.object(os.path, "isdir", return_value=False), mock.patch.object(plat, "which", return_value=None):
            found = {r["key"]: r for r in ios.requirements("expo")}
            self.assertFalse(found["xcode"]["ok"])
            self.assertIn("xcode-select -s", found["xcode-select"]["hint"])
            self.assertIn("brew install cocoapods", found["cocoapods"]["hint"])
            self.assertIn("free Apple ID", found["team"]["hint"])
        with mock.patch.object(plat, "MAC", False):
            self.assertEqual(ios.requirements("expo"), [])

    def test_ios_build_route(self):
        from ervin_dev_tools.api import mobile
        project = mock.Mock()
        project.id = "p1"
        project.facts = {"mobile": [{"rel": ".", "dir": "/p", "framework": "expo", "name": "App", "android_id": "", "ios_bundle": "com.x",
                                     "android_dir": None, "ios_dir": None}], "node": [{"dir": "/p", "manager": "npm"}]}
        project.section.return_value = {}
        project.jobs.start.return_value = {"key": "mobile:ios-build:U1"}
        request = mock.Mock()
        request.project.return_value = project
        request.need.side_effect = lambda name: {"action": "build", "udid": "U1"}[name]
        request.get.side_effect = lambda name, default=None: {"target": "device"}.get(name, default)
        with mock.patch.object(plat, "MAC", False):
            with self.assertRaises(mobile.ApiError):
                mobile.ios_action(request)
        ok = [{"key": k, "ok": True, "name": k, "hint": None} for k in ("xcode", "xcode-select", "xcodebuild", "team")]
        with mock.patch.object(plat, "MAC", True), mock.patch.object(mobile.ios, "xcode_ready", return_value={"ok": True, "detail": ""}), \
                mock.patch.object(mobile.ios, "requirements", return_value=ok), mock.patch.object(mobile, "metro_running", return_value=True), \
                mock.patch.object(mobile, "light", return_value=True), mock.patch.object(plat, "which", side_effect=lambda n: f"/b/{n}"):
            mobile.ios_action(request)
        args, kwargs = project.jobs.start.call_args
        self.assertEqual(args[1], ["/b/npx", "expo", "run:ios", "--device", "U1", "--no-bundler"])
        self.assertTrue(kwargs["lower_priority"])
        self.assertTrue(kwargs["keep"])
        missing = ok[:3] + [{"key": "team", "ok": False, "name": "Signing team", "hint": "Add your Apple ID"}]
        with mock.patch.object(plat, "MAC", True), mock.patch.object(mobile.ios, "xcode_ready", return_value={"ok": True, "detail": ""}), \
                mock.patch.object(mobile.ios, "requirements", return_value=missing):
            with self.assertRaises(mobile.ApiError):
                mobile.ios_action(request)


if __name__ == "__main__":
    unittest.main()
