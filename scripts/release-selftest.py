#!/usr/bin/env python3
"""Self-tests for release hardening (clean-clone safe and dirty-tree safe).

Usage:
    python3 -Bu scripts/release-selftest.py

Never touches the formal App, formal data, local formal release directory,
real GitHub releases, or the source repository's git history. Every fixture
repository lives under a temporary directory and is removed afterwards.

Tests:
  A  Fingerprint stability (clean checkout vs ignored __pycache__/.DS_Store,
     tracked build-input edits, untracked source inputs).
  B  Successful `release.sh --dry-run` isolation: sentinel formal release files
     and fake formal App/data keep bytes & mtimes; BUDDY_RELEASE_DIR ignored;
     source tree (including macos/.build and __pycache__) unchanged; overlap
     paths rejected.
  B2 Failed `release.sh --dry-run` also leaves sentinel outputs and data intact.
  B3 Source-cache write guard: a dry-run that writes into macos/.build is aborted.
  C  Build-report / HEAD / fingerprint / dirty locking via build_inputs.py.
  D  Dynamic release notes from VERSION + CHANGELOG (simulated v9.8.7) and
     draft/public metadata validation mutations.
  E  Publish gate: only a complete, digest-matching draft is made public;
     wrong same-named file keeps the draft; post-publish download mismatch fails.
  F  Old-commit build rejected by build lock.
  F2 Real end-to-end `release.sh --publish` integration tests in temporary repos
     using a local bare remote and mock installer/packager/gh/go/swift commands:
       - control run (no tampering) succeeds and performs install/tag/push/release;
       - tampering AFTER packaging/smoke and BEFORE install (HEAD switch, tracked
         edit, untracked file, ignored cache file) aborts before install-app.py,
         tag, push and release creation;
       - tampering DURING install is caught before tag/push/release creation;
       - swift test is invoked with --scratch-path outside the source tree.
"""
from __future__ import annotations

import hashlib
import json
import os
import plistlib
import shutil
import stat
import subprocess as sp
import sys
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "scripts"))
sys.dont_write_bytecode = True
from lib import fingerprint as fp  # noqa: E402
from lib import release_utils as ru  # noqa: E402
from lib import build_inputs as bi  # noqa: E402
from lib import publish_gate as pg  # noqa: E402

GIT_IDENT_ENV = {
    "GIT_AUTHOR_NAME": "Selftest",
    "GIT_AUTHOR_EMAIL": "selftest@example.invalid",
    "GIT_COMMITTER_NAME": "Selftest",
    "GIT_COMMITTER_EMAIL": "selftest@example.invalid",
    "GIT_CONFIG_NOSYSTEM": "1",
}


def sha(p: Path) -> str:
    return hashlib.sha256(p.read_bytes()).hexdigest()


def run_git(repo: Path, *args: str) -> str:
    return sp.check_output(
        ["git", "-C", str(repo), *args],
        text=True, env={**os.environ, **GIT_IDENT_ENV},
    ).strip()


def commit_fixture(repo: Path, message: str) -> str:
    """Create a commit in a disposable fixture repo on every call.

    Uses `git add -A` + `git commit --allow-empty` so it works identically in a
    clean fresh clone (nothing to commit) and in a dirty working tree.
    Returns the new HEAD SHA.
    """
    run_git(repo, "add", "-A")
    run_git(repo, "-c", "user.name=Selftest", "-c", "user.email=selftest@example.invalid",
            "commit", "--allow-empty", "-q", "-m", message)
    return run_git(repo, "rev-parse", "HEAD")


def assert_source_clean(repo: Path) -> None:
    status = run_git(repo, "status", "--porcelain")
    assert not status, f"source repository working tree is not clean after tests:\n{status}"


def copy_worktree(dst: Path) -> None:
    """Copy the working repository (.git + files, without heavy build caches)."""
    shutil.copytree(
        ROOT, dst, symlinks=True,
        ignore=shutil.ignore_patterns(".build", "__pycache__", ".DS_Store", "*.pyc"),
    )


def source_tree_snapshot(root: Path) -> str:
    items = []
    for base, dirs, files in os.walk(root):
        rel_base = Path(base).relative_to(root)
        dirs[:] = [d for d in dirs if not (rel_base == Path(".") and d == ".git")]
        for d in dirs:
            items.append((str(rel_base / d), "dir"))
        for f in files:
            p = Path(base) / f
            st = p.lstat()
            items.append((str(rel_base / f), f"{st.st_size}:{st.st_mtime_ns}:{int(p.is_symlink())}"))
    items.sort()
    return hashlib.sha256(repr(items).encode()).hexdigest()


def test_fingerprint() -> None:
    print("[A] Fingerprint deterministic across clean checkout and ignored caches", flush=True)
    with tempfile.TemporaryDirectory(prefix="bg-rfp-", dir="/private/tmp") as tmp:
        repo = Path(tmp) / "repo"
        copy_worktree(repo)
        # Commit into the fixture if dirty so clean-vs-cached compares same commit
        commit_fixture(repo, "fixture baseline")
        clean = fp.fingerprint(repo)

        (repo / "scripts" / "__pycache__").mkdir(exist_ok=True)
        (repo / "scripts" / "__pycache__" / "x.cpython-314.pyc").write_bytes(b"cache")
        (repo / "core" / ".DS_Store").write_bytes(b"ds")
        cached = fp.fingerprint(repo)
        assert clean == cached, (clean, cached)

        before = fp.fingerprint(ROOT)
        cache_dir = ROOT / "scripts" / "__pycache__"
        cache_dir.mkdir(exist_ok=True)
        probe_pyc = cache_dir / "release-selftest-probe.cpython-314.pyc"
        probe_pyc.write_bytes(b"cache")
        try:
            assert fp.fingerprint(ROOT) == before
        finally:
            probe_pyc.unlink(missing_ok=True)
            try:
                cache_dir.rmdir()
            except OSError:
                pass

        probe = repo / "scripts" / "build-app.sh"
        saved = probe.read_bytes()
        probe.write_bytes(saved + b"\n# fingerprint probe\n")
        assert fp.fingerprint(repo) != clean
        probe.write_bytes(saved)
        assert fp.fingerprint(repo) == clean

        readme = repo / "README.md"
        saved_readme = readme.read_bytes()
        readme.write_bytes(saved_readme + b"\n")
        assert fp.fingerprint(repo) == clean  # docs are not build inputs
        readme.write_bytes(saved_readme)

        (repo / "scripts" / "new-tool.sh").write_text("#!/bin/sh\n")
        assert fp.fingerprint(repo) != clean
        (repo / "scripts" / "new-tool.sh").unlink()
        assert fp.fingerprint(repo) == clean
    print("  clean==cached; build-input edits and new source detected; docs ignored: OK", flush=True)


