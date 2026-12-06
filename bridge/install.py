#!/usr/bin/env python3
"""Install/update only the Apple TV bridge; keep pairing and other Pi services."""
import argparse
import ipaddress
import os
from pathlib import Path
import secrets
import socket
import subprocess
import sys
import time

HERE = Path(__file__).resolve().parent
DEST = Path("/opt/jarvis-apple-tv")
ENV = Path("/etc/jarvis-apple-tv/env")
UNIT = Path("/etc/systemd/system/jarvis-apple-tv.service")
PYTHON_UNIT = Path("/etc/systemd/system/jarvis-apple-tv.service.d/python.conf")
CHECK = "import pyatv.const; from aiohttp import web; from cryptography.hazmat.primitives.ciphers.aead import AESGCM; assert pyatv.const.__version__ == '0.10.3'"


def private_ip(value):
    ip = ipaddress.IPv4Address(value)
    if not ip.is_private or ip.is_loopback or ip.is_unspecified or ip.is_link_local:
        raise ValueError("Нужен локальный IPv4 домашней сети")
    return str(ip)


def read_env(path):
    result = {}
    if path.exists():
        for line in path.read_text().splitlines():
            if line and not line.startswith("#"):
                key, sep, value = line.partition("=")
                if sep:
                    result[key] = value
    return result


def run(*args, **kwargs):
    return subprocess.run(args, check=True, **kwargs)


def compatible(python):
    return Path(python).exists() and subprocess.run(
        [str(python), "-s", "-c", CHECK], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL).returncode == 0


def write_atomic(path, data, mode):
    path.parent.mkdir(parents=True, exist_ok=True)
    tmp = path.with_name(path.name + ".new-" + secrets.token_hex(4))
    try:
        fd = os.open(tmp, os.O_CREAT | os.O_EXCL | os.O_WRONLY, mode)
        with os.fdopen(fd, "wb") as stream:
            stream.write(data)
            stream.flush()
            os.fsync(stream.fileno())
        os.replace(tmp, path)
    finally:
        try:
            tmp.unlink()
        except FileNotFoundError:
            pass


def main():
    parser = argparse.ArgumentParser(description="Установка моста Apple TV и выдача кода подключения")
    parser.add_argument("--station-ip", help="IP колонки (при обновлении можно не указывать)")
    parser.add_argument("--bind", help="IP Raspberry Pi; обычно определяется автоматически")
    args = parser.parse_args()
    if os.geteuid() != 0:
        parser.error("Запустите установщик через sudo")
    os.umask(0o022)  # Program/venv files must be readable by the systemd user.
    old_env = read_env(ENV)
    try:
        station = private_ip(args.station_ip or old_env.get("ATV_STATION_IP", ""))
        bind = args.bind or old_env.get("ATV_BIND")
        if not bind:
            with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as probe:
                probe.connect((station, 19844))
                bind = probe.getsockname()[0]
        bind = private_ip(bind)
        key = old_env.get("ATV_KEY_HEX", secrets.token_hex(32))
        if len(key) != 64 or len(bytes.fromhex(key)) != 32:
            raise ValueError("Существующий ключ повреждён; установка остановлена без замены ключа")
    except ValueError as err:
        parser.error(str(err) + ". Укажите --station-ip IP_КОЛОНКИ и при необходимости --bind IP_PI")
    for name in ("server.py", "enrollment.py", "connect.py", "jarvis-apple-tv.service"):
        if not (HERE / name).is_file():
            parser.error("Распакуйте всю папку bridge из ZIP плагина")
    python = DEST / "venv/bin/python"
    if not compatible(python):
        if compatible("/usr/bin/python3"):
            python = Path("/usr/bin/python3")
        else:
            print("Готовлю отдельное Python-окружение службы Apple TV.", flush=True)
            run("apt-get", "update")
            run("apt-get", "install", "-y", "python3-venv", "python3-cryptography")
            DEST.mkdir(mode=0o755, parents=True, exist_ok=True)
            run("/usr/bin/python3", "-m", "venv", "--system-site-packages", str(DEST / "venv"))
            run(str(python), "-m", "pip", "install", "pyatv==0.10.3", "aiohttp<4", "cryptography>=3.3.2")
            run(str(python), "-s", "-c", CHECK)
    DEST.mkdir(mode=0o755, parents=True, exist_ok=True)
    files = {DEST / n: ((HERE / n).read_bytes(), 0o755 if n == "connect.py" else 0o644)
             for n in ("server.py", "enrollment.py", "connect.py")}
    files[UNIT] = ((HERE / "jarvis-apple-tv.service").read_bytes(), 0o644)
    files[PYTHON_UNIT] = (("[Service]\nExecStart=\nExecStart=" + str(python) +
                           " -s /opt/jarvis-apple-tv/server.py\n").encode(), 0o644)
    old_env.update(ATV_BIND=bind, ATV_STATION_IP=station, ATV_KEY_HEX=key)
    files[ENV] = ("".join(k + "=" + v + "\n" for k, v in old_env.items()).encode(), 0o600)
    ENV.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    before = {p: (p.read_bytes(), p.stat().st_mode & 0o777) if p.exists() else None for p in files}
    was_active = subprocess.run(["systemctl", "is-active", "--quiet", "jarvis-apple-tv.service"]).returncode == 0
    backup = DEST / "backups" / (time.strftime("%Y%m%d-%H%M%S") + "-" + secrets.token_hex(3))
    backup.mkdir(mode=0o700, parents=True)
    for index, (path, previous) in enumerate(before.items()):
        if previous:
            write_atomic(backup / (str(index) + "-" + path.name), previous[0], 0o600)
    try:
        for path, (data, mode) in files.items():
            write_atomic(path, data, mode)
        run("systemctl", "daemon-reload")
        run("systemctl", "restart", "jarvis-apple-tv.service")
        for _ in range(10):
            result = subprocess.run(["/usr/bin/python3", str(DEST / "connect.py")], capture_output=True, text=True)
            if result.returncode == 0:
                run("systemctl", "enable", "jarvis-apple-tv.service")
                print("Служба Apple TV установлена. Сопряжение приставки сохранено.")
                print(result.stdout, end="")
                return
            time.sleep(1)
        raise RuntimeError("Служба не запустилась")
    except Exception:
        for path, previous in before.items():
            if previous:
                write_atomic(path, *previous)
            else:
                try:
                    path.unlink()
                except FileNotFoundError:
                    pass
        run("systemctl", "daemon-reload")
        subprocess.run(["systemctl", "restart" if was_active else "stop", "jarvis-apple-tv.service"], check=False)
        sys.exit("Установка не завершена. Предыдущие файлы восстановлены. Проверьте journalctl -u jarvis-apple-tv.")


if __name__ == "__main__":
    main()
