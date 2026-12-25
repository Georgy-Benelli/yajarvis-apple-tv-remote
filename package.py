"""Build ARM64/ARMv7 packages with their matching bridge installer and guide."""
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import zipfile

root = Path(__file__).resolve().parent
plugin = root / "plugin"
dist = root / "dist"

# Без аргументов — Linux ARM64 и ARMv7; `android-arm64` — отдельно, для Станций на Android (нужен ANDROID_NDK_HOME).
GOTARGETS = {"arm64": ("linux", "arm64"), "armv7": ("linux", "arm"), "android-arm64": ("android", "arm64")}
targets = sys.argv[1:] or ["arm64", "armv7"]


def go_env(arch):
    goos, goarch = GOTARGETS[arch]
    env = dict(os.environ, GOOS=goos, GOARCH=goarch, GOARM="7", CGO_ENABLED="0")
    if goos == "android":
        # С cgo имена в локальной сети разрешает Android: чистый Go ищет /etc/resolv.conf, которого там нет.
        ndk = Path(os.environ["ANDROID_NDK_HOME"])
        env.update(CGO_ENABLED="1", CC=str(next(ndk.glob("toolchains/llvm/prebuilt/*/bin/aarch64-linux-android23-clang"))))
    return env
dist.mkdir(exist_ok=True)
manifest = json.loads((plugin / "plugin.json").read_text())
manifest["setup_guide"] = (root / "RASPBERRY-PI.md").read_text()
subprocess.run(["go", "test", "./..."], cwd=plugin, check=True)
with tempfile.TemporaryDirectory(dir=dist) as work:
    for arch in targets:
        manifest["arch"] = arch
        binary = Path(work) / manifest["main"]
        subprocess.run(["go", "build", "-trimpath", "-ldflags=-s -w", "-o", str(binary), "."],
                       cwd=plugin, check=True, env=go_env(arch))
        archive = Path(work) / ("jarvis-plugin-" + arch + ".zip")
        with zipfile.ZipFile(archive, "w", zipfile.ZIP_DEFLATED) as z:
            z.writestr("plugin.json", json.dumps(manifest, ensure_ascii=False))
            z.write(binary, manifest["main"])
            z.write(root / "RASPBERRY-PI.md", "RASPBERRY-PI.md")
            for name in ("server.py", "enrollment.py", "connect.py", "install.py", "jarvis-apple-tv.service"):
                z.write(root / "bridge" / name, "bridge/" + name)
        archive.replace(dist / archive.name)
