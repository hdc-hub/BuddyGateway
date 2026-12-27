"""Lock a release build to its exact source commit and input fingerprint."""
from __future__ import annotations

import json
import os
import plistlib
import subprocess as sp
import sys
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
sys.path.insert(0, str(HERE))
import fingerprint as fp  # noqa: E402


def fail(msg: str) -> None:
    print(f"ERROR: {msg}", file=sys.stderr)
    raise SystemExit(1)


def head_commit(root: Path) -> str:
    return sp.check_output(["git", "-C", str(root), "rev-parse", "HEAD"], text=True).strip()


def dirty(root: Path) -> bool:
    return bool(sp.check_output(["git", "-C", str(root), "status", "--porcelain"], text=True).strip())


def check_build_report(report_path: Path, app: Path, version: str, *, expect_clean_commit: str | None = None,
                       allow_dirty: bool = False, root: Path = ROOT) -> dict:
    """Validate that app+report correspond to the current HEAD and clean source."""
    if not report_path.is_file():
        fail(f"缺少构建报告：{report_path}")
    rep = json.loads(report_path.read_text())
    info = plistlib.loads((app / "Contents/Info.plist").read_bytes())
    if info.get("CFBundleShortVersionString") != version or rep.get("version") != version:
        fail(f"构建版本与 VERSION {version} 不一致")
    if not info.get("CFBundleVersion") or info.get("CFBundleVersion") != rep.get("build"):
        fail("App 构建号与 build-report 不一致")
    if info.get("SourceRevision") != rep.get("sourceRevision"):
        fail("App SourceRevision 与 build-report 不一致")
    if rep.get("dirty") and not allow_dirty:
        fail("构建来自有未提交改动的工作区，不能用于正式发布")
    head = head_commit(root)
    short = head[:7]
    commit = rep.get("commit", "")
    if not (commit == short or commit == head):
        fail(f"构建提交 {commit} 与当前 HEAD {short} 不一致")
    expected_fp = fp.fingerprint(root)
    if rep.get("fingerprint") != expected_fp:
        fail(f"构建指纹 {rep.get('fingerprint')} 与当前源码指纹 {expected_fp} 不一致")
    if expect_clean_commit and expect_clean_commit != head:
        fail(f"提交已变化：期望 {expect_clean_commit}，当前 {head}")
    if dirty(root) and not allow_dirty:
        fail("工作区在构建后出现未提交改动")
    return {"commit": head, "fingerprint": expected_fp, "build": rep.get("build"), "sourceRevision": rep.get("sourceRevision")}


def check_app_identity(app: Path, report: dict, version: str) -> None:
    rep = json.loads(Path(report).read_text())
    info = plistlib.loads((app / "Contents/Info.plist").read_bytes())
    if info.get("CFBundleShortVersionString") != version:
        fail("App 版本不匹配")
    if info.get("CFBundleVersion") != rep.get("build"):
        fail("App 构建号不匹配")
    if info.get("SourceRevision") != rep.get("sourceRevision"):
        fail("App SourceRevision 不匹配")


def main(argv: list[str]) -> int:
    if len(argv) >= 2 and argv[1] == "--expect-commit":
        commit = argv[2] if len(argv) > 2 else head_commit(ROOT)
        actual = head_commit(ROOT)
        if actual != commit:
            fail(f"HEAD 已变化：期望 {commit}，当前 {actual}")
        if dirty(ROOT):
            fail("工作区不干净")
        print(json.dumps({"commit": actual, "fingerprint": fp.fingerprint(ROOT)}))
        return 0
    ap = None
    # Simple CLI: python build_inputs.py check REPORT APP VERSION [--commit SHA]
    if len(argv) >= 5 and argv[1] == "check":
        rep, app, version = Path(argv[2]), Path(argv[3]), argv[4]
        commit = None
        if "--commit" in argv:
            commit = argv[argv.index("--commit") + 1]
        allow_dirty = "--allow-dirty" in argv
        print(json.dumps(check_build_report(rep, app, version, expect_clean_commit=commit, allow_dirty=allow_dirty)))
        return 0
    print("usage: build_inputs.py check REPORT_JSON APP VERSION [--commit SHA] | --expect-commit [SHA]", file=sys.stderr)
    return 2


if __name__ == "__main__":
    raise SystemExit(main(sys.argv))
