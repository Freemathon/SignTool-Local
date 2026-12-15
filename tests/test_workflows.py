"""Offline checks for provisioning retries and watch folder routing."""
import os
import subprocess
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import Mock, patch

from builder import sign
from watch_folder import WatchFolderSigner


class ProvisioningTests(unittest.TestCase):
    def setUp(self):
        self.signer = sign.Signer.__new__(sign.Signer)
        self.signer.opts = SimpleNamespace(account_name="user", account_pass="pass", team_id="TEAM")
        self.signer.is_distribution = False
        self.signer.is_mac_app = False
        self.data = sign.ComponentData("old", "org.test", {}, Path("Info.plist"))
        self.destination = Path("embedded.mobileprovision")
        for name in ("fastlane_register_app", "fastlane_get_prov_profile"):
            stub = patch.object(sign, name)
            self.addCleanup(stub.stop)
            stub.start()

    def test_missing_app_retries_once(self):
        sign.fastlane_get_prov_profile.side_effect = [Exception("App ID does not exist"), None]
        self.signer._provision_component(self.data, self.destination)
        self.assertEqual(sign.fastlane_register_app.call_count, 2)
        self.assertEqual(sign.fastlane_get_prov_profile.call_count, 2)
        sign.fastlane_get_prov_profile.assert_called_with(
            "user", "pass", "TEAM", "org.test", "development", "ios", self.destination
        )

    def test_repeated_failure_stops(self):
        sign.fastlane_get_prov_profile.side_effect = RuntimeError("Could not find App ID")
        with self.assertRaises(RuntimeError):
            self.signer._provision_component(self.data, self.destination)
        self.assertEqual(sign.fastlane_register_app.call_count, 2)

    def test_unrelated_failure_is_not_retried(self):
        sign.fastlane_get_prov_profile.side_effect = PermissionError()
        with self.assertRaises(PermissionError):
            self.signer._provision_component(self.data, self.destination)
        sign.fastlane_register_app.assert_called_once()
        self.assertEqual(sign.process_error(PermissionError()), ({}, " "))

    def test_fastlane_environment_is_private(self):
        with patch.dict(os.environ, {"SECRET_URL": "url", "SECRET_KEY": "key"}, clear=True):
            env = sign.fastlane_env("user", "pass", "TEAM")
            self.assertEqual(env, {"FASTLANE_USER": "user", "FASTLANE_PASSWORD": "pass", "FASTLANE_TEAM_ID": "TEAM"})
            self.assertEqual(os.environ["SECRET_KEY"], "key")


class WatchTests(unittest.TestCase):
    def setUp(self):
        work = tempfile.TemporaryDirectory()
        self.addCleanup(work.cleanup)
        self.root = Path(work.name).resolve()
        self.watcher = WatchFolderSigner(self.root, self.root / "out", "profile", failed_folder=self.root / "failed")
        self.watcher.log = Mock()
        self.ipa = self.root / "test.ipa"
        self.ipa.write_bytes(b"input")

    def test_failed_inputs_are_moved(self):
        for tool, error in [(None, None), ("tool", subprocess.TimeoutExpired("tool", 1)), ("tool", OSError())]:
            with self.subTest(tool=tool, error=error):
                self.watcher.find_sign_tools = Mock(return_value=tool)
                self.watcher.run_signer = Mock(side_effect=error)
                self.assertFalse(self.watcher.sign_ipa(self.ipa))
                self.assertNotIn(self.ipa, self.watcher.processed_files)
                moved = self.root / "failed" / self.ipa.name
                self.assertEqual(moved.read_bytes(), b"input")
                moved.rename(self.ipa)

    def test_failed_input_without_folder_can_retry(self):
        self.watcher.failed_folder = None
        self.watcher.find_sign_tools = Mock(return_value="tool")
        self.watcher.run_signer = Mock(return_value=subprocess.CompletedProcess([], 1, stdout="failed"))
        self.assertFalse(self.watcher.sign_ipa(self.ipa))
        self.assertTrue(self.ipa.exists())
        self.assertNotIn(self.ipa, self.watcher.processed_files)

    def test_executable_priority(self):
        macos = self.root / "SignTools.app" / "Contents" / "MacOS"
        macos.mkdir(parents=True)
        for exe in (macos / "SignTools", macos / "SignTools.bin", self.root / "SignTools"):
            exe.touch(mode=0o700)
            self.assertEqual(self.watcher._find_in(self.root), exe)
