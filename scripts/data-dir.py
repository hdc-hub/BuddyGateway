#!/usr/bin/env python3
"""Print `<mode>\\t<data-dir>` for a BuddyGateway.app bundle path.

Uses scripts/lib/paths.py, which mirrors the App's Swift resolver. Useful in
shell scripts, release checks and troubleshooting.
"""
from __future__ import annotations

import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
from lib.paths import resolve_data_dir  # noqa: E402


def main(argv: list[str]) -> int:
    if len(argv) != 2:
        print("usage: data-dir.py /path/to/BuddyGateway.app", file=sys.stderr)
        return 2
    mode, path = resolve_data_dir(argv[1])
    print(f"{mode}\t{path}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv))