def _copy_release_dir_marker(d: Path, version: str = "9.8.7") -> dict:
    d.mkdir(parents=True, exist_ok=True)
    sentinel = {
        f"BuddyGateway-v{version}-macOS-arm64.dmg": b"sentinel-dmg",
        f"BuddyGateway-v{version}-macOS-arm64.zip": b"sentinel-zip",
        "SHA256SUMS.txt": b"sentinel-sums",
        "verify-report.json": b'{"keep":true}',
    }
    info = {}
    for n, b in sentinel.items():
        p = d / n
        p.write_bytes(b)
        os.utime(p, (1700000000, 1700000000))
        info[n] = (sha(p), p.stat().st_mtime)
    return info


def _assert_markers_unchanged(d: Path, before: dict) -> None:
    for n, (digest, mtime) in before.items():
        p = d / n
        assert sha(p) == digest and abs(p.stat().st_mtime - mtime) < 0.001, f"{n} changed"


def test_dryrun_isolation() -> None:
    print("[B] dry-run isolation: sentinel untouched, source incl. ignored files unchanged, overlap rejected", flush=True)
    with tempfile.TemporaryDirectory(prefix="bg-rdry-", dir="/private/tmp") as tmp:
        tmp = Path(tmp)
        fake_rel = tmp / "Downloads" / "BuddyGateway-Releases" / "9.8.7"
        before = _copy_release_dir_marker(fake_rel)

        fake_app_dir = tmp / "APP"
        (fake_app_dir / "BuddyGateway.app" / "Contents").mkdir(parents=True)
        (fake_app_dir / "BuddyGateway.app" / "Contents" / "marker").write_bytes(b"formal-app-marker")
        (fake_app_dir / "BuddyGatewayData").mkdir()
        (fake_app_dir / "BuddyGatewayData" / "config.json").write_bytes(b'{"sentinel":true}')

        repo = tmp / "repo"
        copy_worktree(repo)
        (repo / "VERSION").write_text("9.8.7\n")
        rd = (repo / "README.md").read_text()
        (repo / "README.md").write_text(rd.replace("v1.2.0", "v9.8.7"))
        (repo / "CHANGELOG.md").write_text("# Changelog\n\n## [9.8.7] - 2027-01-01\n\n- 模拟下一版条目\n")
        # Pre-populate ignored cache directory to verify it is NOT touched by dry-run
        # (use a scratch copy of tiny placeholder files; real cache lives outside).
        mbuild = repo / "macos" / ".build"
        mbuild.mkdir(parents=True, exist_ok=True)
        (mbuild / "sentinel-ignore.cache").write_bytes(b"cached-build-data")

        snap_before = source_tree_snapshot(repo)
        assert sha(mbuild / "sentinel-ignore.cache") == hashlib.sha256(b"cached-build-data").hexdigest()

        r = sp.run(["bash", str(repo / "scripts" / "release.sh"), "--dry-run"], capture_output=True, text=True,
                   env={**os.environ, "BUDDY_RELEASE_DIR": str(fake_rel), "BUDDY_APP_OUT": str(fake_app_dir),
                        "PYTHONDONTWRITEBYTECODE": "1"}, timeout=900)
        if r.returncode != 0:
            print(r.stdout[-1500:]); print(r.stderr[-1500:])
            raise AssertionError("dry-run failed")

        assert "DRY_RUN_OK" in r.stdout
        assert "SOURCE_TREE_SNAPSHOT_MATCH=1" in r.stdout
        _assert_markers_unchanged(fake_rel, before)
        assert (fake_app_dir / "BuddyGateway.app/Contents/marker").read_bytes() == b"formal-app-marker"
        assert (fake_app_dir / "BuddyGatewayData/config.json").read_bytes() == b'{"sentinel":true}'
        assert source_tree_snapshot(repo) == snap_before, "source tree (incl. ignored files) changed during dry-run"
        assert (mbuild / "sentinel-ignore.cache").read_bytes() == b"cached-build-data"
        # No stray SwiftPM scratch in macos/.build or python caches written by our scripts
        assert not (repo / "scripts" / "__pycache__").exists()
        assert not list(Path.home().glob("Library/Developer/Xcode/DerivedData/BuddyGateway*"))

        for bad in (ROOT / "dist-x", ROOT, fake_app_dir / "BuddyGatewayData" / "out",
                    Path.home() / "Library/Application Support/BuddyGateway" / "out"):
            try:
                ru.ensure_isolated_dir(bad, root=ROOT, build_dir="/tmp/build-x",
                                       protected=[fake_app_dir / "BuddyGatewayData",
                                                  Path.home() / "Library/Application Support/BuddyGateway"])
                raise AssertionError(f"overlap not rejected: {bad}")
            except ValueError:
                pass
    print("  sentinel release files, formal data, ignored caches and source tree untouched: OK", flush=True)


def test_dryrun_failure_does_not_touch_outputs() -> None:
    print("[B2] failed dry-run: sentinel output dir and formal-like app/data still untouched", flush=True)
    with tempfile.TemporaryDirectory(prefix="bg-rdryfail-", dir="/private/tmp") as tmp:
        tmp = Path(tmp)
        rel = tmp / "formal-release"; rel.mkdir()
        before = _copy_release_dir_marker(rel)
        appout = tmp / "APP"; (appout / "BuddyGatewayData").mkdir(parents=True)
        (appout / "BuddyGatewayData" / "keep").write_bytes(b"keep")
        repo = tmp / "repo"; copy_worktree(repo)
        (repo / "VERSION").write_text("0.0.0-fail\n")
        snap_before = source_tree_snapshot(repo)
        r = sp.run(["bash", str(repo / "scripts" / "release.sh"), "--dry-run"], capture_output=True, text=True,
                   env={**os.environ, "BUDDY_RELEASE_DIR": str(rel), "BUDDY_APP_OUT": str(appout),
                        "PYTHONDONTWRITEBYTECODE": "1"}, timeout=300)
        assert r.returncode != 0 and "DRY_RUN_OK" not in r.stdout
        _assert_markers_unchanged(rel, before)
        assert (appout / "BuddyGatewayData" / "keep").read_bytes() == b"keep"
        assert source_tree_snapshot(repo) == snap_before
    print("  failed dry-run rc!=0 and sentinel/source tree untouched: OK", flush=True)


