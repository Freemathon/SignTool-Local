"""Offline macOS integration tests. Run after scripts/build-web.sh."""
import json
import os
import plistlib
import pty
import re
import select
import shutil
import socket
import subprocess
import sys
import tempfile
import termios
import time
import unittest
import urllib.error
import urllib.parse
import urllib.request
import zipfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
CODE = b"012345"


class SigningTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        build = tempfile.TemporaryDirectory()
        cls.addClassCleanup(build.cleanup)
        cls.binary = Path(build.name) / "SignTools"
        subprocess.run(["go", "build", "-race", "-o", cls.binary, "."], cwd=ROOT, check=True)

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.work = Path(tmp.name)
        self.tools = self.work / "bin"
        self.tools.mkdir()
        self.env = dict(
            PATH=f"{self.tools}:{Path(sys.executable).parent}:/usr/bin:/bin",
            HOME=str(self.work), GORACE="atexit_sleep_ms=0", LANG="en_US.UTF-8",
            SECRET_KEY="must-not-inherit", SECRET_URL="must-not-inherit",
        )
        builder = self.work / "builder"
        (builder / "node-utils/node_modules/easydl").mkdir(parents=True)
        (builder / "node-utils/package.json").write_text("{}")
        shutil.copy(ROOT / "builder/sign.py", builder)
        shutil.copy(ROOT / "watch_folder.py", self.work)
        self.tool("security", """
case "$1" in
  find-identity) echo '1) 000 "Apple Development: Test (TEST)"';;
  find-certificate) cat "$HOME/public.pem";;
  cms) cat "$4";;
  list-keychains) echo ' "/tmp/mock keychain.keychain-db"';;
  delete-keychain) touch "$HOME/cleaned";;
esac
""")
        self.tool("codesign", """
case " $* " in
  *" -d "*) exit 1;;
  *" --keychain "*) exit "${SIGN_FAIL:-0}";;
  *) exit 2;;
esac
""")
        self.tool("fastlane", """
case "$1" in
  --version) echo fastlane-test;;
  spaceauth)
    test "$*" = "spaceauth --copy_to_clipboard false"
    test "$FASTLANE_ALLOW_PIPED_INPUT" = true
    test -z "${SECRET_URL:-}${SECRET_KEY:-}"
    echo sensitive-session-marker
    echo sensitive-session-marker >&2
    case "${MODE:-}" in
      cached) exit 0;;
      hang) echo $$ > "$HOME/pid"; trap '' TERM; exec sleep 30;;
    esac
    read -r code
    test "$code" = 012345;;
  sigh)
    while [ "$1" != "--output_path" ]; do shift; done
    echo mock > "$2/prov.mobileprovision";;
  produce) exit 0;;
  *) exit 2;;
esac
""")
        for name in ["curl", "npm", "pbcopy"]:
            self.tool(name, 'touch "$HOME/unexpected"; exit 2')
        shutil.copy(ROOT / "src/assets/certs/root.crt", self.work / "public.pem")
        for name in ("acct", "prov"):
            p = self.work / "data/profiles" / name
            p.mkdir(parents=True)
            shutil.copy(ROOT / "cert-test.p12", p / "cert.p12")
            (p / "cert_pass.txt").write_text("1234")
            (p / "name.txt").write_text(name)
            if name == "acct":
                (p / "account_name.txt").write_text("fake@example.invalid")
                (p / "account_pass.txt").write_text("not-a-password")
            else:
                (p / "prov.mobileprovision").write_bytes(
                    plistlib.dumps({"Entitlements": {"application-identifier": "TEST.*"}})
                )
        self.ipa = self.work / "Sample App.ipa"
        with zipfile.ZipFile(self.ipa, "w") as z:
            for folder, bundle in [("", "org.test"), ("PlugIns/A.appex/", "org.test.a")]:
                z.writestr("Payload/App.app/" + folder + "Info.plist", plistlib.dumps({
                    "CFBundleIdentifier": bundle, "CFBundleExecutable": "App", "CFBundleShortVersionString": "2.0",
                }))
            z.writestr("Payload/App.app/Frameworks/X.framework/X", "mock")

    def tool(self, name, script):
        path = self.tools / name
        path.write_text("#!/bin/sh\nset -eu\n" + script + "\n")
        path.chmod(0o755)

    def check_log(self, output):
        for marker in (b"sensitive-session-marker", CODE, b"DATA RACE", b"not-a-password"):
            self.assertNotIn(marker, output)
        self.assertFalse((self.work / "unexpected").exists())

    def run_cli(self, profile="acct", code=CODE, success=True, **env):
        result = subprocess.run(
            [self.binary, "-headless", "-ipa", self.ipa, "-profile", profile, "-output", "out.ipa",
             "-args", "-a -d -s", "-bundle-id", "org.demo"],
            input=code + b"\n" if code else b"", cwd=self.work, env={**self.env, **env},
            stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=15,
        )
        self.check_log(result.stdout)
        self.assertEqual(result.returncode == 0, success, result.stdout)
        self.assertTrue((self.work / "cleaned").is_file())
        self.assertEqual((self.work / "out.ipa").exists(), success)
        if success:
            with zipfile.ZipFile(self.work / "out.ipa") as z:
                info = plistlib.loads(z.read("Payload/App.app/Info.plist"))
                self.assertEqual(info["CFBundleIdentifier"], "org.demo")
                self.assertTrue(info["UIFileSharingEnabled"])
                self.assertEqual(info["UIDeviceFamily"], [1, 2, 3, 4])
                ext = plistlib.loads(z.read("Payload/App.app/PlugIns/A.appex/Info.plist"))
                self.assertEqual(ext["CFBundleIdentifier"], "org.demo.a")
                self.assertIn("Payload/App.app/embedded.mobileprovision", z.namelist())

    def test_custom_profile(self):
        self.run_cli("prov", code=None)

    def test_cached_login(self):
        self.run_cli(code=None, MODE="cached")

    def test_cli_code(self):
        self.run_cli()

    def test_diagnostic(self):
        shutil.copy(ROOT / "debug_2fa.sh", self.work)
        (self.work / "data/profiles/acct").rename(self.work / "data/profiles/developer_account")
        proc = subprocess.run(
            ["bash", "debug_2fa.sh"], cwd=self.work, env=self.env,
            input=b"y\n" + CODE + b"\n", capture_output=True, timeout=8,
        )
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.check_log(proc.stdout + proc.stderr)

    def test_wrong_code(self):
        self.run_cli(code=b"654321", success=False)

    def test_missing_input(self):
        self.run_cli(code=None, success=False)

    def test_codesign_failure(self):
        self.run_cli("prov", success=False, SIGN_FAIL="1")

    def test_watch_folder(self):
        result = subprocess.run(
            [sys.executable, "-c", """
from watch_folder import WatchFolderSigner
import sys
WatchFolderSigner(".", "out", "acct", processed_folder="done", sign_tools_path=sys.argv[1]).scan_and_process()
""", self.binary], cwd=self.work, env=self.env, input=CODE + b"\n", capture_output=True, timeout=15, check=True,
        )
        self.check_log(result.stdout + result.stderr)
        self.assertIn(b"2FA", result.stderr)
        self.assertTrue((self.work / "out/Sample App_signed.ipa").exists())
        self.assertTrue((self.work / "done" / self.ipa.name).exists())

    def test_terminal_input_and_restore(self):
        master, slave = pty.openpty()
        self.addCleanup(os.close, master)
        self.addCleanup(os.close, slave)
        before = termios.tcgetattr(slave)
        with subprocess.Popen(
            [self.binary, "-headless", "-ipa", self.ipa, "-profile", "acct", "-output", "out.ipa"],
            cwd=self.work, env=self.env, stdin=slave, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
        ) as proc:
            try:
                self.wait_for(lambda: not termios.tcgetattr(slave)[3] & termios.ECHO)
                os.write(master, CODE + b"\n")
                stdout, stderr = proc.communicate(timeout=8)
                self.check_log(stdout + stderr)
                self.assertEqual(proc.returncode, 0, stderr)
                self.assertEqual(termios.tcgetattr(slave), before)
                self.assertFalse(select.select([master], [], [], 0)[0])
            finally:
                if proc.poll() is None:
                    proc.terminate()

    def test_cancel_during_auth(self):
        with subprocess.Popen(
            [self.binary, "-headless", "-ipa", self.ipa, "-profile", "acct", "-output", "out.ipa"],
            cwd=self.work, env=dict(self.env, MODE="hang"), stdin=subprocess.PIPE,
            stdout=subprocess.PIPE, stderr=subprocess.PIPE,
        ) as proc:
            try:
                self.wait_for((self.work / "pid").exists)
            finally:
                proc.terminate()
            stdout, stderr = proc.communicate(timeout=8)
            self.check_log(stdout + stderr)
            self.assertNotEqual(proc.returncode, 0)
            self.assertTrue((self.work / "cleaned").exists())
            self.assertFalse((self.work / "out.ipa").exists())
            with self.assertRaises(ProcessLookupError):
                os.kill(int((self.work / "pid").read_text()), 0)

    def test_timeout_after_input(self):
        result = subprocess.run(
            [sys.executable, "-c", """
from builder.sign import fastlane_auth
try:
    fastlane_auth("test", "unused", "TEST", timeout=0.5)
except TimeoutError:
    pass
else:
    raise AssertionError("expected timeout")
"""], cwd=self.work, env=dict(self.env, MODE="hang", SIGNTOOLS_INPUT="cli"),
            input=CODE + b"\n", capture_output=True, timeout=5, check=True,
        )
        self.check_log(result.stdout + result.stderr)
        with self.assertRaises(ProcessLookupError):
            os.kill(int((self.work / "pid").read_text()), 0)

    def test_signed_job_logs(self):
        self.tool("emit", """for i in {1..80}; do echo synthetic; echo test-stderr >&2; done
exit 1""")
        shutil.copy(self.tools / "emit", self.work / "builder/sign.py")
        result = subprocess.run(
            [self.binary, "-headless", "-ipa", self.ipa, "-profile", "prov", "-output", "out.ipa"],
            cwd=self.work, env=self.env, capture_output=True, timeout=8,
        )
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(result.stdout.count(b"synthetic"), 80)
        self.assertEqual(result.stderr.count(b"test-stderr"), 80)
        self.check_log(result.stdout + result.stderr)

    def wait_for(self, check):
        deadline = time.monotonic() + 8
        while time.monotonic() < deadline:
            result = check()
            if result:
                return result
            time.sleep(0.05)
        self.fail("Timed out waiting for signing job or server")

    def request(self, path, fields=None, expected=200):
        data = urllib.parse.urlencode(fields).encode() if fields is not None else None
        try:
            response = urllib.request.urlopen(self.url + path, data, timeout=3)
        except urllib.error.HTTPError as error:
            response = error
        with response:
            self.assertEqual(response.status, expected)
            return response.read()

    def test_web_port_collision_and_queue(self):
        sock = socket.socket()
        self.addCleanup(sock.close)
        sock.bind(("127.0.0.1", 0))
        sock.listen()
        port = sock.getsockname()[1]
        config = self.work / "signer-cfg.yml"
        config.write_text(f"server_url: http://127.0.0.1:{port}\nbuilder_key: fake-key\n")
        original = config.read_bytes()
        apps = self.work / "data/apps"
        seed = apps / "seed"
        seed.mkdir(parents=True)
        shutil.copy(self.ipa, seed / "unsigned")
        for key, value in dict(name="in.ipa", builder_id="Integrated", profile_id="acct",
                               sign_args="", user_bundle_id="").items():
            (seed / key).write_text(value)
        log = self.work / "server.log"
        with log.open("wb") as out:
            proc = subprocess.Popen(
                [self.binary, "-log-json", "-host", "127.0.0.1", "-port", str(port)],
                cwd=self.work, env=self.env, stdout=out, stderr=out,
            )
        try:
            addr = self.wait_for(lambda: re.search(r'"address":"(127.0.0.1:[0-9]+)"', log.read_text()))
            self.url = "http://" + addr[1]
            self.assertNotEqual(self.url, f"http://127.0.0.1:{port}")
            jobs = []
            for _ in range(2):
                self.request("/apps", dict(file_id="seed", profile_id="acct", builder_id="Integrated"))
                jobs.append(next(p for p in apps.iterdir() if p != seed and p not in jobs))
            first, second = [f"/apps/{job.name}/2fa" for job in jobs]
            status = "/apps/" + jobs[0].name + "/status"
            self.wait_for(lambda: json.loads(self.request(status))["active_jobs"] == 1)
            self.assertEqual(json.loads(self.request(status))["pending_jobs"], 1)
            self.assertNotIn(second.encode(), self.request("/"))
            self.request(second, dict(formToken=CODE), 409)
            self.request(first, dict(formToken="abcdef"), 400)
            self.request(first, dict(formToken=CODE, job_id="stale"), 409)
            for job, path in zip(jobs, (first, second)):
                self.wait_for(lambda: path.encode() in self.request("/"))
                form = self.request(path)
                job_id = re.search(rb'name="job_id" value="([^"]+)"', form)[1]
                self.request(path, dict(formToken=CODE, job_id=job_id))
                self.request(path, dict(formToken=CODE, job_id=job_id), 409)
                self.wait_for(lambda: (job / "signed").exists())
            self.wait_for(lambda: json.loads(self.request(status))["active_jobs"] == 0)
            self.assertFalse(select.select([sock], [], [], 0)[0])
            self.assertEqual(config.read_bytes(), original)
        finally:
            proc.terminate()
            proc.wait(timeout=5)
        self.check_log(log.read_bytes())


if __name__ == "__main__":
    unittest.main()
