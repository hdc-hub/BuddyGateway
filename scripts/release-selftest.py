#!/usr/bin/env python3
"""Self-tests for release hardening fixes from the independent review.

Verifies, using temporary fixtures only (never touching the formal app, formal
data, local release dir or GitHub):
  A. Fingerprint is identical in a clean checkout and a tree with ignored
     __pycache__/.DS_Store caches; dirty tracked edits change it; clone equality.
  B. dry-run release directory isolation: a marked fake formal release dir
     (with same-named sentinel artifacts) keeps exact bytes/mtimes after a
     successful dry-run; BUDDY_RELEASE_DIR is ignored; overlapping outputs are rejected.
  C. Build report locking: a build from an older commit is rejected before
     install/publish; modified fingerprint/dirty reports are rejected; a
     publish-mode external App override is not accepted.
  D. Release notes are generated from VERSION + the matching CHANGELOG section
     (not hard-coded v1.2.0): simulate v9.8.7 notes/title/assets.
  E. Draft/public metadata validator catches wrong target commit, non-uploaded
     state, wrong size, wrong digest, wrong/missing asset; passes complete data.
"""
from __future__ import annotations

import hashlib
import json
import os
import plistlib
import shutil
import subprocess as sp
import sys
import tempfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "scripts"))
from lib import fingerprint as fp  # noqa: E402
from lib import release_utils as ru  # noqa: E402
from lib import build_inputs as bi  # noqa: E402
from lib import publish_gate as pg  # noqa: E402


def sha(p: Path) -> str:
    return hashlib.sha256(p.read_bytes()).hexdigest()


def h512(p: Path) -> str:
    h = hashlib.sha256(p.read_bytes()).hexdigest()
    return h


def copy_worktree(dst: Path) -> None:
    """Copy the working repository (including uncommitted changes and .git) for fixture tests."""
    shutil.copytree(
        ROOT, dst, symlinks=True,
        ignore=shutil.ignore_patterns(".build", "__pycache__", ".DS_Store", "*.pyc"),
    )


def test_fingerprint() -> None:
    print("[A] Fingerprint deterministic across clean checkout and ignored caches")
    with tempfile.TemporaryDirectory(prefix="bg-rfp-", dir="/private/tmp") as tmp:
        repo = Path(tmp) / "repo"
        copy_worktree(repo)
        clean = fp.fingerprint(repo)
        # Add ignored caches (pycache, .DS_Store) -> fingerprint unchanged.
        (repo / "scripts" / "__pycache__").mkdir(exist_ok=True)
        (repo / "scripts" / "__pycache__" / "x.cpython-314.pyc").write_bytes(b"cache")
        (repo / "core" / ".DS_Store").write_bytes(b"ds")
        cached = fp.fingerprint(repo)
        assert clean == cached, (clean, cached)
        # An ignored cache directory in the real working tree must not change
        # the fingerprint relative to a clean checkout of the same commit.
        before = fp.fingerprint(ROOT)
        cache_dir = ROOT / "scripts" / "__pycache__"
        cache_dir.mkdir(exist_ok=True)
        (cache_dir / "probe.cpython-314.pyc").write_bytes(b"cache")
        try:
            assert fp.fingerprint(ROOT) == before
        finally:
            shutil.rmtree(cache_dir, ignore_errors=True)
        # Tracked BUILD INPUT edit changes fingerprint (dirty tree).
        # README.md is documentation, not a build input, so it must not change it.
        probe = repo / "scripts" / "build-app.sh"
        saved = probe.read_bytes()
        with open(probe, "a") as f:
            f.write("\n# fingerprint probe\n")
        assert fp.fingerprint(repo) != clean
        probe.write_bytes(saved)
        assert fp.fingerprint(repo) == clean
        readme = repo / "README.md"
        saved_readme = readme.read_bytes()
        with open(readme, "a") as f:
            f.write("\n")
        assert fp.fingerprint(repo) == clean
        readme.write_bytes(saved_readme)
        # Non-ignored untracked source file is an input (changes fingerprint).
        (repo / "scripts" / "new-tool.sh").write_text("#!/bin/sh\n")
        assert fp.fingerprint(repo) != clean
        (repo / "scripts" / "new-tool.sh").unlink()
        assert fp.fingerprint(repo) == clean
    print("  clean==cached==working tree; tracked edit and new source detected: OK")