def test_dryrun_rejects_cache_writes_to_source_tree() -> None:
    print("[B3] dry-run rejects Swift/build cache writes into the source tree (macos/.build)", flush=True)
    with tempfile.TemporaryDirectory(prefix="bg-rdrycache-", dir="/private/tmp") as tmp:
        tmp = Path(tmp)
        repo = tmp / "repo"; copy_worktree(repo)
        rel = tmp / "rel"; rel.mkdir()
        _copy_release_dir_marker(rel)

        stub_build = "#!/usr/bin/env bash\nset -euo pipefail\nexport PYTHONDONTWRITEBYTECODE=1\nROOT=\"$(cd \"$(dirname \"$0\")/..\" && pwd)\"\nVERSION=\"$(tr -d '[:space:]' < \"$ROOT/VERSION\")\"\nBUILD_DIR=\"$BUDDY_BUILD_DIR\"\nAPP=\"$BUILD_DIR/BuddyGateway.app\"\nmkdir -p \"$APP/Contents/MacOS\" \"$APP/Contents/Resources\"\nCOMMIT=\"$(git -C \"$ROOT\" rev-parse HEAD)\"\nFP=\"$(python3 -B \"$ROOT/scripts/lib/fingerprint.py\" --fingerprint)\"\nREV=\"$(git -C \"$ROOT\" rev-parse --short HEAD) \u00b7 ${FP}\"\npython3 -B - \"$APP\" \"$VERSION\" \"$REV\" <<'PL'\nimport plistlib, sys\nfrom pathlib import Path\napp, ver, rev = sys.argv[1:4]\nplistlib.dump({\"CFBundleName\": \"BuddyGateway\", \"CFBundleIdentifier\": \"com.hdc.buddygateway\",\n               \"CFBundleShortVersionString\": ver, \"CFBundleVersion\": \"20270101000002\",\n               \"SourceRevision\": rev, \"BuildTime\": \"2027-01-01 08:00 UTC\", \"LSMinimumSystemVersion\": \"14.0\"},\n              open(Path(app)/\"Contents/Info.plist\", \"wb\"))\nPL\npython3 -B - \"$BUILD_DIR/build-report.json\" \"$VERSION\" \"$COMMIT\" \"$REV\" \"$FP\" <<'PYR'\nimport json, sys\nfrom pathlib import Path\nout, ver, commit, rev, fp = sys.argv[1:6]\nPath(out).write_text(json.dumps({\"version\": ver, \"build\": \"20270101000002\", \"sourceRevision\": rev,\n                                \"commit\": commit, \"dirty\": False, \"fingerprint\": fp}))\nPYR\nprintf '#!/usr/bin/env python3\\n' > \"$APP/Contents/Resources/buddy-core\"\ncat \"$MOCK_CORE_SRC\" >> \"$APP/Contents/Resources/buddy-core\"\nchmod +x \"$APP/Contents/Resources/buddy-core\"\necho \"$APP\" > \"$BUILD_DIR/last-build.path\"\n"

        stub_pkg = "\n".join([
            "#!/usr/bin/env bash", "set -euo pipefail",
            f'mkdir -p "{repo}/macos/.build"',
            f'echo polluted > "{repo}/macos/.build/polluted"',
            'OUT="$BUDDY_RELEASE_DIR"', 'mkdir -p "$OUT"',
            'VER="$(cat VERSION | tr -d "[:space:]")"',
            'echo dmg > "$OUT/BuddyGateway-v${VER}-macOS-arm64.dmg"',
            'echo zip > "$OUT/BuddyGateway-v${VER}-macOS-arm64.zip"',
            '(cd "$OUT" && shasum -a 256 *.dmg *.zip > SHA256SUMS.txt)',
        ]) + "\n"

        stub_verify = "\n".join([
            "#!/usr/bin/env python3", "import sys", "from pathlib import Path",
            'rel = sys.argv[sys.argv.index("--release-dir") + 1]',
            'Path(rel, "verify-report.json").write_text(' + repr(json.dumps({"ok": True, "problems": []})) + ')',
        ]) + "\n"

        for name, body in (("build-app.sh", stub_build), ("package-release.sh", stub_pkg), ("verify-release.py", stub_verify)):
            script_path = repo / "scripts" / name
            script_path.write_text(body)
            script_path.chmod(0o755)

        core_src = tmp / "mock_core.py"; core_src.write_text(MOCK_BUDDY_CORE)
        commit_fixture(repo, "fixture: clean dry-run stubs")
        assert run_git(repo, "status", "--porcelain") == ""

        r = sp.run(["bash", str(repo / "scripts" / "release.sh"), "--dry-run"],
                   capture_output=True, text=True,
                   env={**os.environ, "MOCK_CORE_SRC": str(core_src),
                        "BUDDY_RELEASE_DIR": str(rel), "BUDDY_APP_OUT": str(tmp / "appout")},
                   timeout=180)
        combined = r.stdout + r.stderr
        assert r.returncode != 0, "dry-run accepted pollution of macos/.build"
        assert (repo / "macos" / ".build" / "polluted").exists(), "fixture did not write pollution"
        assert "源码目录文件（含忽略文件/缓存）在测试/构建/打包过程中发生变化" in combined, combined[-1200:]
        assert "DRY_RUN_OK" not in r.stdout
    print("  cache write into macos/.build caught by source snapshot guard and dry-run rejected: OK", flush=True)

