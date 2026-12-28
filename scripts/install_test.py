#!/usr/bin/env python3
"""Offline end-to-end test for deploy/install.sh release-source resolution.

Covers both naming schemes:
  - current:  vX.Y.Z tags + bare asset mibee-bell-<arch>
  - legacy:   mibeebell-vX.Y.Z tags + mibee-bell_linux_<arch>.tar.gz
Runs the real download/verify prefix of install.sh against a local HTTP server
with shims for uname/id, and never touches systemd or the host install dir.
"""
import hashlib
import io
import os
import pathlib
import shutil
import subprocess
import sys
import tarfile
import tempfile
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

ROOT = pathlib.Path(__file__).resolve().parent.parent
INSTALL = pathlib.Path(os.environ.get("INSTALL_SH") or (ROOT / "deploy" / "install.sh"))
BINARY = b"#!/bin/sh\necho mibee-bell-test-binary\n"
ARCH = subprocess.check_output(["uname", "-m"], text=True).strip()
if ARCH in ("x86_64", "amd64"):
    ARCH = "amd64"
elif ARCH in ("aarch64", "arm64"):
    ARCH = "arm64"
else:
    ARCH = "armv6"
ASSET = f"mibee-bell-{ARCH}"
LEGACY_ASSET = f"mibee-bell_linux_{ARCH}.tar.gz"


def sha(data):
    return hashlib.sha256(data).hexdigest()


def make_targz():
    buf = io.BytesIO()
    with tarfile.open(fileobj=buf, mode="w:gz") as tf:
        info = tarfile.TarInfo("mibee-bell")
        info.size = len(BINARY)
        info.mode = 0o755
        tf.addfile(info, io.BytesIO(BINARY))
    return buf.getvalue()


class Handler(BaseHTTPRequestHandler):
    root = None

    def log_message(self, *args):
        pass

    def do_GET(self):
        p = (self.root / self.path.lstrip("/")).resolve()
        try:
            p.relative_to(self.root.resolve())
            data = p.read_bytes()
        except (ValueError, OSError):
            self.send_error(404)
            return
        self.send_response(200)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)


def setup_fixtures(root, *, api_tag, atom_tag, assets, bad_checksum=False, missing_checksum=False):
    root.mkdir(parents=True, exist_ok=True)
    for tag, files in assets.items():
        d = root / tag
        d.mkdir(parents=True, exist_ok=True)
        for name, data in files.items():
            (d / name).write_bytes(data)
        lines = []
        for name, data in files.items():
            if missing_checksum and name in (ASSET, LEGACY_ASSET):
                continue
            digest = "0" * 64 if bad_checksum else sha(data)
            lines.append(f"{digest}  {name}")
        (d / "checksums.txt").write_text("\n".join(lines) + "\n", encoding="utf-8")
    if api_tag is not None:
        (root / "releases.json").write_text(
            f'[{{"tag_name": "{api_tag}"}}]', encoding="utf-8"
        )
    if atom_tag is not None:
        (root / "releases.atom").write_text(
            f'<feed><entry><link href="https://example.test/releases/tag/{atom_tag}"/></entry></feed>',
            encoding="utf-8",
        )


def run_case(name, *, api_tag=None, atom_tag=None, assets, args=(), bad_checksum=False, missing_checksum=False, expect_ok=True):
    with tempfile.TemporaryDirectory() as td:
        td = pathlib.Path(td)
        fixtures = td / "www"
        setup_fixtures(
            fixtures, api_tag=api_tag, atom_tag=atom_tag, assets=assets,
            bad_checksum=bad_checksum, missing_checksum=missing_checksum,
        )
        Handler.root = fixtures
        srv = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        t = threading.Thread(target=srv.serve_forever, daemon=True)
        t.start()
        try:
            base = f"http://127.0.0.1:{srv.server_address[1]}"
            prefix = td / "install_prefix.sh"
            src = INSTALL.read_text(encoding="utf-8")
            cut = src.index("stop_service\n", src.index("tmp="))
            prefix.write_text(
                src[:cut] + 'mkdir -p "$BELL_DIR" && cp "$tmp/mibee-bell" "$BELL_DIR/mibee-bell"\n',
                encoding="utf-8",
            )
            env = os.environ.copy()
            sh = "sh"
            env["BELL_RELEASES_API"] = base + "/releases.json"
            env["BELL_RELEASES_FEED"] = base + "/releases.atom"
            env["BELL_DOWNLOAD_BASE"] = base
            out = td / "out"
            env["BELL_DIR"] = str(out)
            r = subprocess.run(
                [sh, str(prefix), *args], env=env, capture_output=True, text=True
            )
            ok = (r.returncode == 0) == expect_ok
            installed = out / "mibee-bell"
            if expect_ok:
                ok = ok and installed.exists() and installed.read_bytes() == BINARY
            else:
                ok = ok and not installed.exists()
            print(f"{'PASS' if ok else 'FAIL'}  {name}  rc={r.returncode}")
            if not ok:
                print("  stdout:", r.stdout[-500:])
                print("  stderr:", r.stderr[-500:])
            return ok
        finally:
            srv.shutdown()
            srv.server_close()


def main():
    current = {"v0.2.1": {ASSET: BINARY}}
    legacy = {"mibeebell-v0.2.1": {LEGACY_ASSET: make_targz()}}
    cases = [
        run_case("current tag + bare binary (auto)", api_tag="v0.2.1", assets=current),
        run_case("legacy tag + tar.gz (auto)", api_tag="mibeebell-v0.2.1", assets=legacy),
        run_case("atom fallback (auto)", atom_tag="v0.2.1", assets=current),
        run_case("explicit --version with current naming", args=("--version", "0.2.1"), assets=current),
        run_case("explicit --version with legacy naming", args=("--version", "0.2.1"), assets=legacy),
        run_case("checksum mismatch rejected", api_tag="v0.2.1", assets=current, bad_checksum=True, expect_ok=False),
        run_case("missing checksum line rejected", api_tag="v0.2.1", assets=current, missing_checksum=True, expect_ok=False),
    ]
    return 0 if all(cases) else 1


if __name__ == "__main__":
    sys.exit(main())
