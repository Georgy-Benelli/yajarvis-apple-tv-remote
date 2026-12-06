#!/usr/bin/env python3
"""Request a new enrollment window through the root-only local socket."""
import http.client
import json
import os
import socket
import sys


class LocalConnection(http.client.HTTPConnection):
    def connect(self):
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.sock.settimeout(5)
        self.sock.connect("/var/lib/jarvis-apple-tv/enrollment.sock")


def main():
    if os.geteuid() != 0:
        sys.exit("Запустите: sudo /opt/jarvis-apple-tv/connect.py")
    conn = LocalConnection("localhost", timeout=5)
    try:
        conn.request("POST", "/code", body=b"", headers={"Content-Length": "0"})
        response = conn.getresponse()
        if response.status != 200:
            sys.exit("Не удалось получить код. Проверьте jarvis-apple-tv.service.")
        data = json.loads(response.read(4096))
        print("Raspberry Pi: " + data["host"])
        print("Колонка: " + data["station"])
        print("Одноразовый код: " + data["code"])
        print("В плагине нажмите «Подключить Raspberry Pi» и вставьте код. Он действует 10 минут.")
    except (OSError, ValueError, http.client.HTTPException):
        sys.exit("Нет связи со службой. Проверьте: sudo systemctl status jarvis-apple-tv")
    finally:
        conn.close()


if __name__ == "__main__":
    main()