def test_build_locking() -> None:
    print("[C] Build report is locked to current HEAD + clean tree + fingerprint", flush=True)
    with tempfile.TemporaryDirectory(prefix="bg-rlock-", dir="/private/tmp") as tmp:
        repo = Path(tmp) / "repo"; copy_worktree(repo)
        # Always create a commit (works on clean clone with zero changes).
        head = commit_fixture(repo, "fixture: baseline commit")
        short = head[:7]
        app = Path(tmp) / "Fake.app"; (app / "Contents").mkdir(parents=True)
        plistlib.dump({"CFBundleShortVersionString": "1.2.0", "CFBundleVersion": "B1",
                       "SourceRevision": f"{short} · {fp.fingerprint(repo)}"}, open(app / "Contents/Info.plist", "wb"))
        rep = {"version": "1.2.0", "build": "B1", "sourceRevision": f"{short} · {fp.fingerprint(repo)}",
               "commit": head, "dirty": False, "fingerprint": fp.fingerprint(repo)}
        rp = Path(tmp) / "report.json"
        rp.write_text(json.dumps(rep))
        out = bi.check_build_report(rp, app, "1.2.0", expect_clean_commit=head, root=repo)
        assert out["commit"] == head

        # Old commit in report must be rejected (even with current fingerprint).
        old = run_git(repo, "rev-parse", "HEAD")
        old_rep = dict(rep, commit="0000000000000000000000000000000000000000")
        rp.write_text(json.dumps(old_rep))
        try:
            bi.check_build_report(rp, app, "1.2.0", expect_clean_commit=old, root=repo)
            raise AssertionError("old commit in report accepted")
        except SystemExit:
            pass

        # Expected commit mismatch rejected
        try:
            bi.check_build_report(rp, app, "1.2.0", expect_clean_commit="deadbeef", root=repo)
            raise AssertionError("wrong expected commit accepted")
        except SystemExit:
            pass

        # Dirty report rejected for publish, allowed only when allow_dirty (dry-run)
        dirty = dict(rep, dirty=True); rp.write_text(json.dumps(dirty))
        try:
            bi.check_build_report(rp, app, "1.2.0", expect_clean_commit=head, root=repo)
            raise AssertionError("dirty report accepted in publish mode")
        except SystemExit:
            pass
        bi.check_build_report(rp, app, "1.2.0", expect_clean_commit=head, allow_dirty=True, root=repo)

        # Fingerprint mismatch rejected
        rp.write_text(json.dumps(dict(rep, fingerprint="0000000000")))
        try:
            bi.check_build_report(rp, app, "1.2.0", expect_clean_commit=head, root=repo)
            raise AssertionError("fingerprint mismatch accepted")
        except SystemExit:
            pass

        # Dirty tracked source after build rejected
        rp.write_text(json.dumps(rep)); (repo / "README.md").write_text("changed\n")
        try:
            bi.check_build_report(rp, app, "1.2.0", expect_clean_commit=head, root=repo)
            raise AssertionError("dirty tree accepted")
        except SystemExit:
            pass
    print("  HEAD/clean/fingerprint/dirty checks all behave as required: OK", flush=True)


def test_dynamic_notes_and_metadata() -> None:
    print("[D] Dynamic release notes for simulated next version (v9.8.7)", flush=True)
    with tempfile.TemporaryDirectory(prefix="bg-rnotes-", dir="/private/tmp") as tmp:
        cl = Path(tmp) / "CHANGELOG.md"
        cl.write_text("# Changelog\n\n## [9.8.7] - 2027-01-01\n\n### 新增\n\n- 模拟下一版条目\n\n## [1.2.0]\n\n- old\n")
        notes = ru.render_release_notes("9.8.7", cl)
        assert notes.startswith("**BuddyGateway v9.8.7**")
        assert "模拟下一版条目" in notes and "- old" not in notes
        assert "v9.8.7/BuddyGateway-v9.8.7-macOS-arm64.dmg" in notes
        assert "v1.2.0" not in notes
        tag = "v9.8.7"
        names = ru.expected_asset_names(tag)
        assert names == ["BuddyGateway-v9.8.7-macOS-arm64.dmg", "BuddyGateway-v9.8.7-macOS-arm64.zip", "SHA256SUMS.txt"]
        base = {"tagName": tag, "isDraft": True, "targetCommitish": "abc123", "isPrerelease": False,
                "assets": [{"name": n, "state": "uploaded", "size": 100 + i, "digest": "sha256:" + f"{i}"*64}
                           for i, n in enumerate(names)]}
        sha_map = {n: f"{i}"*64 for i, n in enumerate(names)}
        sizes = {n: 100 + i for i, n in enumerate(names)}
        assert ru.verify_asset_metadata(base, tag=tag, expected_target="abc123", expected_sha=sha_map, expected_sizes=sizes, expect_draft=True) == []
        for mutate in ("target", "state", "state_none", "size", "digest", "missing", "extra"):
            b = json.loads(json.dumps(base))
            if mutate == "target": b["targetCommitish"] = "deadbeef"
            if mutate == "state": b["assets"][0]["state"] = "starter"
            if mutate == "state_none": b["assets"][0].pop("state")
            if mutate == "size": b["assets"][1]["size"] = 1
            if mutate == "digest": b["assets"][2]["digest"] = "sha256:" + "f"*64
            if mutate == "missing": b["assets"].pop()
            if mutate == "extra": b["assets"].append({"name": "evil.bin", "state": "uploaded", "size": 1, "digest": "sha256:" + "e"*64})
            assert ru.verify_asset_metadata(b, tag=tag, expected_target="abc123", expected_sha=sha_map, expected_sizes=sizes, expect_draft=True), mutate
    print("  notes/title/assets generated from version; 7 metadata mutations rejected: OK", flush=True)


