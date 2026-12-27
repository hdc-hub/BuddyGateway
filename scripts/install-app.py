"""Install a verified local build. Never copy, replace or remove user data."""
import json
from pathlib import Path
import plistlib
import shutil
import socket
import subprocess as sp
import sys
import tempfile
import time


def verify(app, strict=False):
    info = plistlib.loads((app / "Contents/Info.plist").read_bytes())
    if info.get("CFBundleIdentifier") != "com.hdc.buddygateway":
        raise RuntimeError(f"应用标识不匹配，停止替换 {app}")
    sp.run(["codesign", "--verify", "--deep", *(["--strict"] if strict else []), app], check=True)


def processes(app, *, gui_only=False):
    names = {str(app / "Contents/MacOS/BuddyGateway"), str(app / "Contents/Resources/buddy-core")}
    if gui_only:
        names = {str(app / "Contents/MacOS/BuddyGateway")}
    lines = sp.check_output(["ps", "-axww", "-o", "pid=,comm="], text=True).splitlines()
    return {int(parts[0]) for line in lines if len(parts := line.split(None, 1)) == 2 and parts[1] in names}


def stop(app):
    # Address only the running copy at this exact path.
    gui = processes(app, gui_only=True)
    if len(gui) != 1:
        raise RuntimeError("未找到唯一的应用进程，停止替换")
    pid = gui.pop()
    script = f'ObjC.import("AppKit"); $.NSRunningApplication.runningApplicationWithProcessIdentifier({pid}).terminate'
    sp.run(["osascript", "-l", "JavaScript", "-e", script], check=True, timeout=20)
    for _ in range(100):
        if not processes(app):
            return
        time.sleep(.1)
    raise RuntimeError("旧进程尚未退出，停止替换")


def wait_ready(data, alive):
    for _ in range(60):
        if not alive():
            break
        try:
            raw = sp.check_output(["curl", "-q", "-fs", "--max-time", "1", "--noproxy", "*",
                                   "--unix-socket", data / "admin.sock", "http://localhost/admin/status"])
            status = json.loads(raw)
            if status.get("running") and not status.get("usageWarning"):
                return
        except (sp.CalledProcessError, ValueError):
            pass
        time.sleep(.2)
    raise RuntimeError("内核健康检查未通过")


def smoke(app):
    # macOS Unix socket paths are limited to 104 bytes.
    with tempfile.TemporaryDirectory(dir="/private/tmp") as directory:
        data = Path(directory)
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            port = sock.getsockname()[1]
        (data / "config.json").write_text(json.dumps(
            dict(host="127.0.0.1", port=port, requireApiKey=True)))
        with sp.Popen([app / "Contents/Resources/buddy-core", "--data-dir", data],
                      stdout=sp.DEVNULL) as proc:
            try:
                wait_ready(data, lambda: proc.poll() is None)
            finally:
                proc.terminate()
                try:
                    proc.wait(timeout=10)
                except sp.TimeoutExpired:
                    proc.kill()
                    raise
            if proc.returncode:
                raise RuntimeError("测试内核未正常退出")


def install(build, target):
    if target.is_symlink():
        raise RuntimeError("不能覆盖应用符号链接")
    if target.exists():
        verify(target)
    # Keep both renames on the same volume, including external disks.
    parent = build.parent if build.stat().st_dev == target.parent.stat().st_dev else target.parent
    stage = Path(tempfile.mkdtemp(prefix=".BuddyGateway-install.", dir=parent))
    old, new = stage / "previous.bundle", stage / target.name
    restart = committed = False
    try:
        sp.run(["ditto", "--norsrc", build, new], check=True)
        verify(new, strict=True)
        smoke(new)
        restart = bool(processes(target))
        if restart:
            if not (target.parent / "BuddyGatewayData/admin.sock").is_socket():
                raise RuntimeError("请先退出使用自定义数据目录的应用再升级")
            stop(target)
        try:
            if target.exists():
                target.rename(old)
            new.rename(target)
            verify(target)
            sp.run(["diff", "-qr", build, target], check=True)
            if restart:
                sp.run(["open", "-n", "-g", target], check=True)
                for _ in range(50):
                    if processes(target):
                        break
                    time.sleep(.2)
                wait_ready(target.parent / "BuddyGatewayData", lambda: bool(processes(target)))
            committed = True
        except BaseException:
            if not new.exists() and target.exists():
                if processes(target):
                    stop(target)
                target.rename(new)
            if old.exists():
                old.rename(target)
            if restart:
                sp.run(["open", "-n", "-g", target], check=True)
            raise
    finally:
        if old.exists() and not committed:
            print(f"自动恢复未完成，旧应用保留在 {old}", file=sys.stderr)
        else:
            shutil.rmtree(stage)


if __name__ == "__main__":
    install(Path(sys.argv[1]), Path(sys.argv[2]))
