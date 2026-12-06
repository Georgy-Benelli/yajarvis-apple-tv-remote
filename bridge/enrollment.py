"""Short-lived local enrollment. The bridge key never travels in plaintext."""
import hashlib
import hmac
import re
import secrets
import time

from cryptography.hazmat.primitives.ciphers.aead import AESGCM


class EnrollmentError(Exception):
    pass


class Enrollment:
    def __init__(self, clock=time.monotonic):
        self.clock = clock
        self.secret = None
        self.deadline = 0
        self.attempts = 0

    def issue(self):
        code = secrets.token_hex(16)
        self.secret = hashlib.sha256(("atv-enroll-v1:" + code).encode()).digest()
        self.deadline = self.clock() + 600
        self.attempts = 0
        return "-".join(code[i:i + 4] for i in range(0, 32, 4))

    def redeem(self, request, key):
        if self.secret is None or self.clock() >= self.deadline or self.attempts >= 5:
            self.secret = None
            raise EnrollmentError("Код истёк или уже использован. Получите новый код на Raspberry Pi.")
        self.attempts += 1
        nonce = request.get("nonce", "") if isinstance(request, dict) else ""
        proof = request.get("proof", "") if isinstance(request, dict) else ""
        if not isinstance(nonce, str) or not re.fullmatch(r"[0-9a-f]{32}", nonce):
            raise EnrollmentError("Неверный код подключения.")
        expected = hmac.new(self.secret, ("request:" + nonce).encode(), hashlib.sha256).hexdigest()
        if not isinstance(proof, str) or not hmac.compare_digest(expected, proof):
            raise EnrollmentError("Неверный код подключения.")
        iv = secrets.token_bytes(12)
        sealed = AESGCM(self.secret).encrypt(iv, key, ("reply:" + nonce).encode())
        self.secret = None  # Consumed even if the client loses the HTTP response.
        return {"iv": iv.hex(), "sealed": sealed.hex()}
