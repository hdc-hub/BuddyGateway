"""Publish gates: draft validation before public release and public verification.

Pure validation logic lives here so it can be tested with fake `gh`/download
callables; the CLI at the bottom is what scripts/release.sh invokes.
"""
from __future__ import annotations

import hashlib
import json
import subprocess as sp
import sys
import tempfile
from dataclasses import dataclass
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
from release_utils import expected_asset_names, sha256_file, verify_asset_metadata  # noqa: E402

REPO = "hdc-hub/BuddyGateway"


class PublishGateError(RuntimeError):
    pass


def local_manifest(tag: str, release_dir: Path) -> tuple[dict[str, str], dict[str, int]]:
    names = expected_asset_names(tag)
    sha: dict[str, str] = {}
    sizes: dict[str, int] = {}
    for n in names:
        p = release_dir / n
        if not p.is_file():
            raise PublishGateError(f"本地发布件缺失：{n}")
        sha[n] = sha256_file(p)
        sizes[n] = p.stat().st_size
    return sha, sizes


def draft_problems(release_view: dict, *, tag: str, release_dir: Path, commit: str, notes_file: Path) -> list[str]:
    sha, sizes = local_manifest(tag, release_dir)
    problems = verify_asset_metadata(
        release_view, tag=tag, expected_target=commit, expected_sha=sha, expected_sizes=sizes,
        expect_draft=True, require_full=True,
    )
    if release_view.get("isPrerelease"):
        problems.append("草稿不应标记 pre-release")
    if release_view.get("name") != f"BuddyGateway {tag}":
        problems.append(f"标题不符：{release_view.get('name')}")
    want_body = notes_file.read_text(encoding="utf-8").strip()
    got_body = (release_view.get("body") or "").strip()
    if not want_body or want_body.splitlines()[0] != f"**BuddyGateway {tag}**":
        problems.append("Release 文案未绑定当前版本")
    elif got_body != want_body:
        problems.append("草稿正文与由 VERSION/CHANGELOG 生成的文案不一致")
    return problems


def public_problems(release_view: dict, latest_tag: str | None, *, tag: str, release_dir: Path, commit: str,
                    downloads: dict[str, bytes] | None = None) -> list[str]:
    sha, sizes = local_manifest(tag, release_dir)
    problems = verify_asset_metadata(
        release_view, tag=tag, expected_target=commit, expected_sha=sha, expected_sizes=sizes,
        expect_draft=False, require_full=True,
    )
    if release_view.get("isPrerelease"):
        problems.append("公开 Release 不应是 pre-release")
    if release_view.get("name") != f"BuddyGateway {tag}":
        problems.append(f"标题不符：{release_view.get('name')}")
    if latest_tag != tag:
        problems.append(f"Latest 不是 {tag}：{latest_tag}")
    if downloads is not None:
        for n in expected_asset_names(tag):
            data = downloads.get(n)
            if data is None:
                problems.append(f"公开下载缺失：{n}")
                continue
            if hashlib.sha256(data).hexdigest() != sha[n]:
                problems.append(f"公开下载 {n} 摘要与本地不一致")
            if len(data) != sizes[n]:
                problems.append(f"公开下载 {n} 大小与本地不一致")
    return problems


@dataclass
class GhCalls:
    """Test double state to verify a failed gate never invokes publish/edit."""
    edit_calls: list[tuple] = None

    def __post_init__(self):
        self.edit_calls = []


def gate_and_publish(*, tag: str, release_dir: Path, commit: str, notes_file: Path,
                     gh_view, gh_edit, publish: bool = True) -> dict:
    """Validate the draft; only when clean (and publish=True) call gh_edit.

    gh_view(tag) -> dict (gh release view --json ...)
    gh_edit(tag, title, notes_file) -> None
    Raises PublishGateError on invalid metadata, leaving the draft untouched.
    """
    view = gh_view(tag)
    problems = draft_problems(view, tag=tag, release_dir=release_dir, commit=commit, notes_file=notes_file)
    if problems:
        raise PublishGateError("草稿核验失败，保留草稿：\n - " + "\n - ".join(problems))
    if publish:
        gh_edit(tag, f"BuddyGateway {tag}", notes_file)
    return view


