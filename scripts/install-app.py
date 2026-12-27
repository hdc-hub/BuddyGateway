#!/usr/bin/env python3
"""Install a verified local build of BuddyGateway.

Responsibilities:
  * validate the new bundle (identifier, signature, ad-hoc sign, arm64) and
    smoke-test its bundled core against an isolated empty data directory;
  * stop the currently running copy (if any), keep the old app in a temporary
    same-volume backup, atomically replace it, and verify files/signature;
  * restart the app only if it was running before the upgrade, using the same
    resolved data directory, and wait for the admin socket/proxy health;
  * on any failure restore the old app and original running state; if the
    automatic restore itself fails, keep the backup and print its path;
  * never copy, modify, merge or delete user data (data snapshot is read-only
    and only kept on failure for manual recovery).

Usage:
  scripts/install-app.py [--dry-run] BUILD_APP TARGET_APP
"""
from __future__ import annotations

import argparse
import json
import os
import plistlib
import shutil
import signal
import socket
import sqlite3
import subprocess as sp
import sys
import tempfile
import time
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
from lib.paths import DATA_NAME, norm, resolve_data_dir  # noqa: E402

APP_ID = "com.hdc.buddygateway"
BUNDLE_EXE = "BuddyGateway"


def log(msg: str) -> None:
    print(f"[install] {msg}", flush=True)


def fail(msg: str) -> None:
    raise RuntimeError(msg)


def read_info(app: Path) -> dict:
    plist = app / "Contents" / "Info.plist"
    if not plist.is_file():
        fail(f"构建产物不是有效的 App（缺少 Info.plist）：{app}")
    try:
        return plistlib.loads(plist.read_bytes())
    except Exception as exc:  # noqa: BLE001
        fail(f"无法读取 Info.plist：{app} ({exc})")


# Extended attributes injected by macOS/desktop sync services after a bundle
# is copied. They are metadata, not signed content: strict codesign reports
# "resource fork, Finder information, or similar detritus not allowed". The
# task's release notes require distinguishing this from a real signature
# change. The direct strict check is always attempted first; only when its
# sole failure is that known detritus do we verify an isolated copy with all
# extended attributes cleared (never modifying the installed app or system
# security settings).
DETRITUS_MARKER = "resource fork, Finder information, or similar detritus not allowed"


def _codesign(app: Path, strict: bool = True) -> sp.CompletedProcess:
    cmd = ["codesign", "--verify", "--deep", "--verbose=2"]
    if strict:
        cmd.append("--strict")
    cmd.append(str(app))
    return sp.run(cmd, capture_output=True, text=True)


def signature_check(app: Path) -> dict:
    """Strict-verify signature content, tolerating system-injected metadata.

    Returns {ok, direct_ok, metadata_detritus, detail, verified_path}.
    ok is True only when signature content is untouched: direct strict pass,
    or (when direct failed solely because of FinderInfo detritus) a strict
    pass on a temp copy with extended attributes cleared. A genuine bad
    signature (modified binary/plist/CodeResources) never passes.
    """
    app = Path(os.path.abspath(app))
    res = _codesign(app)
    direct_detail = (res.stderr or res.stdout).strip()
    if res.returncode == 0:
        return {"ok": True, "direct_ok": True, "metadata_detritus": False,
                "detail": direct_detail, "verified_path": str(app)}
    if DETRITUS_MARKER not in direct_detail:
        return {"ok": False, "direct_ok": False, "metadata_detritus": False,
                "detail": direct_detail, "verified_path": str(app)}
    # Confirm signature content on a copy stripped of all xattrs.
    copied_detail = ""
    copied_ok = False
    with tempfile.TemporaryDirectory(prefix="BuddyGateway-sigverify-", dir="/private/tmp") as tmp:
        copy = Path(tmp) / app.name
        cp = sp.run(["ditto", "--norsrc", str(app), str(copy)], capture_output=True, text=True)
        if cp.returncode == 0:
            sp.run(["xattr", "-cr", str(copy)], capture_output=True, text=True)
            r2 = sp.run(["codesign", "--verify", "--deep", "--strict", "--verbose=2", str(copy)],
                        capture_output=True, text=True)
            copied_ok = r2.returncode == 0
            copied_detail = (r2.stderr or r2.stdout).strip()
        else:
            copied_detail = f"无法复制用于签名内容核对：{cp.stderr.strip()}"
    if copied_ok:
        return {
            "ok": True, "direct_ok": False, "metadata_detritus": True,
            "detail": "原位严格校验被系统同步元数据阻断：" + direct_detail +
                      "；去除扩展属性后的副本严格校验通过：" + copied_detail,
            "verified_path": "metadata-stripped copy of " + str(app),
        }
    return {
        "ok": False, "direct_ok": False, "metadata_detritus": True,
        "detail": "原位严格校验失败：" + direct_detail + "；去除元数据的副本仍失败：" + copied_detail,
        "verified_path": str(app),
    }


