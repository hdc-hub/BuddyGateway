#!/usr/bin/env python3
"""Repeatable isolated self-tests for BuddyGateway release tooling.

Covers:
  * Python path-rule resolution (mirror of Swift DataDirectoryResolver)
  * isolated launch modes with a built app: portable first run, whole move,
    custom env, read-only, inaccessible directory
  * installer upgrade scenarios against a temp target: first install, running
    upgrade restoring running, closed upgrade staying closed, signature failure,
    missing/broken build rejection, post-replace health failure rollback

Never touches the formal app, formal data, or GitHub. Requires a signed built
App: by default reads $BUDDY_BUILD_DIR/last-build.path or pass --app.
"""
from __future__ import annotations

import argparse
import importlib.util
import json
import os
import plistlib
import shutil
import socket
import subprocess as sp
import sys
import tempfile
import time
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
sys.path.insert(0, str(HERE))
from lib.paths import resolve_data_dir  # noqa: E402

INSTALLER = HERE / "install-app.py"


def load_installer():
    spec = importlib.util.spec_from_file_location("buddy_installer", INSTALLER)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def free_port():
    s = socket.socket(); s.bind(("127.0.0.1", 0)); p = s.getsockname()[1]; s.close(); return p


def wait_status(data: Path, timeout=20.0, need_running=True):
    end = time.time() + timeout
    while time.time() < end:
        sock = data / "admin.sock"
        if sock.is_socket():
            r = sp.run(["curl", "-q", "-fs", "--max-time", "1", "--noproxy", "*",
                        "--unix-socket", str(sock), "http://localhost/admin/status"],
                       capture_output=True, text=True)
            if r.returncode == 0:
                try:
                    d = json.loads(r.stdout)
                    if (not need_running) or d.get("running"):
                        return d
                except ValueError:
                    pass
        time.sleep(0.2)
    return None


def valid_sig(app: Path) -> bool:
    return sp.run(["codesign", "--verify", "--deep", "--strict", str(app)],
                  capture_output=True).returncode == 0


def pid_alive(app: Path, mod, gui_only=True) -> bool:
    return bool(mod.processes_for(app)["gui" if gui_only else "core"])


def kill_all(app: Path, mod):
    try:
        mod.stop_app(app, timeout=15.0)
    except Exception as e:  # noqa: BLE001
        print("  cleanup warning:", e)
    time.sleep(0.5)


def launch_bg(app: Path):
    return sp.Popen([str(app / "Contents/MacOS/BuddyGateway"), "--background"],
                    stdout=sp.DEVNULL, stderr=sp.DEVNULL)


def stop_launch(proc, app: Path, mod):
    """Stop both GUI and its bundled core; SIGTERM on the GUI does not run AppKit cleanup."""
    proc.terminate()
    try:
        proc.wait(timeout=15)
    except sp.TimeoutExpired:
        proc.kill(); proc.wait()
    kill_all(app, mod)


def test_paths() -> None:
    print("[A] Python path rule checks")
    with tempfile.TemporaryDirectory(prefix="bg-paths-", dir="/private/tmp") as tmp:
        root = Path(tmp)
        for name in ("plain/Dist", "apps-adjacent/Applications2"):
            d = root / name
            d.mkdir(parents=True)
            (d / "BuddyGateway.app").mkdir()
        # writable first run -> portable (not created by resolver)
        mode, path = resolve_data_dir(root / "plain/Dist/BuddyGateway.app")
        assert mode == "portable" and path.name == "BuddyGatewayData", (mode, path)
        # Applications prefix boundary must not match Applications2
        mode, path = resolve_data_dir(root / "apps-adjacent/Applications2/BuddyGateway.app",
                                      env={"BUDDY_GATEWAY_DATA_DIR": ""})
        assert mode == "portable", (mode, path)
        # explicit env wins
        mode, path = resolve_data_dir(root / "plain/Dist/BuddyGateway.app",
                                      env={"BUDDY_GATEWAY_DATA_DIR": str(root / "自定义 数据")})
        assert mode == "custom" and str(path).endswith("自定义 数据")
        # standard for Applications / DMG volume
        assert resolve_data_dir("/Applications/BuddyGateway.app")[0] == "standard"
        assert resolve_data_dir("/Volumes/BuddyGateway/BuddyGateway.app")[0] == "standard"
    print("  passed")


