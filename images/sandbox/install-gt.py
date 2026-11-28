# SPDX-License-Identifier: AGPL-3.0-only

"""Install a manifest-pinned official gt (Gitea CLI) binary during the image build."""
import hashlib
import json
import pathlib
import platform
import shutil
import tempfile
import urllib.request

machine = platform.machine()
arch = {"x86_64": "amd64", "aarch64": "arm64"}[machine]
manifest = json.loads(pathlib.Path(f"/tmp/gt-linux-{arch}.json").read_text())
with tempfile.TemporaryDirectory() as directory:
    binary = pathlib.Path(directory) / "gt"
    with urllib.request.urlopen(manifest["url"], timeout=120) as response:
        with binary.open("wb") as output:
            shutil.copyfileobj(response, output)
    with binary.open("rb") as downloaded:
        digest = hashlib.file_digest(downloaded, "sha256").hexdigest()
    if digest != manifest["sha256"]:
        raise RuntimeError("gt release checksum mismatch")
    target = pathlib.Path("/usr/local/bin/gt")
    shutil.copyfile(binary, target)
    target.chmod(0o755)