def strip_system_detritus(app: Path) -> None:
    """Best-effort removal of system-injected xattrs inside app (no symlink follow)."""
    app = Path(os.path.abspath(app))
    if not app.is_dir():
        return
    for base, dirs, files in os.walk(app):
        for name in [basename for basename in dirs + files]:
            target = Path(base) / name
            for attr in ("com.apple.FinderInfo", "com.apple.fileprovider.fpfs#P", "com.apple.macl"):
                try:
                    if hasattr(os, "listxattr") and attr in os.listxattr(target, follow_symlinks=False):
                        os.removexattr(target, attr, follow_symlinks=False)
                except OSError:
                    pass


def verify(app: Path, *, strict: bool = False, check_arch: bool = True, keep_signature: list | None = None) -> dict:
    app = norm(app)
    if not app.is_dir() or not app.name.endswith(".app"):
        fail(f"不是 App 包：{app}")
    info = read_info(app)
    if info.get("CFBundleIdentifier") != APP_ID:
        fail(f"应用标识不匹配（{info.get('CFBundleIdentifier')}），停止替换 {app}")
    exe = app / "Contents" / "MacOS" / BUNDLE_EXE
    core = app / "Contents" / "Resources" / "buddy-core"
    if not os.access(exe, os.X_OK) or not os.access(core, os.X_OK):
        fail(f"应用包缺少可执行文件：{app}")
    sig = signature_check(app) if strict else {"ok": _codesign(app, strict=strict).returncode == 0,
                                              "direct_ok": _codesign(app, strict=strict).returncode == 0,
                                              "metadata_detritus": False, "detail": ""}
    if keep_signature is not None:
        keep_signature.append({"app": str(app), **sig})
    if not sig["ok"]:
        fail(f"签名校验失败：{app}\n{sig['detail']}")
    if sig["metadata_detritus"]:
        log(f"提示：{app} 被桌面文件同步服务写入了 FinderInfo 元数据；"
            f"签名内容已在去除系统元数据的副本上通过严格校验，签名内容未变。")
    if check_arch:
        for binary in (exe, core):
            out = sp.run(["lipo", "-archs", binary], capture_output=True, text=True)
            if out.returncode != 0 or "arm64" not in out.stdout.split():
                fail(f"仅支持 Apple Silicon（arm64），{binary.name} 架构为：{out.stdout.strip() or '未知'}")
    return info


def processes_for(app: Path) -> dict[str, set[int]]:
    """Return {'gui': {pids}, 'core': {pids}} for binaries at this exact path.

    Accept both the canonical real path and the path as invoked (for example
    /tmp/... where /tmp is a symlink to /private/tmp), so launch and stop
    always address the intended processes.
    """
    def candidates(suffix: str) -> set[str]:
        raw = Path(os.path.abspath(app)) / suffix
        names = {str(raw), str(norm(raw))}
        # tempfile paths under /private/tmp may be invoked via the /tmp symlink.
        real = str(norm(raw))
        if real.startswith("/private/tmp/"):
            names.add("/tmp/" + real[len("/private/tmp/"):])
        return names

    gui_names = candidates("Contents/MacOS/" + BUNDLE_EXE)
    core_names = candidates("Contents/Resources/buddy-core")
    # Compare canonical real paths so /tmp vs /private/tmp invocations match,
    # and also accept the literal invoked path.
    def canon(p: str) -> str:
        try:
            return os.path.realpath(p)
        except OSError:
            return p

    gui_canon = {canon(n) for n in gui_names}
    core_canon = {canon(n) for n in core_names}
    out = {"gui": set(), "core": set()}
    lines = sp.check_output(["ps", "-axww", "-o", "pid=,command="], text=True).splitlines()
    for line in lines:
        parts = line.strip().split(None, 1)
        if len(parts) != 2:
            continue
        pid_s, command = parts
        try:
            pid = int(pid_s)
        except ValueError:
            continue
        # command may include arguments; the executable token is the first part.
        exe_path = command.split(" ", 1)[0]
        exe_canon = canon(exe_path)
        if exe_path in gui_names or exe_canon in gui_canon:
            out["gui"].add(pid)
        elif exe_path in core_names or exe_canon in core_canon:
            out["core"].add(pid)
    return out


