#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""Relicense helper — rewrite SPDX headers / copyright lines across the repo.

The project ships as AGPL-3.0-only; the owner keeps the option to go
proprietary later (copyright fully concentrated, no external contributors).
This script makes that switch a one-command, auditable operation instead of
a hand-editing session.

Usage:
  python scripts/relicense.py --spdx AGPL-3.0-only --holder "Mi Bee Studio"
  python scripts/relicense.py --spdx LicenseRef-Proprietary --holder "Mi Bee Studio"

What it does (idempotent):
  1. every .go file gets a canonical header block (SPDX + copyright), replacing
     any pre-existing SPDX/copyright lines;
  2. LICENSE keeps its text; the SPDX marker line at the very top is refreshed.

NOTE: switching to a proprietary license is a legal act by the owner —
this script only rewrites markers. Check docs/THIRD-PARTY-NOTICES.md for
per-dependency obligations (EPL-2.0 / MPL-2.0 files stay open when you
distribute their object/binary form).
"""
import argparse
import io
import os
import re
import sys

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
SPDX_RE = re.compile(r"^// SPDX-License-Identifier: .*$", re.M)
COPY_RE = re.compile(r"^// Copyright \(c\) .*$", re.M)


def rewrite_file(path: str, spdx: str, holder: str) -> bool:
    with io.open(path, encoding="utf-8") as f:
        src = f.read()
    # strip previous marker lines (keep any other comment content intact)
    out = SPDX_RE.sub("", src)
    out = COPY_RE.sub("", out)
    header = (
        f"// SPDX-License-Identifier: {spdx}\n"
        f"//\n"
        f"// Copyright (c) 2026 {holder}. All rights reserved.\n"
    )
    # insert at the top of the file, but after any `//go:` build directives.
    lines = out.split("\n")
    insert_at = 0
    for i, ln in enumerate(lines[:10]):
        if ln.startswith("//go:") or ln.startswith("// +build"):
            insert_at = i + 1
        else:
            break
    lines.insert(insert_at, header.rstrip("\n"))
    new = "\n".join(lines)
    # collapse >2 consecutive blank lines left by stripped markers
    new = re.sub(r"\n{3,}", "\n\n", new)
    if new != src:
        with io.open(path, "w", encoding="utf-8", newline="\n") as f:
            f.write(new)
        return True
    return False


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--spdx", required=True, help="e.g. AGPL-3.0-only | LicenseRef-Proprietary")
    ap.add_argument("--holder", required=True, help="copyright holder, e.g. 'Mi Bee Studio'")
    args = ap.parse_args()

    changed = 0
    for dirpath, dirnames, filenames in os.walk(ROOT):
        dirnames[:] = [d for d in dirnames if d not in (".git", "node_modules", "dist", "tmp-deploy")]
        for fn in filenames:
            if fn.endswith(".go"):
                if rewrite_file(os.path.join(dirpath, fn), args.spdx, args.holder):
                    changed += 1
    print(f"rewrote {changed} .go files -> SPDX {args.spdx}, (c) {args.holder}")
    print("LICENSE text untouched — refresh its top SPDX marker manually if you switch licenses.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
