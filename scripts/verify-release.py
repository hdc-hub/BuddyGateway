#!/usr/bin/env python3
"""Verify BuddyGateway release artifacts before publishing.

Checks:
  * DMG/zip internal structure: only BuddyGateway.app and Applications link (DMG);
    zip top-level is BuddyGateway.app only; no user data or repo metadata.
  * No credentials/private paths/emails/API keys in packaged files or metadata
    (config.json, accounts.json, model-status.json, usage.db*, admin.sock,
    ui-prefs.json, launch-at-login.json, .git, logs).
  * Codesign strict verification of original app, DMG copy and ZIP extract.
  * Version/build/source revision/fingerprint/app-core-resources identity across
    the original app, DMG copy, ZIP extract and optionally an installed app.
  * SHA256SUMS.txt verifies the two artifacts and contains relative names only.

Usage:
  scripts/verify-release.py [--app ORIGINAL_APP] [--release-dir DIR] [--installed APP]
                            [--report FILE] [--verbose]
Prints a JSON report to --report (default: <release-dir>/verify-report.json) or stdout;
never prints secret values, only findings.
"""
from __future__ import annotations

import argparse
import hashlib
import json
import os
import plistlib
import re
import shutil
import socket
import subprocess as sp
import sys
import tempfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
VERSION = (ROOT / "VERSION").read_text().strip() if (ROOT / "VERSION").is_file() else ""
APP_ID = "com.hdc.buddygateway"
FORBIDDEN_NAMES = {
    "config.json", "accounts.json", "model-status.json", "ui-prefs.json",
    "launch-at-login.json", "usage.db", "usage.db-wal", "usage.db-shm",
    "admin.sock", "usage.db.backup", "accounts.json.bak", "config.json.bak",
}
FORBIDDEN_DIRS = {"BuddyGatewayData", ".git", ".BuddyGateway-backups", "node_modules", ".build"}
SECRET_EXT = {".log", ".txt", ".db", ".sqlite", ".sqlite3", ".pem", ".key", ".p12", ".crt"}
# Values that must never be packed in a release: real credentials from the local data dir
# are checked by substring length/pattern, not printed.
PATTERNS = [
    ("openai_key", re.compile(rb"sk-[A-Za-z0-9_-]{20,}")),
    ("bg_key", re.compile(rb"sk-bg-[a-z0-9-]{12,}")),
    ("google_email", re.compile(rb"[A-Za-z0-9._%+-]+@gmail\.com", re.I)),
    ("private_key", re.compile(rb"-----BEGIN [A-Z ]*PRIVATE KEY-----")),
    # Authorization values look like "Bearer <token>"; compiled Go binaries
    # contain adjacent string constants ("Bearer " + "x-api-key"), so require
    # token-like characters/dots without embedded spaces and exclude the
    # known "Bearer " + "COSY." protocol prefix constant.
    ("bearer", re.compile(rb"Bearer\s+(?!waiting|user_id|COSY\.|token\b|auth\b)[A-Za-z0-9._-]{30,}")),
    ("refresh_token", re.compile(rb"refresh_?token\"?\s*[:=]\s*\"?[A-Za-z0-9._-]{20,}", re.I)),
]
# Any user-specific macOS home path must not leak into shipped files.
PRIVATE_PATH_RE = re.compile(rb"/Users/[A-Za-z0-9._-]+/(?:Desktop|Documents|Downloads)/")


def log(msg: str) -> None:
    print(msg, flush=True)


def run(cmd: list[str], **kw) -> sp.CompletedProcess:
    return sp.run(cmd, capture_output=True, **kw)


def info_of(app: Path) -> dict:
    app = app.resolve()
    pl = app / "Contents" / "Info.plist"
    if not pl.is_file():
        raise SystemExit(f"ERROR: not an app bundle: {app}")
    d = plistlib.loads(pl.read_bytes())
    return {
        "version": d.get("CFBundleShortVersionString"),
        "build": d.get("CFBundleVersion"),
        "sourceRevision": d.get("SourceRevision"),
        "buildTime": d.get("BuildTime"),
        "bundleId": d.get("CFBundleIdentifier"),
        "minimumSystemVersion": d.get("LSMinimumSystemVersion"),
    }


def file_digest(path: Path) -> str:
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def tree_digest(app: Path, *, exclude_signature: bool = False) -> dict:
    app = app.resolve()
    out = {}
    for base, dirs, files in os.walk(app):
        rel = Path(base).relative_to(app)
        if exclude_signature and rel == Path("Contents") and "_CodeSignature" in dirs:
            dirs.remove("_CodeSignature")
        for f in sorted(files):
            if f == ".DS_Store":
                continue
            p = Path(base) / f
            out[str(rel / f)] = file_digest(p)
    return dict(sorted(out.items()))