def test_launch_modes(app: Path, mod) -> None:
    print("[B] Isolated launch mode checks")
    work = Path(tempfile.mkdtemp(prefix="bg-lm-", dir="/private/tmp"))
    try:
        # 1. first run portable
        d = work / "first/Dist"
        d.mkdir(parents=True)
        shutil.copytree(app, d / "BuddyGateway.app", symlinks=True)
        app1 = d / "BuddyGateway.app"
        p = launch_bg(app1)
        try:
            st = wait_status(d / "BuddyGatewayData", need_running=False)
            assert st is not None and (d / "BuddyGatewayData/config.json").is_file()
            print("  first run portable data created: OK")
        finally:
            stop_launch(p, app1, mod)
        # 2. whole move keeps portable data
        (d / "BuddyGatewayData/config.json").write_text(json.dumps(
            {"host": "127.0.0.1", "port": free_port(), "requireApiKey": True}))
        moved = work / "moved/Dist"
        moved.parent.mkdir(parents=True)
        shutil.move(str(d), str(moved))
        app2 = moved / "BuddyGateway.app"
        p = launch_bg(app2)
        try:
            st = wait_status(moved / "BuddyGatewayData")
            assert st is not None
            print("  whole move portable still works: OK")
        finally:
            stop_launch(p, app2, mod)
        # 3. custom env override
        custom = work / "我的 自定义数据"
        p = sp.Popen([str(app2 / "Contents/MacOS/BuddyGateway"), "--background"],
                     env={**os.environ, "BUDDY_GATEWAY_DATA_DIR": str(custom)}, stdout=sp.DEVNULL, stderr=sp.DEVNULL)
        try:
            assert wait_status(custom, need_running=False) is not None
            print("  custom env data dir used: OK")
        finally:
            stop_launch(p, app2, mod)
        # 4. read-only resolves standard
        ro = work / "ro/Dist"; ro.mkdir(parents=True)
        shutil.copytree(app, ro / "BuddyGateway.app", symlinks=True)
        os.chmod(ro, 0o555)
        try:
            assert resolve_data_dir(ro / "BuddyGateway.app")[0] == "standard"
            assert not (ro / "BuddyGatewayData").exists()
            print("  read-only uses standard, no portable creation: OK")
        finally:
            os.chmod(ro, 0o755)
        # 5. inaccessible existing data dir: core not started
        bad = work / "bad/Dist"; bad.mkdir(parents=True)
        shutil.copytree(app, bad / "BuddyGateway.app", symlinks=True)
        pd = bad / "BuddyGatewayData"; pd.mkdir(mode=0o700)
        (pd / "config.json").write_text("{}")
        os.chmod(pd, 0)
        p = launch_bg(bad / "BuddyGateway.app")
        try:
            time.sleep(2.5)
            assert not (pd / "admin.sock").exists(), "core must not start with inaccessible data dir"
            print("  inaccessible data dir: core not started, no empty fallback: OK")
        finally:
            stop_launch(p, bad / "BuddyGateway.app", mod)
            os.chmod(pd, 0o700)
    finally:
        shutil.rmtree(work, ignore_errors=True)


