"""Shared data-directory rules (keeper of the path logic for tooling).

Mirrors macos/Sources/BuddyGatewayPaths/DataDirectory.swift so the installer,
release tooling and the App agree on which directory holds user data.
"""
from __future__ import annotations

import os
from pathlib import Path

APP_NAME = "BuddyGateway"
DATA_NAME = "BuddyGatewayData"
APP_SUPPORT = "BuddyGateway"


def norm(path: os.PathLike | str) -> Path:
    """Canonical real path even when the final components do not exist yet."""
    p = Path(path).expanduser()
    return Path(os.path.realpath(os.fspath(p)))


def within(child: os.PathLike | str, parent: os.PathLike | str) -> bool:
    c, p = norm(child), norm(parent)
    return c == p or p in c.parents


def standard_data_dir(home: os.PathLike | str | None = None) -> Path:
    base = Path(home).expanduser() if home else Path.home()
    return norm(base / "Library" / "Application Support" / APP_SUPPORT)


def applications_dirs(home: os.PathLike | str | None = None) -> list[Path]:
    base = Path(home).expanduser() if home else Path.home()
    return [Path("/Applications"), norm(base / "Applications")]


def is_in_applications(app: os.PathLike | str, home: os.PathLike | str | None = None) -> bool:
    app_p = norm(app)
    return any(within(app_p, d) for d in applications_dirs(home))


def is_translocated(app: os.PathLike | str) -> bool:
    return "AppTranslocation" in norm(app).parts


def is_read_only_location(app: os.PathLike | str) -> bool:
    app_p = norm(app)
    text = os.fspath(app_p)
    if text.startswith("/Volumes/") or "/Volumes/" in text:
        return True
    parent = app_p.parent
    if not parent.is_dir():
        return True
    if not os.access(parent, os.W_OK | os.X_OK):
        return True
    return False


def resolve_data_dir(
    app_path: os.PathLike | str,
    *,
    env: dict[str, str] | None = None,
    home: os.PathLike | str | None = None,
) -> tuple[str, Path]:
    """Return (mode, path). mode is custom | portable | standard.

    The same ordering as the App's Swift resolver:
      1. non-empty BUDDY_GATEWAY_DATA_DIR -> custom
      2. inside /Applications or ~/Applications -> standard
      3. AppTranslation / read-only / DMG -> standard
      4. writable parent with existing BuddyGatewayData -> portable
      5. writable parent first run -> portable (not created here)
      6. fallback -> standard
    """
    env = os.environ if env is None else env
    explicit = (env.get("BUDDY_GATEWAY_DATA_DIR") or "").strip()
    if explicit:
        return "custom", norm(Path(explicit))
    app = norm(app_path)
    if is_in_applications(app, home) or is_translocated(app) or is_read_only_location(app):
        return "standard", standard_data_dir(home)
    portable = app.parent / DATA_NAME
    if portable.is_dir():
        return "portable", portable
    if os.access(app.parent, os.W_OK | os.X_OK):
        return "portable", portable
    return "standard", standard_data_dir(home)