def stop_app(app: Path, timeout: float = 20.0) -> None:
    """Terminate exactly the running copy at this path (never other apps)."""
    procs = processes_for(app)
    if not procs["gui"] and not procs["core"]:
        return
    gui_before = set(procs["gui"])
    if len(gui_before) > 1:
        fail(f"检测到多个应用进程 {sorted(gui_before)}，停止替换以避免误伤")

    if not gui_before:
        # Orphaned kernel process: stop it by PID at the exact expected path.
        for pid in procs["core"]:
            try:
                os.kill(pid, signal.SIGTERM)
            except ProcessLookupError:
                pass
    else:
        pid = next(iter(gui_before))
        script = (
            'ObjC.import("AppKit");'
            f'var a=$.NSRunningApplication.runningApplicationWithProcessIdentifier({pid});'
            'if(a && !a.isTerminated){a.terminate;}'
        )
        sp.run(["osascript", "-l", "JavaScript", "-e", script], check=True, timeout=20, stdout=sp.DEVNULL)

    deadline = time.time() + timeout
    while time.time() < deadline:
        if not processes_for(app)["gui"] and not processes_for(app)["core"]:
            return
        time.sleep(0.15)
    # Escalate only for processes that still belong to this exact bundle path.
    for kind in ("gui", "core"):
        for pid in processes_for(app)[kind]:
            try:
                os.kill(pid, signal.SIGTERM if kind == "gui" else signal.SIGKILL)
            except ProcessLookupError:
                pass
    end = time.time() + 3.0
    while time.time() < end:
        if not processes_for(app)["gui"] and not processes_for(app)["core"]:
            return
        time.sleep(0.1)
    for kind in ("gui", "core"):
        for pid in processes_for(app)[kind]:
            try:
                os.kill(pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
    time.sleep(0.5)
    if processes_for(app)["gui"] or processes_for(app)["core"]:
        fail(f"旧进程未退出，停止替换（{app}）")


def admin_status(data_dir: Path):
    sock = data_dir / "admin.sock"
    try:
        raw = sp.check_output([
            "curl", "-q", "-fs", "--max-time", "1.5", "--noproxy", "*",
            "--unix-socket", str(sock), "http://localhost/admin/status",
        ], stderr=sp.DEVNULL)
        return json.loads(raw)
    except (sp.CalledProcessError, ValueError, OSError):
        return None


def wait_ready(data_dir: Path, alive, expect_running: bool = True, timeout: float = 30.0) -> dict:
    """Wait until the core answers and (by default) the proxy is running.

    Diagnostics intentionally report only non-secret fields (never the config
    block, which contains API keys).
    """
    deadline = time.time() + timeout
    last_summary = None
    while time.time() < deadline:
        if not alive():
            fail("应用在启动后退出，内核健康检查未通过")
        st = admin_status(data_dir)
        if st is not None:
            cfg = st.get("config") or {}
            last_summary = {
                "running": bool(st.get("running")),
                "address": st.get("address") or "",
                "lastError": st.get("lastError") or "",
                "usageWarning": st.get("usageWarning") or "",
                "port": cfg.get("port"),
            }
            ok = bool(st.get("running")) if expect_running else True
            if ok and not st.get("usageWarning"):
                return st
        time.sleep(0.25)
    hint = f"最后状态：{json.dumps(last_summary, ensure_ascii=False)}" if last_summary else "管理与健康接口无响应"
    fail(f"内核健康检查未通过（{data_dir / 'admin.sock'}）：{hint}")


def smoke(build: Path) -> dict:
    """Boot the bundled core with an isolated empty data directory and stop it cleanly."""
    with tempfile.TemporaryDirectory(prefix="BuddyGateway-smoke-", dir="/private/tmp") as tmp:
        data = Path(tmp) / "data"
        data.mkdir(mode=0o700)
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            port = sock.getsockname()[1]
        (data / "config.json").write_text(json.dumps(dict(host="127.0.0.1", port=port, requireApiKey=True)))
        proc = sp.Popen([str(build / "Contents" / "Resources" / "buddy-core"), "--data-dir", str(data), "--socket", str(data / "admin.sock")],
                        stdout=sp.DEVNULL, stderr=sp.PIPE)
        try:
            st = wait_ready(data, lambda: proc.poll() is None, timeout=20.0)
            if not st.get("running"):
                fail("内核试运行未启动代理")
            # Confirm the four-channel health surface answers on the random port.
            health = sp.run(["curl", "-q", "-fs", "--max-time", "2", "--noproxy", "*", f"http://127.0.0.1:{port}/health"],
                            capture_output=True, text=True)
            if health.returncode != 0 or "ok" not in health.stdout:
                fail("内核试运行健康检查失败")
            try:
                channels = json.loads(health.stdout).get("channels", [])
            except ValueError:
                channels = []
            if not any("/qwenwork-intl/health" in c for c in channels):
                fail("内核试运行未列出第四渠道")
            return {"port": port, "channels": channels}
        finally:
            if proc.poll() is None:
                proc.terminate()
                try:
                    proc.wait(timeout=10)
                except sp.TimeoutExpired:
                    proc.kill()
                    proc.wait()
            err = proc.stderr.read().decode("utf-8", "replace") if proc.stderr else ""
            if proc.returncode not in (0, -signal.SIGTERM):
                log(f"内核试运行退出码 {proc.returncode}：{err.strip()[:300]}")


def snapshot_data(data_dir: Path, dest: Path) -> dict:
    """Read-only snapshot for manual recovery only. Never auto-restored over new data."""
    info = {"source": str(data_dir), "snapshot": str(dest), "files": [], "sqlite": "absent"}
    if not data_dir.is_dir():
        info["sqlite"] = "no-data-dir"
        return info
    dest.mkdir(mode=0o700, parents=True, exist_ok=True)
    try:
        os.chmod(dest, 0o700)
    except OSError:
        pass
    for name in ("config.json", "accounts.json", "model-status.json", "ui-prefs.json"):
        src = data_dir / name
        if src.is_file():
            shutil.copy2(src, dest / name)
            os.chmod(dest / name, 0o600)
            info["files"].append(name)
    db = data_dir / "usage.db"
    if db.is_file():
        # SQLite online backup yields a consistent snapshot even with WAL active.
        out = dest / "usage.db"
        res = sp.run(["sqlite3", str(db), f".backup '{out}'"], capture_output=True, text=True)
        if res.returncode != 0:
            # A consistent snapshot is required before replacing the app: without
            # one an automatic recovery could not preserve the database safely.
            fail(f"升级前 SQLite 快照失败（{res.stderr.strip()[:160]}），停止升级")
        else:
            try:
                os.chmod(out, 0o600)
            except OSError:
                pass
            check = sp.run(["sqlite3", str(out), "PRAGMA quick_check;"], capture_output=True, text=True)
            status = check.stdout.strip() or check.stderr.strip()
            info["sqlite"] = status
            if check.returncode != 0 or status.lower() != "ok":
                fail(f"数据快照 SQLite 完整性检查失败：{status[:200]}")
    else:
        info["sqlite"] = "no-db"
    return info


def launch_app(app: Path, data_dir: Path, env_override: str | None) -> None:
    cmd = ["open", "-n", "-g", "-a", str(app)]
    if env_override:
        cmd = ["open", "-n", "-g", "--env", f"BUDDY_GATEWAY_DATA_DIR={env_override}", "-a", str(app)]
    sp.run(cmd, check=True)
    # `open` returns before the process is necessarily visible to ps. Wait
    # briefly so health checks and rollback can address the exact process.
    end = time.time() + 5.0
    while time.time() < end:
        if processes_for(app)["gui"]:
            break
        time.sleep(0.1)


def install(build: Path, target: Path, *, dry_run: bool = False, env: dict[str, str] | None = None) -> dict:
    env = os.environ if env is None else env
    build = norm(build)
    target = norm(target)
    log(f"构建产物：{build}")
    log(f"目标位置：{target}")
    sig_checks: list[dict] = []
    info = verify(build, strict=True, keep_signature=sig_checks)
    smoke_info = smoke(build)
    log(f"新构建验证通过：v{info.get('CFBundleShortVersionString')} build {info.get('CFBundleVersion')}；"
        f"内核试运行端口 {smoke_info['port']}、四渠道健康列表完整")

    mode, data_dir = resolve_data_dir(target, env=env)
    log(f"目标运行模式：{mode}；数据目录：{data_dir}（安装器只读检查，不修改用户数据）")
    if data_dir.exists() and not os.access(data_dir, os.R_OK | os.W_OK | os.X_OK):
        fail(f"数据目录不可访问：{data_dir}。请先修复权限，安装器不会覆盖用户数据。")
    if (data_dir / "usage.db").is_file():
        check = sp.run(["sqlite3", str(data_dir / "usage.db"), "PRAGMA quick_check;"], capture_output=True, text=True)
        # Opening a live WAL database may fail while the app is writing; retry after stop in real upgrade.
        if check.returncode == 0 and check.stdout.strip() and check.stdout.strip().lower() != "ok":
            fail(f"现有 usage.db 完整性检查失败：{check.stdout.strip()[:200]}")

    if target.exists():
        verify(target)
    if dry_run:
        log("dry-run：只做验证，不替换目标 App、不停止/启动进程、不写入数据目录")
        return {"mode": mode, "data_dir": str(data_dir), "info": info, "dry_run": True}

    parent = target.parent
    if not parent.is_dir() or not os.access(parent, os.W_OK | os.X_OK):
        fail(f"目标目录不可写：{parent}")
    stage = Path(tempfile.mkdtemp(prefix=".BuddyGateway-install.", dir=parent))
    old_bundle = stage / "previous.bundle"
    new_bundle = stage / "BuddyGateway.app"
    snapshot_dir = stage / "data-snapshot"
    restart = False
    committed = False
    snapshot: dict = {"source": str(data_dir), "snapshot": str(snapshot_dir), "files": [], "sqlite": "not-taken"}

    try:
        sp.run(["ditto", "--norsrc", str(build), str(new_bundle)], check=True)
        verify(new_bundle, strict=True, keep_signature=sig_checks)

        procs = processes_for(target)
        restart = bool(procs["gui"])
        log("目标应用当前运行中，升级后将恢复运行" if restart else "目标应用当前未运行，升级后保持关闭")
        if procs["gui"] or procs["core"]:
            stop_app(target)

        # Snapshot after stopping to get a quiet SQLite state; read-only, never auto-restored.
        try:
            snapshot = snapshot_data(data_dir, snapshot_dir)
            log(f"数据快照已保存到临时目录（升级成功后清理）：{snapshot_dir}")
        except Exception as exc:  # noqa: BLE001
            fail(f"升级前数据快照/完整性检查失败：{exc}")

        if target.exists():
            target.rename(old_bundle)
        new_bundle.rename(target)
        verify(target, strict=True, keep_signature=sig_checks)
        diff = sp.run(["diff", "-qr", str(build), str(target)], capture_output=True, text=True)
        if diff.returncode != 0:
            fail(f"替换后的应用与构建产物不一致：{diff.stdout.strip()[:200]}")
        # Persist the signature verification record (including whether system
        # metadata was added by a desktop sync service) for the release report.
        try:
            Path(os.environ.get("BUDDY_BUILD_DIR", os.path.join(os.environ.get("TMPDIR", "/tmp"), f"BuddyGateway.build-{os.getuid()}"))).joinpath("signature-verification.json").write_text(
                json.dumps({"version": info.get("CFBundleShortVersionString"), "build": info.get("CFBundleVersion"),
                            "checks": sig_checks}, ensure_ascii=False, indent=2) + "\n")
        except OSError:
            pass

        if restart:
            env_override = (env.get("BUDDY_GATEWAY_DATA_DIR") or "").strip() or None
            log(f"重新启动应用（数据目录：{data_dir}）")
            launch_app(target, data_dir, env_override)
            wait_ready(data_dir, lambda: bool(processes_for(target)["gui"]), timeout=40.0)
            log(f"启动后健康检查通过：{data_dir / 'admin.sock'}")
        committed = True
        detritus = any(c.get("metadata_detritus") for c in sig_checks)
        if detritus:
            log("签名核验记录：原位严格校验因系统同步服务注入的 FinderInfo 元数据失败；已在清除元数据的副本上通过严格校验，签名内容与构建产物一致（已保存 signature-verification.json）。")
        log(f"安装成功：{target}（版本 {info.get('CFBundleShortVersionString')}，构建 {info.get('CFBundleVersion')}）")
        return {"mode": mode, "data_dir": str(data_dir), "info": info, "restarted": restart,
                "signature_metadata_detritus": detritus}
    except BaseException as exc:  # noqa: BLE001
        log(f"安装失败，开始恢复：{exc}")
        # Stop a newly started target before moving it aside. Give a just
        # launched copy a short moment to become visible, then terminate it.
        try:
            end = time.time() + 3.0
            while time.time() < end and not processes_for(target)["gui"] and not processes_for(target)["core"]:
                time.sleep(0.1)
            if processes_for(target)["gui"] or processes_for(target)["core"]:
                stop_app(target, timeout=15.0)
        except Exception:  # noqa: BLE001
            pass
        restored = False
        try:
            if target.exists() and old_bundle.exists():
                target.rename(new_bundle)
            if old_bundle.exists():
                old_bundle.rename(target)
            restored = target.exists()
            verify(target) if restored else None
        except Exception as rb_exc:  # noqa: BLE001
            log(f"自动恢复旧应用失败：{rb_exc}")
        if restored and restart:
            try:
                env_override = (env.get("BUDDY_GATEWAY_DATA_DIR") or "").strip() or None
                launch_app(target, data_dir, env_override)
                wait_ready(data_dir, lambda: bool(processes_for(target)["gui"]), timeout=30.0)
                log("已恢复旧版并重新启动（原运行状态已恢复）")
            except Exception as launch_exc:  # noqa: BLE001
                log(f"旧版已恢复但重新启动失败：{launch_exc}")
                # One retry: a freshly released port/core socket may need a moment.
                try:
                    if processes_for(target)["gui"] or processes_for(target)["core"]:
                        stop_app(target, timeout=10.0)
                    launch_app(target, data_dir, env_override)
                    wait_ready(data_dir, lambda: bool(processes_for(target)["gui"]), timeout=30.0)
                    log("重试后旧版已启动并恢复健康")
                except Exception as retry_exc:  # noqa: BLE001
                    log(f"旧版重试启动仍失败：{retry_exc}")
        elif restored:
            log("已恢复旧版；升级前处于关闭状态，保持关闭")
        else:
            log(f"自动恢复未完成：旧版保留在 {old_bundle}（请手动恢复），"
                f"数据快照保留在 {snapshot_dir}")
            # Keep everything for manual recovery.
            raise
        # Successful rollback: keep snapshot temporarily if anything else goes wrong next run.
        log(f"数据快照保留在 {snapshot_dir}（可手动核对；不会自动覆盖升级期间的新数据）")
        raise
    finally:
        if committed:
            # Successful install: remove old app and credential-bearing snapshot.
            shutil.rmtree(stage, ignore_errors=True)
            log(f"已清理临时备份：{stage}")
        elif (stage).exists() and not (stage / "previous.bundle").exists() and not (stage / "data-snapshot").exists():
            shutil.rmtree(stage, ignore_errors=True)


def main() -> int:
    parser = argparse.ArgumentParser(description="Install a verified BuddyGateway.app")
    parser.add_argument("--dry-run", action="store_true", help="验证构建与目标，不替换 App 或启动进程")
    parser.add_argument("build", help="新构建的 BuddyGateway.app")
    parser.add_argument("target", help="目标位置的 BuddyGateway.app")
    args = parser.parse_args()
    try:
        install(Path(args.build), Path(args.target), dry_run=args.dry_run)
        return 0
    except Exception as exc:  # noqa: BLE001
        print(f"ERROR: {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