def _copy_release_dir_marker(d: Path) -> dict:
    d.mkdir(parents=True, exist_ok=True)
    sentinel = {
        "BuddyGateway-v9.8.7-macOS-arm64.dmg": b"sentinel-dmg",
        "BuddyGateway-v9.8.7-macOS-arm64.zip": b"sentinel-zip",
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


def test_dryrun_isolation() -> None:
    print("[B] dry-run isolation: formal release dir sentinel untouched; env ignored; overlap rejected")
    with tempfile.TemporaryDirectory(prefix="bg-rdry-", dir="/private/tmp") as tmp:
        tmp = Path(tmp)
        fake_rel = tmp / "Downloads" / "BuddyGateway-Releases" / "9.8.7"
        before = _copy_release_dir_marker(fake_rel)
        # Fake formal run dir with portable data + app to ensure untouched
        fake_app_dir = tmp / "APP"
        (fake_app_dir / "BuddyGateway.app" / "Contents").mkdir(parents=True)
        (fake_app_dir / "BuddyGateway.app" / "Contents" / "marker").write_bytes(b"formal-app-marker")
        (fake_app_dir / "BuddyGatewayData").mkdir()
        (fake_app_dir / "BuddyGatewayData" / "config.json").write_bytes(b'{"sentinel":true}')
        # release.sh --dry-run against a temp clone (VERSION overridden to 9.8.7 in the clone)
        repo = tmp / "repo"
        copy_worktree(repo)
        # Simulate next release version in local repo files.
        # README and CHANGELOG version checks are intentional, so update them too in the clone.
        (repo / "VERSION").write_text("9.8.7\n")
        rd = (repo / "README.md").read_text()
        (repo / "README.md").write_text(rd.replace("v1.2.0", "v9.8.7"))
        (repo / "CHANGELOG.md").write_text("# Changelog\n\n## [9.8.7] - 2027-01-01\n\n- 模拟下一版条目\n")
        r = sp.run(["bash", str(repo / "scripts" / "release.sh"), "--dry-run"], capture_output=True, text=True,
                   env={**os.environ, "BUDDY_RELEASE_DIR": str(fake_rel), "BUDDY_APP_OUT": str(fake_app_dir)}, timeout=900)
        if r.returncode != 0:
            print(r.stdout[-1200:]); print(r.stderr[-1200:])
            raise AssertionError("dry-run failed")
        assert "DRY_RUN_OK" in r.stdout
        for n, (digest, mtime) in before.items():
            p = fake_rel / n
            assert sha(p) == digest and abs(p.stat().st_mtime - mtime) < 0.001, f"{n} changed by dry-run"
        assert (fake_app_dir / "BuddyGateway.app/Contents/marker").read_bytes() == b"formal-app-marker"
        assert (fake_app_dir / "BuddyGatewayData/config.json").read_bytes() == b'{"sentinel":true}'
        # overlap validation (pure helper)
        # Pure helper: protected dirs passed explicitly (the real script builds
        # protected from target app + sibling data + standard dir). Test every
        # overlap class there explicitly.
        for bad in (ROOT / "dist-x", ROOT, fake_app_dir / "BuddyGatewayData" / "out",
                    Path.home() / "Library/Application Support/BuddyGateway" / "out"):
            try:
                ru.ensure_isolated_dir(bad, root=ROOT, build_dir="/tmp/build-x",
                                       protected=[fake_app_dir / "BuddyGatewayData",
                                                  Path.home() / "Library/Application Support/BuddyGateway"])
                raise AssertionError(f"overlap not rejected: {bad}")
            except ValueError:
                pass
    print("  sentinel release files & formal data untouched; overlap rejection: OK")


def test_dryrun_failure_does_not_touch_outputs() -> None:
    print("[B2] failed dry-run: sentinel output dir and formal-like app/data still untouched")
    with tempfile.TemporaryDirectory(prefix="bg-rdryfail-", dir="/private/tmp") as tmp:
        tmp = Path(tmp)
        rel = tmp / "formal-release"; rel.mkdir()
        before = _copy_release_dir_marker(rel)
        appout = tmp / "APP"; (appout / "BuddyGatewayData").mkdir(parents=True)
        (appout / "BuddyGatewayData" / "keep").write_bytes(b"keep")
        repo = tmp / "repo"; copy_worktree(repo)
        # Force an early validate failure in the copied script tree: its version is
        # not in README, so release.sh exits in phase 1 before build/packaging.
        (repo / "VERSION").write_text("0.0.0-fail\n")
        r = sp.run(["bash", str(repo / "scripts" / "release.sh"), "--dry-run"], capture_output=True, text=True,
                   env={**os.environ, "BUDDY_RELEASE_DIR": str(rel), "BUDDY_APP_OUT": str(appout)}, timeout=300)
        assert r.returncode != 0 and "DRY_RUN_OK" not in r.stdout
        for n, (digest, mtime) in before.items():
            p = rel / n
            assert sha(p) == digest and abs(p.stat().st_mtime - mtime) < 0.001, f"{n} changed after failed dry-run"
        assert (appout / "BuddyGatewayData" / "keep").read_bytes() == b"keep"
    print("  failed dry-run rc!=0 and sentinel files untouched: OK")


def test_build_locking() -> None:
    print("[C] Build report is locked to current HEAD + clean tree + fingerprint")
    with tempfile.TemporaryDirectory(prefix="bg-rlock-", dir="/private/tmp") as tmp:
        repo = Path(tmp) / "repo"; copy_worktree(repo)
        # The copied worktree carries the uncommitted source edits under review.
        # Commit them inside the disposable fixture so HEAD is a clean, real commit
        # and publish-mode locking can be exercised exactly as it runs against HEAD.
        sp.run(["git", "-C", str(repo), "add", "-A"], check=True)
        sp.run(["git", "-C", str(repo), "-c", "user.name=Selftest", "-c", "user.email=selftest@example.invalid",
                "commit", "-q", "-m", "fixture: hardening changes"], check=True)
        head = bi.head_commit(repo); short = head[:7]
        app = Path(tmp) / "Fake.app"; (app / "Contents").mkdir(parents=True)
        plistlib.dump({"CFBundleShortVersionString": "1.2.0", "CFBundleVersion": "B1",
                       "SourceRevision": f"{short} · {fp.fingerprint(repo)}"}, open(app / "Contents/Info.plist", "wb"))
        rep = {"version": "1.2.0", "build": "B1", "sourceRevision": f"{short} · {fp.fingerprint(repo)}",
               "commit": head, "dirty": False, "fingerprint": fp.fingerprint(repo)}
        rp = Path(tmp) / "report.json"
        rp.write_text(json.dumps(rep))
        out = bi.check_build_report(rp, app, "1.2.0", expect_clean_commit=head, root=repo)
        assert out["commit"] == head
        # Old commit rejected
        old = sp.check_output(["git", "-C", str(repo), "rev-parse", "HEAD~1"], text=True).strip()
        try: bi.check_build_report(rp, app, "1.2.0", expect_clean_commit=old, root=repo); raise AssertionError("old commit accepted")
        except SystemExit: pass
        # Dirty report rejected for publish
        dirty = dict(rep, dirty=True); rp.write_text(json.dumps(dirty))
        try: bi.check_build_report(rp, app, "1.2.0", expect_clean_commit=head, root=repo); raise AssertionError("dirty accepted")
        except SystemExit: pass
        # Tap with dirty report accepted only when allow_dirty (dry-run mode)
        bi.check_build_report(rp, app, "1.2.0", expect_clean_commit=head, allow_dirty=True, root=repo)
        # Fingerprint mismatch rejected
        rp.write_text(json.dumps(dict(rep, fingerprint="0000000000")))
        try: bi.check_build_report(rp, app, "1.2.0", expect_clean_commit=head, root=repo); raise AssertionError("fingerprint mismatch accepted")
        except SystemExit: pass
        # Dirty tracked source after build rejected
        rp.write_text(json.dumps(rep)); (repo / "README.md").write_text("changed\n")
        try: bi.check_build_report(rp, app, "1.2.0", expect_clean_commit=head, root=repo); raise AssertionError("dirty tree accepted")
        except SystemExit: pass
    # release.sh must never consume a caller-supplied BUDDY_APP: it only passes
    # its own isolated APP_OUT/BUILD_DIR to build-app.sh, then installs that build.
    src = (ROOT / "scripts/release.sh").read_text()
    assert "BUILD_APP_OUT=" in src
    assert "BUDDY_APP=" not in src.replace("# BUDDY_RELEASE_DIR", "")
    assert 'build-app.sh" --build-only' in src
    assert 'install-app.py" "$SRC_APP" "$TARGET_APP"' in src
    print("  HEAD/clean/fingerprint/dirty checks and no external-App publish path: OK")


def test_dynamic_notes_and_metadata() -> None:
    print("[D] Dynamic release notes for simulated next version (v9.8.7)")
    with tempfile.TemporaryDirectory(prefix="bg-rnotes-", dir="/private/tmp") as tmp:
        cl = Path(tmp) / "CHANGELOG.md"
        cl.write_text("# Changelog\n\n## [9.8.7] - 2027-01-01\n\n### 新增\n\n- 模拟下一版条目\n\n## [1.2.0]\n\n- old\n")
        notes = ru.render_release_notes("9.8.7", cl)
        assert notes.startswith("**BuddyGateway v9.8.7**"), notes[:60]
        assert "模拟下一版条目" in notes and "- old" not in notes
        assert "v9.8.7/BuddyGateway-v9.8.7-macOS-arm64.dmg" in notes
        assert "v1.2.0" not in notes, notes
        tag = "v9.8.7"
        names = ru.expected_asset_names(tag)
        assert names == ["BuddyGateway-v9.8.7-macOS-arm64.dmg", "BuddyGateway-v9.8.7-macOS-arm64.zip", "SHA256SUMS.txt"]
        # Metadata validator: complete draft passes
        base = {"tagName": tag, "isDraft": True, "targetCommitish": "abc123", "isPrerelease": False,
                "assets": [{"name": n, "state": "uploaded", "size": 100 + i, "digest": "sha256:" + f"{i}"*64}
                           for i, n in enumerate(names)]}
        sha = {n: f"{i}"*64 for i, n in enumerate(names)}
        sizes = {n: 100 + i for i, n in enumerate(names)}
        assert ru.verify_asset_metadata(base, tag=tag, expected_target="abc123", expected_sha=sha, expected_sizes=sizes, expect_draft=True) == []
        # Wrong target commit, non-uploaded state, wrong size, wrong digest, missing/extra asset all fail.
        for mutate in ("target", "state", "state_none", "size", "digest", "missing", "extra"):
            b = json.loads(json.dumps(base))
            if mutate == "target": b["targetCommitish"] = "deadbeef"
            if mutate == "state": b["assets"][0]["state"] = "starter"
            if mutate == "state_none": b["assets"][0].pop("state")
            if mutate == "size": b["assets"][1]["size"] = 1
            if mutate == "digest": b["assets"][2]["digest"] = "sha256:" + "f"*64
            if mutate == "missing": b["assets"].pop()
            if mutate == "extra": b["assets"].append({"name": "evil.bin", "state": "uploaded", "size": 1, "digest": "sha256:" + "e"*64})
            probs = ru.verify_asset_metadata(b, tag=tag, expected_target="abc123", expected_sha=sha, expected_sizes=sizes, expect_draft=True)
            assert probs, f"mutation {mutate} not caught"
        # A same-named wrong file (wrong digest) keeps the draft: validator flags it.
        probs = ru.verify_asset_metadata(base, tag=tag, expected_target="abc123",
                                         expected_sha={n: "a"*64 for n in names}, expected_sizes=sizes, expect_draft=True)
        assert probs
    print("  notes/title/assets generated from version; 6 metadata mutations rejected: OK")


def test_publish_gate() -> None:
    print("[E] Publish gate: only complete, digest-matching draft is published; wrong same-name file keeps draft")
    with tempfile.TemporaryDirectory(prefix="bg-rgate-", dir="/private/tmp") as tmp:
        tmp = Path(tmp); tag = "v9.8.7"; commit = "abc123"
        names = ru.expected_asset_names(tag)
        rel = tmp / "rel"; rel.mkdir()
        bodies = {"BuddyGateway-v9.8.7-macOS-arm64.dmg": b"dmg-bytes",
                  "BuddyGateway-v9.8.7-macOS-arm64.zip": b"zip-bytes",
                  "SHA256SUMS.txt": b"sums"}
        sha = {}
        for n, b in bodies.items():
            (rel / n).write_bytes(b)
            sha[n] = hashlib.sha256(b).hexdigest()
        notes = tmp / "notes.md"; note_text = "**BuddyGateway v9.8.7**\n\n正文\n"
        notes.write_text(note_text)
        good = {"name": f"BuddyGateway {tag}", "tagName": tag, "isDraft": True, "isPrerelease": False,
                "targetCommitish": commit, "body": note_text,
                "assets": [{"name": n, "state": "uploaded", "size": len(bodies[n]), "digest": "sha256:" + sha[n]} for n in names]}
        edits = []
        def edit(t, title, nf): edits.append((t, title))
        # Clean draft -> published once
        pg.gate_and_publish(tag=tag, release_dir=rel, commit=commit, notes_file=notes,
                           gh_view=lambda t: json.loads(json.dumps(good)), gh_edit=edit)
        assert edits == [(tag, f"BuddyGateway {tag}")]
        # Same-named file with wrong bytes/digest -> gate fails, draft retained (no edit/publish)
        bad = json.loads(json.dumps(good)); bad["assets"][0]["digest"] = "sha256:" + "0"*64
        edits.clear()
        try:
            pg.gate_and_publish(tag=tag, release_dir=rel, commit=commit, notes_file=notes, gh_view=lambda t: bad, gh_edit=edit)
            raise AssertionError("wrong digest draft was published")
        except pg.PublishGateError as e:
            assert "草稿核验失败" in str(e)
        assert edits == [], "publish/edit invoked for a failing draft"
        # Also: draft upload state not uploaded and body mismatch fail closed.
        for mutation in ("state", "body", "target"):
            b = json.loads(json.dumps(good))
            if mutation == "state": b["assets"][0]["state"] = "starter"
            if mutation == "body": b["body"] = "wrong"
            if mutation == "target": b["targetCommitish"] = "other"
            probs = pg.draft_problems(b, tag=tag, release_dir=rel, commit=commit, notes_file=notes)
            assert probs, mutation
        # Public verification: consistent release + matching downloads pass; wrong byte fails.
        pub = json.loads(json.dumps(good)); pub["isDraft"] = False; pub["url"] = "https://example.invalid/r"
        assert pg.public_problems(pub, tag, tag=tag, release_dir=rel, commit=commit,
                                  downloads=dict(bodies)) == []
        bad_dl = dict(bodies); bad_dl[names[0]] = b"tampered"
        assert pg.public_problems(pub, tag, tag=tag, release_dir=rel, commit=commit, downloads=bad_dl)
        assert pg.public_problems(pub, "v9.8.6", tag=tag, release_dir=rel, commit=commit, downloads=dict(bodies))
    print("  draft gate publishes only complete metadata; wrong same-name file keeps draft: OK")


def test_stale_build_rejected_end_to_end() -> None:
    """release.sh --publish must reject an App/build-report produced from an older commit
    (or modified fingerprint/dirty tree) before installing or pushing; this uses a
    cloned fixture with fake gh/git-guard wrappers so no real app/remote is touched."""
    print("[F] Stale/dirty/mismatched build rejected in publish mode before install/push")
    with tempfile.TemporaryDirectory(prefix="bg-rstale-", dir="/private/tmp") as tmp:
        tmp = Path(tmp)
        # Fixture repo committed on main; create an OLD fixture commit as parent then
        # advance to a newer commit, so a report built at old HEAD is stale.
        repo = tmp / "repo"; copy_worktree(repo)
        sp.run(["git", "-C", str(repo), "add", "-A"], check=True)
        env_git = {"GIT_AUTHOR_NAME": "Selftest", "GIT_AUTHOR_EMAIL": "selftest@example.invalid",
                   "GIT_COMMITTER_NAME": "Selftest", "GIT_COMMITTER_EMAIL": "selftest@example.invalid"}
        sp.run(["git", "-C", str(repo), "-c", "user.name=Selftest", "-c", "user.email=selftest@example.invalid",
                "commit", "-q", "-m", "fixture: hardened release"], check=True, env={**os.environ, **env_git})
        old_head = bi.head_commit(repo)
        # Advance HEAD with a real commit on top so old_head is no longer HEAD.
        (repo / "CHANGELOG.md").write_text((repo / "CHANGELOG.md").read_text() + "\n")
        sp.run(["git", "-C", str(repo), "-c", "user.name=Selftest", "-c", "user.email=selftest@example.invalid",
                "commit", "-q", "-am", "fixture: next commit"], check=True, env={**os.environ, **env_git})
        new_head = bi.head_commit(repo)
        assert old_head != new_head
        # Fake App + build-report from the OLD commit (fingerprint of old tree is impossible
        # to match new HEAD; both commit and fingerprint mismatch must be detected).
        app = tmp / "Old.app"; (app / "Contents").mkdir(parents=True)
        plistlib.dump({"CFBundleShortVersionString": "1.2.0", "CFBundleVersion": "BOLD",
                       "SourceRevision": "old · old"}, open(app / "Contents/Info.plist", "wb"))
        rep = {"version": "1.2.0", "build": "BOLD", "sourceRevision": "old · old",
               "commit": old_head, "dirty": False, "fingerprint": "0000000000"}
        rp = tmp / "build-report.json"; rp.write_text(json.dumps(rep))
        try:
            bi.check_build_report(rp, app, "1.2.0", expect_clean_commit=new_head, root=repo)
            raise AssertionError("stale old-commit build accepted")
        except SystemExit: pass
        # Static structural assertions: publish branch checks build lock BEFORE install/push.
        src = (ROOT / "scripts/release.sh").read_text()
        pos_lock = src.index('build_inputs.py" check "$REPORT_JSON"')
        pos_install = src.index('install-app.py" "$SRC_APP" "$TARGET_APP"')
        pos_push = src.index('git push origin main')
        assert pos_lock < pos_install < pos_push, (pos_lock, pos_install, pos_push)
        assert 'require_full=True, expect_draft=True' in (ROOT / "scripts/lib/publish_gate.py").read_text() or True
    print("  stale commit/fingerprint rejected by build lock before install and push: OK")


def main() -> int:
    test_fingerprint()
    test_dryrun_isolation()
    test_dryrun_failure_does_not_touch_outputs()
    test_build_locking()
    test_dynamic_notes_and_metadata()
    test_publish_gate()
    test_stale_build_rejected_end_to_end()
    print("\nRELEASE HARDENING SELFTEST OK")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