def codesign_check(app: Path) -> tuple[bool, str]:
    """Strict verification that distinguishes signature content from desktop metadata.

    Ad-hoc verification on a directory watched by a desktop file sync service
    can fail only because `com.apple.FinderInfo` was injected after copying.
    In that case the signature content is verified on a temp copy with xattrs
    cleared (never modifying the original or system settings); the result notes
    the metadata condition explicitly.
    """
    r = run(["codesign", "--verify", "--deep", "--strict", "--verbose=2", str(app)], text=True)
    detail = (r.stderr or r.stdout).strip()
    if r.returncode == 0:
        return True, detail
    marker = "resource fork, Finder information, or similar detritus not allowed"
    if marker not in detail:
        return False, detail
    with tempfile.TemporaryDirectory(prefix="BuddyGateway-sigverify-", dir="/private/tmp") as tmp:
        copy = Path(tmp) / app.name
        cp = run(["ditto", "--norsrc", str(app), str(copy)], text=True)
        if cp.returncode != 0:
            return False, detail + f"\n无法复制供签名内容核对：{cp.stderr.strip()}"
        run(["xattr", "-cr", str(copy)], text=True)
        r2 = run(["codesign", "--verify", "--deep", "--strict", "--verbose=2", str(copy)], text=True)
        detail2 = (r2.stderr or r2.stdout).strip()
        if r2.returncode == 0:
            return True, ("原位严格校验被系统同步元数据阻断：" + detail +
                          "；去除扩展属性后的副本严格校验通过：" + detail2 +
                          "（签名内容未改动，仅系统注入元数据）")
        return False, detail + "\n去元数据副本仍失败：" + detail2


def arch_check(app: Path) -> dict:
    res = {}
    for rel in ("Contents/MacOS/BuddyGateway", "Contents/Resources/buddy-core"):
        p = app / rel
        r = run(["lipo", "-archs", str(p)], text=True)
        res[rel] = r.stdout.strip()
    return res


def scan_bundle(app: Path) -> list[str]:
    """Return privacy problems found in the bundle (names, forbidden entries, patterns)."""
    problems: list[str] = []
    for base, dirs, files in os.walk(app):
        rel_base = Path(base).relative_to(app)
        for d in list(dirs):
            if d in FORBIDDEN_DIRS:
                problems.append(f"forbidden dir: {rel_base / d}")
        for f in files:
            p = Path(base) / f
            rel = str(rel_base / f)
            if f in FORBIDDEN_NAMES:
                problems.append(f"forbidden data file: {rel}")
            # Allow .icns, images, plist, binaries; reject unexpected text/db/log files.
            if p.suffix.lower() in {".db", ".sqlite", ".sqlite3", ".log", ".pem", ".key", ".p12", ".crt"}:
                problems.append(f"forbidden file type: {rel}")
            # Scan small text/code files fully; binaries are scanned by patterns.
            try:
                raw = p.read_bytes()
            except OSError:
                continue
            if len(raw) <= 64 * 1024 * 1024:
                for name, pat in PATTERNS:
                    if pat.search(raw):
                        problems.append(f"sensitive pattern {name}: {rel}")
                if PRIVATE_PATH_RE.search(raw):
                    problems.append(f"private workstation path: {rel}")
            elif p.suffix.lower() in {".json", ".txt", ".log"}:
                problems.append(f"unexpected large data file: {rel}")
    return problems


def check_dmg(dmg: Path, version: str) -> dict:
    rep = {"path": str(dmg), "ok": False}
    mount = Path(tempfile.mkdtemp(prefix="BuddyGateway-dmgverify-", dir="/private/tmp"))
    attached = False
    try:
        r = run(["hdiutil", "attach", "-nobrowse", "-readonly", "-mountpoint", str(mount), str(dmg)], text=True)
        if r.returncode != 0:
            rep["error"] = (r.stderr or r.stdout).strip()[:300]
            return rep
        attached = True
        top = sorted(p.name for p in mount.iterdir() if not p.name.startswith("."))
        rep["top_level"] = top
        app = mount / "BuddyGateway.app"
        link = mount / "Applications"
        rep["has_app"] = app.is_dir()
        rep["applications_link"] = link.is_symlink() and os.readlink(link) == "/Applications"
        rep["background_present"] = (mount / ".background" / "background.png").is_file()
        rep["ds_store_present"] = (mount / ".DS_Store").is_file()
        if not rep["has_app"]:
            rep["error"] = "DMG 缺少 BuddyGateway.app"
            return rep
        rep["info"] = info_of(app)
        rep["arch"] = arch_check(app)
        rep["codesign_ok"], rep["codesign_output"] = codesign_check(app)
        rep["privacy_problems"] = scan_bundle(app)
        rep["tree"] = tree_digest(app)
        # Compare files against the expected manifest supplied via rep later.
        rep["ok"] = (rep["info"].get("version") == version and rep["applications_link"]
                     and rep["codesign_ok"] and not rep["privacy_problems"]
                     and set(top) == {"BuddyGateway.app", "Applications"})
        return rep
    finally:
        if attached:
            run(["hdiutil", "detach", str(mount), "-force"])
        shutil.rmtree(mount, ignore_errors=True)
        shutil.rmtree(Path(str(mount) + ".dmg"), ignore_errors=True)


