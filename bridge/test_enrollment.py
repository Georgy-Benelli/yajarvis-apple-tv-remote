import hashlib
import hmac
import unittest
from unittest.mock import patch

from cryptography.hazmat.primitives.ciphers.aead import AESGCM
from enrollment import Enrollment, EnrollmentError


def request(code, nonce="12" * 16):
    secret = hashlib.sha256(("atv-enroll-v1:" + code.replace("-", "")).encode()).digest()
    return secret, {"nonce": nonce, "proof": hmac.new(secret, ("request:" + nonce).encode(), hashlib.sha256).hexdigest()}


class EnrollmentTests(unittest.TestCase):
    def test_roundtrip_key_is_encrypted_and_code_is_consumed(self):
        service = Enrollment()
        secret, proof = request(service.issue())
        key = bytes(range(32))
        reply = service.redeem(proof, key)
        self.assertNotIn(key.hex(), str(reply))
        self.assertEqual(AESGCM(secret).decrypt(bytes.fromhex(reply["iv"]), bytes.fromhex(reply["sealed"]),
                                             ("reply:" + proof["nonce"]).encode()), key)
        with self.assertRaises(EnrollmentError):
            service.redeem(proof, key)

    def test_expiry_retry_budget_and_new_code(self):
        now = [0]
        service = Enrollment(lambda: now[0])
        _, valid = request(service.issue())
        now[0] = 600
        with self.assertRaises(EnrollmentError): service.redeem(valid, bytes(32))
        _, valid = request(service.issue())
        for _ in range(5):
            with self.assertRaises(EnrollmentError): service.redeem({"nonce": "12" * 16, "proof": "wrong"}, bytes(32))
        with self.assertRaises(EnrollmentError): service.redeem(valid, bytes(32))
        _, new = request(service.issue())
        self.assertIn("sealed", service.redeem(new, bytes(32)))

    def test_restart_and_reissuing_code_revoke_old_code(self):
        service = Enrollment()
        _, old = request(service.issue())
        service.issue()
        with self.assertRaises(EnrollmentError): service.redeem(old, bytes(32))
        with self.assertRaises(EnrollmentError): Enrollment().redeem(old, bytes(32))

    def test_malformed_requests_do_not_crash(self):
        for malformed in [None, [], {"nonce": []}, {"nonce": "12" * 16, "proof": 42}]:
            service = Enrollment(); service.issue()
            with self.assertRaises(EnrollmentError): service.redeem(malformed, bytes(32))


if __name__ == "__main__": unittest.main()