def _gh_json(args: list[str]) -> dict:
    r = sp.run(["gh", *args], capture_output=True, text=True)
    if r.returncode != 0:
        raise PublishGateError(f"gh 调用失败：{r.stderr.strip()[:500]}")
    return json.loads(r.stdout)


def _cmd_draft(tag: str, release_dir: str, commit: str, notes_file: str, repo: str = REPO) -> int:
    try:
        def view(t):
            return _gh_json(["release", "view", t, "-R", repo, "--json",
                             "name,tagName,isDraft,isPrerelease,targetCommitish,body,assets"])

        def edit(t, title, notes):
            r = sp.run(["gh", "release", "edit", t, "-R", repo, "--draft=false", "--latest=true",
                        "--prerelease=false", "--title", title, "--notes-file", str(notes)], capture_output=True, text=True)
            if r.returncode != 0:
                raise PublishGateError(f"公开 Release 失败：{r.stderr.strip()[:500]}")

        gate_and_publish(tag=tag, release_dir=Path(release_dir), commit=commit, notes_file=Path(notes_file),
                         gh_view=view, gh_edit=edit, publish=True)
    except PublishGateError as e:
        print(f"ERROR: {e}", file=sys.stderr)
        return 1
    print("草稿核验通过并已公开为 Latest；标签/目标提交/标题/正文/3 附件状态、大小与 sha256 摘要一致")
    return 0


def _cmd_public(tag: str, release_dir: str, commit: str, repo: str = REPO) -> int:
    try:
        def view(t):
            return _gh_json(["release", "view", t, "-R", repo, "--json",
                             "name,tagName,isDraft,isPrerelease,targetCommitish,url,assets"])

        r = view(tag)
        latest = _gh_json(["api", f"repos/{repo}/releases/latest"])
        downloads = None
        # Download through the real browser URLs into a temp dir.
        downloads = {}
        with tempfile.TemporaryDirectory(prefix="BuddyGateway-postpublish-", dir="/private/tmp") as tmp:
            for a in r.get("assets", []):
                name = a["name"]
                if name not in expected_asset_names(tag):
                    continue
                dest = Path(tmp) / name
                dl = sp.run(["curl", "-fsSL", "--max-time", "180", "-o", str(dest), a["url"]], capture_output=True, text=True)
                if dl.returncode != 0:
                    raise PublishGateError(f"公开下载 {name} 失败：{dl.stderr.strip()[:200]}")
                downloads[name] = dest.read_bytes()
            problems = public_problems(r, latest.get("tag_name"), tag=tag, release_dir=Path(release_dir),
                                       commit=commit, downloads=downloads)
        if problems:
            raise PublishGateError("公开后复核失败：\n - " + "\n - ".join(problems))
    except PublishGateError as e:
        print(f"ERROR: {e}", file=sys.stderr)
        return 1
    print("公开后复核通过：Release 已公开为 Latest，目标提交正确，3 附件重新下载与本地摘要逐字节一致")
    print(r.get("url", ""))
    return 0


def main(argv: list[str]) -> int:
    if len(argv) >= 5 and argv[1] == "draft":
        return _cmd_draft(argv[2], argv[3], argv[4], argv[5], argv[6] if len(argv) > 6 else REPO)
    if len(argv) >= 5 and argv[1] == "public":
        return _cmd_public(argv[2], argv[3], argv[4], argv[5] if len(argv) > 5 else REPO)
    print("usage: publish_gate.py draft TAG RELEASE_DIR COMMIT NOTES_FILE [REPO] | public TAG RELEASE_DIR COMMIT [REPO]", file=sys.stderr)
    return 2


if __name__ == "__main__":
    raise SystemExit(main(sys.argv))
