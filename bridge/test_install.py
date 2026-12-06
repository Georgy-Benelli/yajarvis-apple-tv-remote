import contextlib
import importlib.util
import io
import os
from pathlib import Path
from types import SimpleNamespace
import tempfile
import unittest
from unittest.mock import patch


class InstallerTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        root = Path(self.temp.name)
        spec = importlib.util.spec_from_file_location("installer_fixture", Path(__file__).with_name("install.py"))
        self.mod = importlib.util.module_from_spec(spec); spec.loader.exec_module(self.mod)
        self.mod.DEST = root / "program"
        self.mod.ENV = root / "etc/env"
        self.mod.UNIT = root / "systemd/bridge.service"
        self.mod.PYTHON_UNIT = root / "systemd/bridge.service.d/python.conf"

    def invoke(self, fail=False):
        def commands(*args, **kwargs):
            if fail and args[:2] == ("systemctl", "restart"):
                raise RuntimeError("fixture service failure")
            return SimpleNamespace(returncode=0)
        with patch.object(self.mod.os, "geteuid", return_value=0), patch.object(self.mod.os, "umask"), \
             patch.object(self.mod, "compatible", return_value=True), patch.object(self.mod, "run", side_effect=commands), \
             patch.object(self.mod.subprocess, "run", return_value=SimpleNamespace(returncode=0, stdout="code issued\n")), \
             patch.object(self.mod.sys, "argv", ["install.py", "--station-ip", "192.168.10.3", "--bind", "192.168.10.2"]), \
             contextlib.redirect_stdout(io.StringIO()):
            self.mod.main()

    def test_fresh_install_permissions_and_update_keep_key(self):
        self.invoke()
        env = self.mod.ENV.read_bytes()
        self.assertEqual(self.mod.ENV.stat().st_mode & 0o777, 0o600)
        self.assertEqual((self.mod.DEST / "server.py").stat().st_mode & 0o777, 0o644)
        self.assertEqual((self.mod.DEST / "connect.py").stat().st_mode & 0o777, 0o755)
        self.invoke()
        self.assertEqual(self.mod.ENV.read_bytes(), env)

    def test_failed_upgrade_restores_previous_program_and_key(self):
        self.invoke()
        program = self.mod.DEST / "server.py"
        program.write_text("previous program")
        env = self.mod.ENV.read_bytes()
        with self.assertRaises(SystemExit): self.invoke(fail=True)
        self.assertEqual(program.read_text(), "previous program")
        self.assertEqual(self.mod.ENV.read_bytes(), env)

    def test_invalid_key_or_address_does_not_change_files(self):
        self.mod.ENV.parent.mkdir(parents=True)
        self.mod.ENV.write_text("ATV_KEY_HEX=invalid\n")
        with self.assertRaises(SystemExit), contextlib.redirect_stderr(io.StringIO()): self.invoke()
        self.assertFalse(self.mod.DEST.exists())
        for value in ["0.0.0.0", "127.0.0.1", "8.8.8.8", "::1", "host.local"]:
            with self.assertRaises(ValueError): self.mod.private_ip(value)


if __name__ == "__main__": unittest.main()