def test_publish_gate() -> None:
    print("[E] Publish gate: only complete, digest-matching draft is published; wrong same-name file keeps draft", flush=True)
    with tempfile.TemporaryDirectory(prefix="bg-rgate-", dir="/private/tmp") as tmp:
        tmp = Path(tmp); tag = "v9.8.7"; commit = "abc123"
        names = ru.expected_asset_names(tag)
        rel = tmp / "rel"; rel.mkdir()
        bodies = {"BuddyGateway-v9.8.7-macOS-arm64.dmg": b"dmg-bytes",
                  "BuddyGateway-v9.8.7-macOS-arm64.zip": b"zip-bytes",
                  "SHA256SUMS.txt": b"sums"}
        sha_map = {}
        for n, b in bodies.items():
            (rel / n).write_bytes(b)
            sha_map[n] = hashlib.sha256(b).hexdigest()
        notes = tmp / "notes.md"; note_text = "**BuddyGateway v9.8.7**\n\n正文\n"
        notes.write_text(note_text)
        good = {"name": f"BuddyGateway {tag}", "tagName": tag, "isDraft": True, "isPrerelease": False,
                "targetCommitish": commit, "body": note_text,
                "assets": [{"name": n, "state": "uploaded", "size": len(bodies[n]), "digest": "sha256:" + sha_map[n]} for n in names]}
        edits = []
        def edit(t, title, nf): edits.append((t, title))
        pg.gate_and_publish(tag=tag, release_dir=rel, commit=commit, notes_file=notes,
                            gh_view=lambda t: json.loads(json.dumps(good)), gh_edit=edit)
        assert edits == [(tag, f"BuddyGateway {tag}")]
        bad = json.loads(json.dumps(good)); bad["assets"][0]["digest"] = "sha256:" + "0"*64
        edits.clear()
        try:
            pg.gate_and_publish(tag=tag, release_dir=rel, commit=commit, notes_file=notes, gh_view=lambda t: bad, gh_edit=edit)
            raise AssertionError("wrong digest draft was published")
        except pg.PublishGateError as e:
            assert "草稿核验失败" in str(e)
        assert edits == []
        for mutation in ("state", "body", "target"):
            b = json.loads(json.dumps(good))
            if mutation == "state": b["assets"][0]["state"] = "starter"
            if mutation == "body": b["body"] = "wrong"
            if mutation == "target": b["targetCommitish"] = "other"
            assert pg.draft_problems(b, tag=tag, release_dir=rel, commit=commit, notes_file=notes)
        pub = json.loads(json.dumps(good)); pub["isDraft"] = False; pub["url"] = "https://example.invalid/r"
        assert pg.public_problems(pub, tag, tag=tag, release_dir=rel, commit=commit, downloads=dict(bodies)) == []
        bad_dl = dict(bodies); bad_dl[names[0]] = b"tampered"
        assert pg.public_problems(pub, tag, tag=tag, release_dir=rel, commit=commit, downloads=bad_dl)
        assert pg.public_problems(pub, "v9.8.6", tag=tag, release_dir=rel, commit=commit, downloads=dict(bodies))
    print("  draft gate publishes only complete metadata; wrong same-name file keeps draft: OK", flush=True)


def test_stale_build_rejected() -> None:
    """Old-commit build is rejected by build lock (no trivial `or True` assertions)."""
    print("[F] Stale commit/fingerprint rejected by build lock", flush=True)
    with tempfile.TemporaryDirectory(prefix="bg-rstale-", dir="/private/tmp") as tmp:
        tmp = Path(tmp)
        repo = tmp / "repo"; copy_worktree(repo)
        old_head = commit_fixture(repo, "fixture: old base commit")
        (repo / "scripts" / "build-app.sh").write_bytes(
            (repo / "scripts" / "build-app.sh").read_bytes() + b"\n# advance commit fixture\n"
        )
        new_head = commit_fixture(repo, "fixture: advance HEAD")
        assert old_head != new_head

        app = tmp / "Old.app"; (app / "Contents").mkdir(parents=True)
        plistlib.dump({"CFBundleShortVersionString": "1.2.0", "CFBundleVersion": "BOLD",
                       "SourceRevision": f"{old_head[:7]} · stalefp"}, open(app / "Contents/Info.plist", "wb"))
        rep = {"version": "1.2.0", "build": "BOLD", "sourceRevision": f"{old_head[:7]} · stalefp",
               "commit": old_head, "dirty": False, "fingerprint": "0000000000"}
        rp = tmp / "build-report.json"; rp.write_text(json.dumps(rep))

        # 1. Report from old commit must be rejected for current HEAD.
        try:
            bi.check_build_report(rp, app, "1.2.0", expect_clean_commit=new_head, root=repo)
            raise AssertionError("stale old-commit build accepted")
        except SystemExit:
            pass

        # 2. Even if report commit is updated to new HEAD, wrong fingerprint is rejected.
        app_hash = fp.fingerprint(repo)
        (app / "Contents/Info.plist").write_bytes(b"")
        plistlib.dump({"CFBundleShortVersionString": "1.2.0", "CFBundleVersion": "BOLD",
                       "SourceRevision": f"{new_head[:7]} · {app_hash}"}, open(app / "Contents/Info.plist", "wb"))
        rp.write_text(json.dumps({**rep, "commit": new_head, "sourceRevision": f"{new_head[:7]} · {app_hash}", "fingerprint": "0000000000"}))
        try:
            bi.check_build_report(rp, app, "1.2.0", expect_clean_commit=new_head, root=repo)
            raise AssertionError("mismatched fingerprint accepted")
        except SystemExit:
            pass

        # 3. Matching commit AND fingerprint IS accepted (positive control).
        rp.write_text(json.dumps({**rep, "commit": new_head, "sourceRevision": f"{new_head[:7]} · {app_hash}", "fingerprint": app_hash}))
        ok = bi.check_build_report(rp, app, "1.2.0", expect_clean_commit=new_head, root=repo)
        assert ok["commit"] == new_head and ok["fingerprint"] == app_hash
    print("  old commit and bad fingerprint rejected; matching build accepted: OK", flush=True)


# ---------------------------------------------------------------------------
# Real integration harness for `release.sh --publish` in a disposable repo
# ---------------------------------------------------------------------------

