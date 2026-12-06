import asyncio
import hashlib
import hmac
import importlib.util
import json
import os
from pathlib import Path
import struct
import sys
import tempfile
import time
import unittest
from unittest.mock import MagicMock, patch
from types import SimpleNamespace

from aiohttp import web
from test_enrollment import request as proof_request


class ServerTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.state = Path(self.temp.name)
        self.pair = {"name": "Test TV", "id": "fixture", "credentials": "fixture-only"}
        (self.state / "pair.json").write_text(json.dumps(self.pair))
        names = ["pyatv", "pyatv.const", "pyatv.exceptions", "pyatv.support"]
        modules = {n: MagicMock() for n in names}
        modules["pyatv.const"].__version__ = "0.10.3"
        modules["pyatv.exceptions"].BlockedStateError = type("BlockedStateError", (Exception,), {})
        with patch.dict(sys.modules, modules), patch.dict(os.environ,
                STATE_DIRECTORY=str(self.state), ATV_KEY_HEX="01" * 32,
                ATV_STATION_IP="192.168.10.3", ATV_BIND="192.168.10.2"):
            spec = importlib.util.spec_from_file_location("bridge_fixture", Path(__file__).with_name("server.py"))
            self.module = importlib.util.module_from_spec(spec)
            spec.loader.exec_module(self.module)

    def test_allowed_ip_enrollment_and_legacy_requests(self):
        async def test():
            mod = self.module
            bridge = mod.Bridge()
            _, proof = proof_request(bridge.enrollment.issue())
            async def body(): return proof
            wrong = SimpleNamespace(remote="192.168.10.4", json=body)
            with self.assertRaises(web.HTTPForbidden): await bridge.enroll(wrong)
            response = await bridge.enroll(SimpleNamespace(remote=mod.REMOTE, json=body))
            self.assertEqual(response.status, 200)
            self.assertEqual((await bridge.enroll(SimpleNamespace(remote=mod.REMOTE, json=body))).status, 403)
            # Enrollment preserves both the old signing key and persisted TV pairing.
            self.assertEqual(json.loads((self.state / "pair.json").read_text()), self.pair)
            raw = b'{"op":"status"}'
            nonce, stamp = "12" * 16, str(int(time.time()))
            signature = hmac.new(mod.KEY, (nonce + "." + stamp + ".").encode() + raw, hashlib.sha256).hexdigest()
            async def read(): return raw
            req = SimpleNamespace(remote=mod.REMOTE, read=read,
                    headers={"X-ATV-Nonce": nonce, "X-ATV-Time": stamp, "X-ATV-Sign": signature})
            response = await bridge.handle(req)
            self.assertEqual(json.loads(response.body)["paired"], "Test TV")
            with self.assertRaises(web.HTTPForbidden): await bridge.handle(req)
        asyncio.run(test())

    def test_only_local_root_can_issue_code(self):
        async def test():
            bridge = self.module.Bridge()
            sock = MagicMock()
            req = SimpleNamespace(transport=SimpleNamespace(get_extra_info=lambda key: sock))
            with patch.object(self.module.socket, "SO_PEERCRED", 17, create=True), patch.dict(os.environ, ATV_BIND="192.168.10.2"):
                sock.getsockopt.return_value = struct.pack("3i", 123, 1000, 1000)
                with self.assertRaises(web.HTTPForbidden): await bridge.issue_code(req)
                sock.getsockopt.return_value = struct.pack("3i", 123, 0, 0)
                response = await bridge.issue_code(req)
                self.assertEqual(response.status, 200)
                self.assertEqual(len(json.loads(response.body)["code"].replace("-", "")), 32)
        asyncio.run(test())


if __name__ == "__main__": unittest.main()
