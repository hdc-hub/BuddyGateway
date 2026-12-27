"""Deterministic source fingerprint for BuddyGateway builds.

Only build inputs that Git considers part of the source tree are included:
tracked files plus untracked files that are NOT ignored. Git-ignored artifacts
(for example Python __pycache__/*.pyc, .DS_Store, build caches) never change
the fingerprint, so a clean checkout and the developer working tree produce
the same value for the same source.

Usage:
  scripts/lib/fingerprint.py            # print fingerprint + revision info as JSON
  scripts/lib/fingerprint.py --fingerprint
"""
from __future__ import annotations

import argparse
import hashlib
import json
import subprocess as sp
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
INPUT_PATHS = [
    "VERSION",
    "core",
    "macos/Sources",
    "macos/Resources",
    "macos/Package.swift",
    "scripts",
]


def _git(args: list[str], cwd: Path = ROOT) -> str:
    return sp.check_output(["git", "-C", str(cwd), *args], text=True)


def input_files(root: Path = ROOT) -> list[str]:
    """Tracked + untracked-but-not-ignored files under the build input paths."""
    out = _git(["ls-files", "--cached", "--others", "--exclude-standard", "--", *INPUT_PATHS], cwd=root)
    files = sorted({line.strip() for line in out.splitlines() if line.strip()})
    return [f for f in files if (root / f).is_file()]


def fingerprint(root: Path = ROOT) -> str:
    h = hashlib.sha256()
    for rel in input_files(root):
        file_hash = hashlib.sha256((root / rel).read_bytes()).hexdigest()
        h.update(f"{file_hash}  {rel}\n".encode())
    return h.hexdigest()[:10]


def dirty(root: Path = ROOT) -> bool:
    return bool(_git(["status", "--porcelain"], cwd=root).strip())


def info(root: Path = ROOT) -> dict:
    commit_short = _git(["rev-parse", "--short", "HEAD"], cwd=root).strip()
    rev = commit_short + ("+dirty" if dirty(root) else "")
    return {
        "commit": commit_short,
        "revision": rev,
        "fingerprint": fingerprint(root),
        "dirty": dirty(root),
    }


def main(argv: list[str]) -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--fingerprint", action="store_true")
    args = ap.parse_args(argv[1:])
    i = info()
    if args.fingerprint:
        print(i["fingerprint"])
    else:
        print(json.dumps(i, ensure_ascii=False))
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv))