def check_zip(zip_path: Path, version: str) -> dict:
    rep = {"path": str(zip_path), "ok": False}
    tmp = Path(tempfile.mkdtemp(prefix="BuddyGateway-zipverify-", dir="/private/tmp"))
    try:
        with zipfile_or_fail(zip_path) as z:
            names = z.namelist()
        rep["entries"] = len(names)
        rep["top_level"] = sorted({n.split("/", 1)[0] for n in names})
        if rep["top_level"] != ["BuddyGateway.app"]:
            rep["error"] = f"ZIP 顶层不是唯一 BuddyGateway.app：{rep['top_level']}"
            return rep
        # Use ditto to preserve resource forks/executable bits/signatures.
        r = run(["ditto", "-x", "-k", str(zip_path), str(tmp)], text=True)
        if r.returncode != 0:
            rep["error"] = f"ditto 解压失败: {r.stderr.strip()[:200]}"
            return rep
        app = tmp / "BuddyGateway.app"
        if not app.is_dir():
            rep["error"] = "ZIP 解压后没有 BuddyGateway.app"
            return rep
        rep["info"] = info_of(app)
        rep["arch"] = arch_check(app)
        rep["codesign_ok"], rep["codesign_output"] = codesign_check(app)
        rep["privacy_problems"] = scan_bundle(app)
        rep["tree"] = tree_digest(app)
        rep["ok"] = (rep["info"].get("version") == version and rep["codesign_ok"]
                     and not rep["privacy_problems"])
        return rep
    finally:
        shutil.rmtree(tmp, ignore_errors=True)


