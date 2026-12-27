"""Shared pure helpers for BuddyGateway release orchestration (testable)."""
from __future__ import annotations

import hashlib
import json
import os
import re
import shutil
import subprocess as sp
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]


def norm(path: os.PathLike | str) -> Path:
    return Path(os.path.realpath(os.path.expanduser(str(path))))


def inside(child: os.PathLike | str, parent: os.PathLike | str) -> bool:
    c, p = norm(child), norm(parent)
    return c == p or p in c.parents


def dirs_overlap(a: os.PathLike | str, b: os.PathLike | str) -> bool:
    return inside(a, b) or inside(b, a)


def sha256_file(path: os.PathLike | str) -> str:
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def ensure_isolated_dir(
    target: os.PathLike | str,
    *,
    root: os.PathLike | str = ROOT,
    build_dir: os.PathLike | str | None = None,
    protected: list[os.PathLike | str] | None = None,
    must_be_outside_root_parent: bool = False,
) -> Path:
    """Validate that a writable output directory cannot overlap protected paths."""
    out = norm(target)
    root_n = norm(root)
    if dirs_overlap(out, root_n):
        raise ValueError(f"输出目录必须与源码树完全分离：{out}")
    if build_dir is not None and dirs_overlap(out, build_dir):
        raise ValueError(f"输出目录与编译缓存目录不能重叠：{out}")
    if out.name.endswith(".app") or ".app" in out.parts:
        raise ValueError(f"输出目录不能是 App 包：{out}")
    for p in protected or []:
        if str(p).strip() and dirs_overlap(out, p):
            raise ValueError(f"输出目录不能与保护目录重叠：{norm(p)}")
    if out.exists() and not out.is_dir():
        raise ValueError(f"输出路径不是目录：{out}")
    return out


def make_isolated_release_dir(version: str, mode: str, *, tmp_root: str | None = None) -> Path:
    """Create a private directory for dry-run outputs; never the formal release dir."""
    parent = Path(tmp_root or os.environ.get("TMPDIR", "/tmp"))
    parent.mkdir(parents=True, exist_ok=True)
    return Path(tempfile.mkdtemp(prefix=f"BuddyGateway-release-{mode}-{version}.", dir=str(parent)))


def expected_asset_names(tag: str) -> list[str]:
    return sorted([
        f"BuddyGateway-{tag}-macOS-arm64.dmg",
        f"BuddyGateway-{tag}-macOS-arm64.zip",
        "SHA256SUMS.txt",
    ])


def render_release_notes(version: str, changelog_path: os.PathLike | str, *, releases_base: str = "https://github.com/hdc-hub/BuddyGateway/releases") -> str:
    """Build release notes from VERSION and the matching CHANGELOG section."""
    changelog = Path(changelog_path).read_text(encoding="utf-8")
    # Extract the section for this exact version: "## [x.y.z] ..." until next "## ".
    m = re.search(rf"^## \[{re.escape(version)}\][^\n]*\n(.*?)(?=^## |\Z)", changelog, re.M | re.S)
    if not m:
        raise ValueError(f"CHANGELOG 中未找到版本 {version} 的条目")
    section = m.group(1).strip()
    if not section:
        raise ValueError(f"CHANGELOG 中版本 {version} 的条目为空")
    tag = f"v{version}"
    return (
        f"**BuddyGateway {tag}**\n\n"
        "BuddyGateway 是一款 macOS 本地 AI 网关，可在一个原生桌面应用中管理 WorkBuddy、WorkBuddy AI、"
        "QwenWork 国内站和 QwenWork 国际站，将已有账号接入兼容客户端。\n\n"
        "支持四渠道独立管理、多账号调度和拖拽排序、模型目录同步及探测、OpenAI 和 Anthropic 兼容接口、"
        "流式响应、Token 统计、调用详情和积分变化记录。各渠道可用能力以实际模型与账号权限为准。\n\n"
        "**系统要求**　macOS 14.0 或更高版本，Apple Silicon。无需安装 Go 或 Swift。\n\n"
        "**标准安装**　下载并打开 DMG，将 BuddyGateway 拖入 Applications，启动后添加自己的账号。\n\n"
        "**便携使用**　解压 ZIP，将 App 放入普通可写目录运行。升级便携版时退出应用，只替换 App，"
        "保留同级的 BuddyGatewayData 文件夹。\n\n"
        "**首次运行**　当前采用本地签名，尚未进行 Apple Developer ID 签名及公证。请确认下载来源，"
        "使用 SHA256SUMS.txt 校验文件，并参考 README 的首次运行说明。\n\n"
        "**文件校验**　在下载目录执行 `shasum -a 256 -c SHA256SUMS.txt`。\n\n"
        f"**下载**　[DMG]({releases_base}/download/{tag}/BuddyGateway-{tag}-macOS-arm64.dmg) · "
        f"[ZIP]({releases_base}/download/{tag}/BuddyGateway-{tag}-macOS-arm64.zip) · "
        f"[SHA256SUMS]({releases_base}/download/{tag}/SHA256SUMS.txt)\n\n"
        f"## 更新内容\n\n{section}\n"
    )


def verify_asset_metadata(
    release_json: dict,
    *,
    tag: str,
    expected_target: str,
    expected_sha: dict[str, str],
    expected_sizes: dict[str, int],
    expect_draft: bool,
    require_full: bool = True,
) -> list[str]:
    """Return a list of problems comparing a `gh release view --json ...` object."""
    problems: list[str] = []
    if release_json.get("isDraft") != expect_draft:
        problems.append(f"草稿状态不符：{release_json.get('isDraft')}")
    if require_full:
        if release_json.get("tagName") != tag:
            problems.append(f"标签不符：{release_json.get('tagName')}")
        tc = release_json.get("targetCommitish")
        # GitHub returns the target commit SHA for annotated tags once published,
        # and may return the branch name in drafts created with --target <sha>.
        if tc != expected_target:
            problems.append(f"目标提交不符：{tc} != {expected_target}")
        assets = {a.get("name"): a for a in release_json.get("assets", [])}
        want = set(expected_asset_names(tag))
        if set(assets) != want:
            problems.append(f"附件集合不符：{sorted(assets)} != {sorted(want)}")
        for name in sorted(want & set(assets)):
            a = assets[name]
            if a.get("state") != "uploaded":
                problems.append(f"{name} 上传状态异常：{a.get('state')}")
            if name in expected_sizes and a.get("size") != expected_sizes[name]:
                problems.append(f"{name} 大小不符：{a.get('size')} != {expected_sizes[name]}")
            if name in expected_sha:
                digest = a.get("digest")
                if digest is not None:
                    if digest != "sha256:" + expected_sha[name]:
                        problems.append(f"{name} 摘要不符：{digest}")
                else:
                    problems.append(f"{name} 缺少 digest（无法在公开前核对摘要）")
    return problems