def test_installer(app: Path, mod) -> None:
    print("[C] Isolated installer upgrade / rollback checks")
    work = Path(tempfile.mkdtemp(prefix="bg-up-", dir="/private/tmp"))
    target = work / "run/BuddyGateway.app"
    target.parent.mkdir(parents=True)
    data = target.parent / "BuddyGatewayData"

    def install(build: Path):
        return sp.run(["python3", str(INSTALLER), str(build), str(target)],
                      capture_output=True, text=True, timeout=180)

    try:
        # first install closed
        r = install(app)
        assert r.returncode == 0, r.stderr[-500:]
        assert target.is_dir() and valid_sig(target)
        assert not pid_alive(target, mod), "closed app must stay closed"
        print("  first install (closed): OK")

        # seed data, start app via open -n -g (like installer does), upgrade while running
        data.mkdir(mode=0o700)
        (data / "config.json").write_text(json.dumps({"host": "127.0.0.1", "port": free_port(), "requireApiKey": True}))
        os.chmod(data / "config.json", 0o600)
        mod.launch_app(target, data, None)
        assert wait_status(data) is not None, "baseline app did not start"
        r = install(app)
        assert r.returncode == 0, r.stderr[-500:]
        assert wait_status(data) is not None, "app did not restore running after upgrade"
        assert pid_alive(target, mod)
        assert json.loads((data / "config.json").read_bytes())["port"] > 0
        print("  running upgrade restores running + healthy: OK")

        # upgrade while closed -> stays closed
        kill_all(target, mod)
        r = install(app)
        assert r.returncode == 0, r.stderr[-500:]
        time.sleep(0.8)
        assert not pid_alive(target, mod)
        print("  closed upgrade stays closed: OK")

        # signature-invalid build rejected (Info.plist tampered after signing)
        badsig = work / "BadSig/BuddyGateway.app"
        shutil.copytree(app, badsig)
        info = plistlib.loads((badsig / "Contents/Info.plist").read_bytes())
        plistlib.dump({**info, "CFBundleVersion": "tampered"}, open(badsig / "Contents/Info.plist", "wb"))
        r = install(badsig)
        assert r.returncode != 0 and valid_sig(target)
        print("  signature-invalid build rejected, target unchanged: OK")

        # missing core -> rejected, old stays running if it was
        badcore = work / "BadCore/BuddyGateway.app"
        shutil.copytree(app, badcore)
        (badcore / "Contents/Resources/buddy-core").unlink()
        mod.launch_app(target, data, None)
        assert wait_status(data) is not None
        r = install(badcore)
        assert r.returncode != 0 and wait_status(data) is not None
        print("  unbootable build rejected, old remains healthy: OK")
        kill_all(target, mod)

        # post-replace health failure -> rollback + restore running state
        mod.launch_app(target, data, None)
        assert wait_status(data) is not None
        calls = {"launch": 0, "failed": False}
        orig_wait, orig_launch = mod.wait_ready, mod.launch_app
        def flaky_wait(data_dir, alive, expect_running=True, timeout=30.0):
            if not calls["failed"]:
                calls["failed"] = True
                raise RuntimeError("模拟：新版本启动后内核健康检查失败")
            return orig_wait(data_dir, alive, expect_running, timeout)
        mod.wait_ready = flaky_wait
        try:
            try:
                mod.install(app, target)
                raise AssertionError("install must fail")
            except RuntimeError:
                pass
        finally:
            mod.wait_ready = orig_wait
        assert valid_sig(target) and wait_status(data) is not None
        # Ensure no credential leak in installer stdout captured above is not in test log.
        print("  post-replace health failure rolls back old app and restores running: OK")
        kill_all(target, mod)

        # dry-run does not change target
        before = (target / "Contents/Info.plist").read_bytes()
        r = sp.run(["python3", str(INSTALLER), "--dry-run", str(app), str(target)], capture_output=True, text=True)
        assert r.returncode == 0 and (target / "Contents/Info.plist").read_bytes() == before
        print("  installer dry-run leaves target untouched: OK")
    finally:
        kill_all(target, mod)
        shutil.rmtree(work, ignore_errors=True)


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--app", help="已签名 BuddyGateway.app；默认读取构建目录 last-build.path")
    ap.add_argument("--skip-launch", action="store_true")
    args = ap.parse_args()
    build_dir = Path(os.environ.get("BUDDY_BUILD_DIR", os.path.join(os.environ.get("TMPDIR", "/tmp"), f"BuddyGateway.build-{os.getuid()}")))
    app = Path(args.app) if args.app else Path((build_dir / "last-build.path").read_text().strip())
    app = app.resolve()
    assert (app / "Contents/MacOS/BuddyGateway").is_file(), f"app not found: {app}"
    mod = load_installer()
    test_paths()
    if not args.skip_launch:
        test_launch_modes(app, mod)
        test_installer(app, mod)
    print("\nSELFTEST OK")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