MOCK_BUDDY_CORE = r'''#!/usr/bin/env python3
import json, os, socketserver, socket, subprocess, sys, threading, http.server
from pathlib import Path

args = sys.argv[1:]
data = Path(args[args.index("--data-dir") + 1])
sock = Path(args[args.index("--socket") + 1])
cfg = json.loads((data / "config.json").read_text())
port = int(cfg["port"])

class UnixHTTP(socketserver.UnixStreamServer):
    pass

class AdminHandler(http.server.BaseHTTPRequestHandler):
    def log_message(self, *a): pass
    def do_GET(self):
        body = json.dumps({"running": True, "usageWarning": None, "lastError": "", "config": {"port": port}}).encode()
        self.send_response(200); self.send_header("Content-Type", "application/json"); self.send_header("Content-Length", str(len(body))); self.end_headers(); self.wfile.write(body)

class HealthHandler(http.server.BaseHTTPRequestHandler):
    def log_message(self, *a): pass
    def do_GET(self):
        body = json.dumps({"status": "ok", "channels": ["/workbuddy/health", "/workbuddy-ai/health", "/qwenwork/health", "/qwenwork-intl/health"]}).encode()
        self.send_response(200); self.send_header("Content-Type", "application/json"); self.send_header("Content-Length", str(len(body))); self.end_headers(); self.wfile.write(body)

us = UnixHTTP(str(sock), AdminHandler)
s1 = threading.Thread(target=us.serve_forever, daemon=True); s1.start()
hs = http.server.ThreadingHTTPServer(("127.0.0.1", port), HealthHandler)
s2 = threading.Thread(target=hs.serve_forever, daemon=True); s2.start()

# Optional fault injection AFTER packaging, during smoke (BEFORE install)
mode = os.environ.get("FIXTURE_TAMPER_MODE", "")
repo = os.environ.get("FIXTURE_REPO", "")
def git(*a):
    env = dict(os.environ, GIT_AUTHOR_NAME="Selftest", GIT_AUTHOR_EMAIL="selftest@example.invalid",
               GIT_COMMITTER_NAME="Selftest", GIT_COMMITTER_EMAIL="selftest@example.invalid")
    subprocess.run(["git", "-C", repo, *a], check=True, env=env)
if mode == "head_switch":
    git("commit", "--allow-empty", "-q", "-m", "tamper: switch HEAD")
elif mode == "dirty_tracked":
    with open(os.path.join(repo, "README.md"), "a") as f: f.write("\n<!-- tamper -->\n")
elif mode == "untracked_file":
    with open(os.path.join(repo, "tamper-untracked.txt"), "w") as f: f.write("tamper")
elif mode == "ignored_cache":
    os.makedirs(os.path.join(repo, "macos", ".build"), exist_ok=True)
    with open(os.path.join(repo, "macos", ".build", "tamper.cache"), "w") as f: f.write("tamper")

import signal
signal.signal(signal.SIGTERM, lambda *a: sys.exit(0))
while True:
    import time; time.sleep(1)
'''

STUB_BUILD_APP = r'''#!/usr/bin/env bash
set -euo pipefail
# Only --build-only is used by release.sh; never installs anywhere.
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
VERSION="$(tr -d '[:space:]' < "$ROOT/VERSION")"
BUILD_DIR="${BUDDY_BUILD_DIR:?}"
APP="$BUILD_DIR/BuddyGateway.app"
mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources"
COMMIT="$(git -C "$ROOT" rev-parse HEAD)"
FP="$(python3 -B "$ROOT/scripts/lib/fingerprint.py" --fingerprint)"
REV="$(git -C "$ROOT" rev-parse --short HEAD) · ${FP}"
BUILD_NO="20270101000001"
cat > "$APP/Contents/MacOS/BuddyGateway" <<'BIN'
#!/bin/sh
echo mock-app
BIN
chmod +x "$APP/Contents/MacOS/BuddyGateway"
python3 -B - "$APP" "$VERSION" "$BUILD_NO" "$REV" <<'PL'
import plistlib, sys
from pathlib import Path
app, ver, build, rev = sys.argv[1:5]
plistlib.dump({"CFBundleName": "BuddyGateway", "CFBundleIdentifier": "com.hdc.buddygateway",
               "CFBundleShortVersionString": ver, "CFBundleVersion": build,
               "SourceRevision": rev, "BuildTime": "2027-01-01 08:00 UTC",
               "LSMinimumSystemVersion": "14.0"}, open(Path(app)/"Contents/Info.plist", "wb"))
PL
python3 -B - "$APP" "$BUILD_DIR/build-report.json" "$VERSION" "$BUILD_NO" "$COMMIT" "$REV" "$FP" <<'PY'
import json, sys
from pathlib import Path
app, out, version, build, commit, rev, digest = sys.argv[1:8]
Path(out).write_text(json.dumps({
    "version": version, "build": build, "sourceRevision": rev,
    "commit": commit, "dirty": False, "fingerprint": digest,
    "buildTime": "2027-01-01 08:00 UTC", "minimumSystemVersion": "14.0",
}))
PY
echo "$APP" > "$BUILD_DIR/last-build.path"
printf '#!/usr/bin/env python3\n' > "$APP/Contents/Resources/buddy-core"
cat "${MOCK_CORE_SRC:?}" >> "$APP/Contents/Resources/buddy-core"
chmod +x "$APP/Contents/Resources/buddy-core"
echo "STUB_BUILD_ONLY_OK"
'''

STUB_INSTALL = r'''#!/usr/bin/env python3
import os, subprocess, sys
from pathlib import Path
log = Path(os.environ["FIXTURE_CALL_LOG"])
with open(log, "a") as f:
    f.write("install:" + " ".join(sys.argv[1:]) + "\n")
mode = os.environ.get("FIXTURE_TAMPER_MODE", "")
repo = os.environ.get("FIXTURE_REPO", "")
if mode == "tamper_during_install":
    env = dict(os.environ, GIT_AUTHOR_NAME="Selftest", GIT_AUTHOR_EMAIL="selftest@example.invalid",
               GIT_COMMITTER_NAME="Selftest", GIT_COMMITTER_EMAIL="selftest@example.invalid")
    subprocess.run(["git", "-C", repo, "commit", "--allow-empty", "-q", "-m", "tamper: during install"], check=True, env=env)
sys.exit(0)
'''

STUB_PACKAGE = r'''#!/usr/bin/env bash
set -euo pipefail
OUT=""
while [[ $# -gt 0 ]]; do case "$1" in --out) OUT="$2"; shift 2;; *) shift;; esac; done
OUT="${OUT:-$BUDDY_RELEASE_DIR}"
mkdir -p "$OUT"
echo dmg > "$OUT/BuddyGateway-v${VERSION_MOCK:-1.2.0}-macOS-arm64.dmg"
echo zip > "$OUT/BuddyGateway-v${VERSION_MOCK:-1.2.0}-macOS-arm64.zip"
(cd "$OUT" && shasum -a 256 *.dmg *.zip > SHA256SUMS.txt)
'''