class zipfile_or_fail:
    def __init__(self, path: Path):
        import zipfile
        self.z = zipfile.ZipFile(path)

    def __enter__(self):
        return self.z

    def __exit__(self, *a):
        self.z.close()


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--app", help="原始构建 App（用于比较）")
    ap.add_argument("--release-dir", default=str(Path.home() / "Downloads" / f"BuddyGateway-Releases/{VERSION}"))
    ap.add_argument("--installed", help="可选：本机安装后的 App 路径，比较一致性")
    ap.add_argument("--report", help="JSON 报告路径（默认 release-dir/verify-report.json）")
    ap.add_argument("--quiet", action="store_true")
    args = ap.parse_args()

    rel = Path(args.release_dir).resolve()
    base = f"BuddyGateway-v{VERSION}-macOS-arm64"
    dmg, zpx, sums = rel / f"{base}.dmg", rel / f"{base}.zip", rel / "SHA256SUMS.txt"
    report = {"version": VERSION, "releaseDir": str(rel), "problems": [], "checks": {}}
    for p in (dmg, zpx, sums):
        if not p.is_file():
            report["problems"].append(f"missing artifact: {p}")

    if not report["problems"]:
        # Checksums must list exactly the two relative filenames and verify.
        lines = [l.strip() for l in sums.read_text().splitlines() if l.strip()]
        names = [l.split(None, 1)[1] for l in lines]
        expected = [dmg.name, zpx.name]
        report["checks"]["sha256"] = {
            "lines": len(lines), "names": names, "namesMatch": sorted(names) == sorted(expected),
            "values": {l.split(None, 1)[1]: l.split(None, 1)[0] for l in lines},
        }
        if sorted(names) != sorted(expected):
            report["problems"].append("SHA256SUMS.txt 行或文件名不符合预期")
        vr = run(["shasum", "-a", "256", "-c", "SHA256SUMS.txt"], cwd=str(rel), text=True)
        report["checks"]["sha256"]["verify_ok"] = vr.returncode == 0
        report["checks"]["sha256"]["verify_output"] = vr.stdout.strip()
        if vr.returncode != 0:
            report["problems"].append("shasum -c 校验失败")
        # Independent digest recomputation.
        for f in (dmg, zpx):
            actual = file_digest(f)
            listed = report["checks"]["sha256"]["values"].get(f.name)
            if actual != listed:
                report["problems"].append(f"{f.name} 本地摘要不一致")
            report["checks"].setdefault("independentSha256", {})[f.name] = actual

        dmgr = check_dmg(dmg, VERSION)
        zipr = check_zip(zpx, VERSION)
        report["checks"]["dmg"] = {k: v for k, v in dmgr.items() if k != "tree"}
        report["checks"]["zip"] = {k: v for k, v in zipr.items() if k != "tree"}
        for label, r in (("dmg", dmgr), ("zip", zipr)):
            if not r.get("ok"):
                report["problems"].append(f"{label} 检查失败: {r.get('error', '内容/签名/隐私/版本不符')}")
            for p in r.get("privacy_problems", []):
                report["problems"].append(f"{label} 隐私问题: {p}")

        # Compare DMG and ZIP payload against each other and optional original.
        if dmgr.get("tree") and zipr.get("tree"):
            same = dmgr["tree"] == zipr["tree"]
            report["checks"]["dmgEqualsZip"] = same
            if not same:
                only_d = set(dmgr["tree"]) - set(zipr["tree"])
                only_z = set(zipr["tree"]) - set(dmgr["tree"])
                diff = [k for k in set(dmgr["tree"]) & set(zipr["tree"]) if dmgr["tree"][k] != zipr["tree"][k]]
                report["problems"].append(f"DMG 与 ZIP 内容不一致: dmg-only={sorted(only_d)[:8]} zip-only={sorted(only_z)[:8]} diff={diff[:8]}")
            if dmgr.get("info") != zipr.get("info"):
                report["problems"].append("DMG 与 ZIP 的 Info.plist 元数据不一致")
        if args.app:
            orig = Path(args.app).resolve()
            oi = info_of(orig)
            ot = tree_digest(orig)
            report["checks"]["original"] = {"path": str(orig), "info": oi, "arch": arch_check(orig), **{k: v for k, v in zip(("codesign_ok", "codesign_output"), codesign_check(orig))}}
            report["checks"]["original"]["privacy_problems"] = scan_bundle(orig)
            for label, r in (("dmg", dmgr), ("zip", zipr)):
                if r.get("info") != oi:
                    report["problems"].append(f"{label} 的 Info.plist 与原始构建不一致")
                if r.get("tree") and r["tree"] != ot:
                    report["problems"].append(f"{label} 文件内容与原始构建不一致")
            for p in report["checks"]["original"]["privacy_problems"]:
                report["problems"].append(f"original 隐私问题: {p}")
        if args.installed:
            inst = Path(args.installed).resolve()
            if not inst.is_dir():
                report["problems"].append(f"本机安装版不存在: {inst}")
            else:
                ii = info_of(inst)
                report["checks"]["installed"] = {"path": str(inst), "info": ii,
                                                "codesign_ok": codesign_check(inst)[0],
                                                "tree": tree_digest(inst)}
                if (args.app and ii != info_of(Path(args.app).resolve())) or (not args.app and ii.get("version") != VERSION):
                    report["problems"].append("本机安装版 Info.plist 与发布构建不一致")
                if args.app and report["checks"].get("original") and report["checks"]["installed"]["tree"] != tree_digest(Path(args.app).resolve()):
                    report["problems"].append("本机安装版文件内容与发布构建不一致")

    report["ok"] = not report["problems"]
    out = Path(args.report) if args.report else rel / "verify-report.json"
    out.write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n")
    if not args.quiet:
        print(json.dumps({"ok": report["ok"], "problems": report["problems"],
                          "summary": {
                              "version": VERSION,
                              "dmgOk": report["checks"].get("dmg", {}).get("ok"),
                              "zipOk": report["checks"].get("zip", {}).get("ok"),
                              "sha256Ok": report["checks"].get("sha256", {}).get("verify_ok"),
                              "dmgEqualsZip": report["checks"].get("dmgEqualsZip"),
                              "codesign": {
                                  "dmg": report["checks"].get("dmg", {}).get("codesign_ok"),
                                  "zip": report["checks"].get("zip", {}).get("codesign_ok"),
                                  "original": report["checks"].get("original", {}).get("codesign_ok"),
                                  "installed": report["checks"].get("installed", {}).get("codesign_ok"),
                              },
                          }}, ensure_ascii=False, indent=1))
        print(f"报告：{out}")
    return 0 if report["ok"] else 1


if __name__ == "__main__":
    sys.exit(main())
