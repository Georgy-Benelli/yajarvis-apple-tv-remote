"""Build ARM64/ARMv7 packages with their matching bridge installer and guide."""
import json
import os
from pathlib import Path
import subprocess
import tempfile
import zipfile

root = Path(__file__).resolve().parent
plugin = root / "plugin"
dist = root / "dist"
dist.mkdir(exist_ok=True)
manifest = json.loads((plugin / "plugin.json").read_text())
manifest["setup_guide"] = (root / "RASPBERRY-PI.md").read_text()
subprocess.run(["go", "test", "./..."], cwd=plugin, check=True)
with tempfile.TemporaryDirectory(dir=dist) as work:
    for arch, goarch in (("arm64", "arm64"), ("armv7", "arm")):
        manifest["arch"] = arch
        binary = Path(work) / manifest["main"]
        subprocess.run(["go", "build", "-trimpath", "-ldflags=-s -w", "-o", str(binary), "."],
                       cwd=plugin, check=True, env=dict(os.environ, GOOS="linux", GOARCH=goarch, GOARM="7", CGO_ENABLED="0"))
        archive = Path(work) / ("jarvis-plugin-" + arch + ".zip")
        with zipfile.ZipFile(archive, "w", zipfile.ZIP_DEFLATED) as z:
            z.writestr("plugin.json", json.dumps(manifest, ensure_ascii=False))
            z.write(binary, manifest["main"])
            z.write(root / "RASPBERRY-PI.md", "RASPBERRY-PI.md")
            for name in ("server.py", "enrollment.py", "connect.py", "install.py", "jarvis-apple-tv.service"):
                z.write(root / "bridge" / name, "bridge/" + name)
        archive.replace(dist / archive.name)