STUB_VERIFY = r'''#!/usr/bin/env python3
import json, os, sys
from pathlib import Path
rel = ""
for i, a in enumerate(sys.argv):
    if a == "--release-dir" and i + 1 < len(sys.argv):
        rel = sys.argv[i + 1]
if rel:
    Path(rel, "verify-report.json").write_text('{"ok": true, "problems": []}')
sys.exit(0)
'''

STUB_GO = '#!/bin/sh\nexit 0\n'

STUB_SWIFT = r'''#!/usr/bin/env bash
set -euo pipefail
# Record arguments so tests can assert --scratch-path is outside the source tree
if [[ -n "${SWIFT_ARGS_LOG:-}" ]]; then echo "$*" >> "$SWIFT_ARGS_LOG"; fi
exit 0
'''

def _build_publish_fixture(base: Path) -> tuple[Path, Path, Path, dict]:
    """Set up a disposable git repo + local bare remote + stub tools for --publish."""
    repo = base / "repo"
    copy_worktree(repo)
    # Make scripts deterministic mocks INSIDE the temporary fixture (committed to HEAD).
    for rel, content in (
        ("scripts/build-app.sh", STUB_BUILD_APP),
        ("scripts/install-app.py", STUB_INSTALL),
        ("scripts/package-release.sh", STUB_PACKAGE),
        ("scripts/verify-release.py", STUB_VERIFY),
    ):
        p = repo / rel
        p.write_text(content)
        p.chmod(p.stat().st_mode | stat.S_IXUSR | stat.S_IXGRP | stat.S_IXOTH)

    # Point publish_gate's release view to our mock gh by wrapping python invocation?
    # release.sh calls `python3 scripts/lib/publish_gate.py draft ...` and `gh release create`.
    # publish_gate calls `gh` via subprocess, so stubbing `gh` on PATH covers both!
    # Write a complete python gh stub with persistent state for draft/publish checks.
    gh_py = r'''#!/usr/bin/env python3
import hashlib, json, os, sys
from pathlib import Path
state_p = Path(os.environ["MOCK_GH_STATE"])
log_p = os.environ.get("GH_CALLS_LOG")
if log_p:
    with open(log_p, "a") as f: f.write("gh:" + " ".join(sys.argv[1:]) + "\n")
args = sys.argv[1:]
state = json.loads(state_p.read_text()) if state_p.exists() else None
if args[:2] == ["auth", "status"]:
    sys.exit(0)
if args[:2] == ["release", "view"]:
    if state is None: sys.exit(1)
    fields = args[args.index("--json") + 1].split(",") if "--json" in args else []
    if fields and "body" not in state: state["body"] = state.get("_notes", "")
    print(json.dumps(state)); sys.exit(0)
if args[:2] == ["release", "create"]:
    tag = args[2]; target = args[args.index("--target") + 1]
    notes_file = Path(args[args.index("--notes-file") + 1]).read_text()
    rel_files = [Path(a) for a in args[3:args.index("-R")] if Path(a).is_file()]
    assets = []
    for f in rel_files:
        assets.append({"name": f.name, "state": "uploaded", "size": f.stat().st_size,
                       "digest": "sha256:" + hashlib.sha256(f.read_bytes()).hexdigest(),
                       "url": "https://example.invalid/" + f.name})
    state = {"name": "BuddyGateway " + tag, "tagName": tag, "isDraft": True, "isPrerelease": False,
             "targetCommitish": target, "body": notes_file, "url": "https://example.invalid/r", "assets": assets}
    state_p.write_text(json.dumps(state)); sys.exit(0)
if args[:2] == ["release", "edit"]:
    state["isDraft"] = False; state_p.write_text(json.dumps(state)); sys.exit(0)
if args and args[0] == "api" and "releases/latest" in args[1]:
    latest = dict(state or {}); latest["tag_name"] = state["tagName"] if state else ""
    print(json.dumps(latest)); sys.exit(0)
sys.exit(0)
'''
    gh_path = base / "bin" / "gh"; gh_path.parent.mkdir(parents=True, exist_ok=True)
    gh_path.write_text(gh_py); gh_path.chmod(0o755)
    # Stub curl so public post-download finds the mock file contents via file:// or echo?
    # release.sh public gate curls `https://example.invalid/...`; instead point asset url
    # in gh stub to local files using file:// scheme with curl. Rewrite url:
    txt = gh_path.read_text().replace('"url": "https://example.invalid/" + f.name', '"url": "file://" + str(f.resolve())')
    gh_path.write_text(txt)
    (base / "bin" / "go").write_text(STUB_GO); (base / "bin" / "go").chmod(0o755)
    (base / "bin" / "swift").write_text(STUB_SWIFT); (base / "bin" / "swift").chmod(0o755)

    # Remove tags inherited from the host .git so Phase 1 tag checks behave as on a new release.
    for t in run_git(repo, "tag", "-l").split():
        run_git(repo, "tag", "-d", t)
    # Commit fixture mocks into branch main with a clean tree.
    run_git(repo, "checkout", "-B", "main")
    bare = base / "remote.git"
    sp.run(["git", "init", "--bare", "-q", "-b", "main", str(bare)], check=True, env={**os.environ, **GIT_IDENT_ENV})
    if "origin" in run_git(repo, "remote").split():
        run_git(repo, "remote", "remove", "origin")
    run_git(repo, "remote", "add", "origin", str(bare))
    # Push the pre-release baseline first, then make a new release-candidate commit
    # locally so HEAD is ahead of origin/main (release.sh must push it forward).
    run_git(repo, "push", "-q", "-u", "origin", "main")
    remote_before = run_git(repo, "ls-remote", "origin", "refs/heads/main").split()[0]
    initial = commit_fixture(repo, "fixture: release candidate commit")
    assert initial != remote_before

    mock_core_src = base / "mock_core.py"
    mock_core_src.write_text(MOCK_BUDDY_CORE)

    env = {
        **os.environ,
        "PATH": f"{base / 'bin'}:{os.environ['PATH']}",
        "PYTHONDONTWRITEBYTECODE": "1",
        "MOCK_CORE_SRC": str(mock_core_src),
        "MOCK_GH_STATE": str(base / "gh-state.json"),
        "GH_CALLS_LOG": str(base / "gh-calls.log"),
        "FIXTURE_CALL_LOG": str(base / "calls.log"),
        "FIXTURE_REPO": str(repo),
        "SWIFT_ARGS_LOG": str(base / "swift-args.log"),
        "BUDDY_APP_OUT": str(base / "run" / "APP"),
        "BUDDY_BUILD_DIR": str(base / "build-cache"),
        "BUDDY_RELEASE_DIR": str(base / "out-release"),
    }
    (base / "run" / "APP").mkdir(parents=True, exist_ok=True)
    return repo, bare, Path(env["BUDDY_BUILD_DIR"]) / "build-report.json", {
        "env": env, "remote_before": remote_before, "initial_commit": initial,
        "log": Path(env["FIXTURE_CALL_LOG"]), "gh_log": Path(env["GH_CALLS_LOG"]),
        "gh_state": Path(env["MOCK_GH_STATE"]), "swift_log": Path(env["SWIFT_ARGS_LOG"]),
    }


def _read_log(p: Path) -> str:
    return p.read_text() if p.exists() else ""


def test_publish_integration_guard() -> None:
    print("[F2] Real `release.sh --publish` integration tests in temporary repos (mock installer/remote/gh)", flush=True)
    # Run scenarios in separate temp dirs. Each run executes real release.sh control flow.
    scenarios = [
        ("control", None, True),
        ("head_switch", "head_switch", False),
        ("dirty_tracked", "dirty_tracked", False),
        ("untracked_file", "untracked_file", False),
        ("ignored_cache", "ignored_cache", False),
        ("tamper_during_install", "tamper_during_install", False),
    ]
    with tempfile.TemporaryDirectory(prefix="bg-rinteg-", dir="/private/tmp") as tmp:
        for idx, (name, tamper, expect_ok) in enumerate(scenarios):
            base = Path(tmp) / name
            base.mkdir()
            repo, bare, report_json, meta = _build_publish_fixture(base)
            env = dict(meta["env"])
            if tamper:
                env["FIXTURE_TAMPER_MODE"] = tamper
            t_start = sp.run(["bash", str(repo / "scripts" / "release.sh"), "--publish"],
                             capture_output=True, text=True, env=env, timeout=300)
            install_log = _read_log(meta["log"])
            gh_log = _read_log(meta["gh_log"])
            tag_local = run_git(repo, "tag", "-l", "v1.2.0")
            remote_main = run_git(repo, "ls-remote", "origin", "refs/heads/main").split()[0]
            assert_source_clean_or_tampered = run_git(repo, "status", "--porcelain")

            if expect_ok:
                if t_start.returncode != 0:
                    print("=== control stdout tail ===\n", t_start.stdout[-2000:])
                    print("=== control stderr tail ===\n", t_start.stderr[-2000:])
                assert t_start.returncode == 0, f"control publish should succeed, rc={t_start.returncode}"
                assert install_log.count("install:") == 1, f"installer should run once: {install_log}"
                assert tag_local == "v1.2.0", "tag v1.2.0 should exist after successful publish"
                assert remote_main != meta["remote_before"], "remote main should have been updated"
                assert "gh:release create" in gh_log and "gh:release edit" in gh_log, f"release create/edit should run: {gh_log}"
                assert run_git(repo, "rev-parse", "HEAD") == meta["initial_commit"], "control HEAD unchanged"
                assert assert_source_clean_or_tampered == "", "control source tree clean after run"
                # Verify swift test used isolated scratch path outside source tree
                swift_args = _read_log(meta["swift_log"])
                assert "--scratch-path" in swift_args, swift_args
                scratch = Path(swift_args.split("--scratch-path", 1)[1].strip().split()[0])
                assert not str(scratch).startswith(str(repo)), f"scratch path inside repo: {scratch}"
            else:
                assert t_start.returncode != 0, f"scenario {name} unexpectedly succeeded"
                if tamper in ("head_switch", "dirty_tracked", "untracked_file", "ignored_cache"):
                    # Must be caught BEFORE install-app.py is ever called
                    assert install_log == "", f"{name}: installer was called despite tampering! {install_log}"
                    combined_out = t_start.stdout + t_start.stderr
                    guard_markers = (
                        "Pre-install final source verification",  # phase 6 pre-install final check
                        "安装前 HEAD 已变化",
                        "安装前工作区出现",
                        "安装前源码目录快照",
                        "源码目录文件（含忽略文件/缓存）在测试/构建/打包过程中发生变化",  # post-package/smoke tree guard
                    )
                    assert any(m in combined_out for m in guard_markers), combined_out[-1200:]
                    assert "安装成功" not in combined_out
                else:
                    # tamper_during_install: installer IS called, but tag/push/release must NOT happen
                    assert install_log.count("install:") == 1, f"{name}: installer expected once: {install_log}"
                assert tag_local == "", f"{name}: tag created despite rejection: {tag_local}"
                assert remote_main == meta["remote_before"], f"{name}: remote main advanced despite rejection!"
                assert "gh:release create" not in gh_log and "gh:release edit" not in gh_log, f"{name}: release created/edited: {gh_log}"
            print(f"  scenario {name}: rc={t_start.returncode} install_called={'install:' in install_log} tag_created={bool(tag_local)} as expected", flush=True)
    print("  end-to-end pre-install and pre-push guards verified with real release.sh execution: OK", flush=True)


def main() -> int:
    # Never modify the caller's source tree (files, ignored caches, or git index/status).
    # On a clean clone `git status --porcelain` is "" before and after.
    status_before = run_git(ROOT, "status", "--porcelain")
    snapshot_before = source_tree_snapshot(ROOT)
    test_fingerprint()
    test_dryrun_isolation()
    test_dryrun_failure_does_not_touch_outputs()
    test_dryrun_rejects_cache_writes_to_source_tree()
    test_build_locking()
    test_dynamic_notes_and_metadata()
    test_publish_gate()
    test_stale_build_rejected()
    test_publish_integration_guard()
    assert run_git(ROOT, "status", "--porcelain") == status_before, "git status changed during selftest"
    assert source_tree_snapshot(ROOT) == snapshot_before, "source files changed during selftest"
    print("\nRELEASE HARDENING SELFTEST OK")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
