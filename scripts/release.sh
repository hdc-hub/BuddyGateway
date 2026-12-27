#!/usr/bin/env bash
set -euo pipefail

# =============================================================================
# BuddyGateway 发布编排
#
#   ./scripts/release.sh --dry-run   完整本地预检（测试、构建、打包、一致性/
#                                    签名/隐私验证），不替换正式版、不推送、不发布
#   ./scripts/release.sh --publish   正式执行：在同一构建产物上完成本机替换、
#                                    提交推送、标签、GitHub 草稿上传与公开发布
#
# 未知参数报错退出。只有 --publish 会修改正式 App、Git 远端或 GitHub。
#
# 目录变量：
#   BUDDY_APP_OUT           正式 App 输出目录，默认检测到的运行目录
#   BUDDY_BUILD_DIR         编译缓存，默认 $TMPDIR/BuddyGateway.build-<UID>
#   BUDDY_RELEASE_DIR       本地交付/发布目录，默认 ~/Downloads/BuddyGateway-Releases/<VERSION>
#   BUDDY_GATEWAY_DATA_DIR  自定义数据目录（仅验证用；默认自动识别）
#   BUDDY_APP               直接指定已签名 App（跳过构建，仅配合预检/打包排查）
# =============================================================================

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
MODE=""
for arg in "$@"; do
  case "$arg" in
    --dry-run) [[ -z "$MODE" ]] || { echo "ERROR: 只能指定一个模式" >&2; exit 2; }; MODE="dry-run" ;;
    --publish) [[ -z "$MODE" ]] || { echo "ERROR: 只能指定一个模式" >&2; exit 2; }; MODE="publish" ;;
    -h|--help) sed -n '2,24p' "$0"; exit 0 ;;
    *) echo "ERROR: 未知参数 ${arg}（支持：--dry-run / --publish）" >&2; exit 2 ;;
  esac
done
[[ -n "$MODE" ]] || { echo "ERROR: 必须指定 --dry-run 或 --publish" >&2; exit 2; }

VERSION="$(tr -d '[:space:]' < "$ROOT/VERSION")"
TAG="v${VERSION}"
BASE="BuddyGateway-${TAG}-macOS-arm64"
BUILD_DIR="${BUDDY_BUILD_DIR:-${TMPDIR:-/tmp}/BuddyGateway.build-$UID}"
RELEASE_DIR="${BUDDY_RELEASE_DIR:-$HOME/Downloads/BuddyGateway-Releases/${VERSION}}"
# Resolve the default run dir the same way build-app.sh does.
DEFAULT_RUN_DIR=""
for C in "$(cd "$ROOT/../.." && pwd)/APP" "$(cd "$ROOT/.." && pwd)/APP"; do
  if [[ -d "$C" && ( -d "$C/BuddyGateway.app" || -d "$C/BuddyGatewayData" ) ]]; then DEFAULT_RUN_DIR="$C"; break; fi
done
APP_OUT_DIR="${BUDDY_APP_OUT:-${DEFAULT_RUN_DIR:-$ROOT/../BuddyGateway-Run}}"
TARGET_APP="$APP_OUT_DIR/BuddyGateway.app"
REPO_SLUG="hdc-hub/BuddyGateway"

say() { printf '\n==> %s\n' "$*"; }
die() { printf 'ERROR: %s\n' "$*" >&2; exit 1; }

# --- Read-only inventory before anything changes (for the final report) ---
TARGET_WAS_RUNNING=0
if pgrep -f "${TARGET_APP}/Contents/MacOS/BuddyGateway" >/dev/null 2>&1; then TARGET_WAS_RUNNING=1; fi
APP_OUT_DIR_ABS="$(python3 -c 'import os,sys; print(os.path.realpath(sys.argv[1]))' "$APP_OUT_DIR")"
RELEASE_DIR="$(python3 - "$ROOT" "$RELEASE_DIR" <<'PY'
import os, sys
from pathlib import Path
root = Path(sys.argv[1]).resolve(); out = Path(sys.argv[2]).expanduser().resolve()
if out == root or root in out.parents:
    sys.exit("ERROR: 发布目录必须位于源码树之外")
if out.name != os.environ.get("BUDDY_RELEASE_DIR", out.name) and False:
    pass
print(out)
PY
)"
mkdir -p "$RELEASE_DIR"

say "Release preflight (${MODE}) · ${VERSION}"
echo "源码树   : $ROOT"
echo "正式 App : ${TARGET_APP}（当前运行：$([[ "$TARGET_WAS_RUNNING" == 1 ]] && echo 是 || echo 否)）"
echo "编译缓存 : $BUILD_DIR"
echo "发布目录 : $RELEASE_DIR"

# --- Phase 1: repository state ---
say "1/7 Repository checks"
cd "$ROOT"
[[ -f README.md && -f CHANGELOG.md ]] || die "缺少 README.md 或 CHANGELOG.md"
grep -q "$VERSION" README.md || die "README.md 未包含版本号 $VERSION"
grep -qE "(^|\[)$VERSION(\]|$)|## $VERSION" CHANGELOG.md || die "CHANGELOG.md 未包含版本 $VERSION"
[[ "$(git branch --show-current)" == "main" ]] || die "当前不在 main 分支"
if [[ "$MODE" == "publish" ]]; then
  [[ -z "$(git status --porcelain)" ]] || die "发布模式下工作区必须干净：请先提交本次发布内容（docs/tests/scripts）再运行 --publish"
  git fetch origin main --quiet
  # Local main may be ahead of origin/main (it contains the release commit to push),
  # but must never be behind or diverged from it.
  git merge-base --is-ancestor origin/main HEAD || die "本地 main 落后或偏离 origin/main，请先同步后再发布"
  if git rev-parse -q --verify "refs/tags/$TAG" >/dev/null; then die "本地已存在标签 ${TAG}，拒绝覆盖"; fi
  if git ls-remote --exit-code --tags origin "refs/tags/$TAG" >/dev/null 2>&1; then die "远端已存在标签 ${TAG}，拒绝覆盖"; fi
  if gh release view "$TAG" -R "$REPO_SLUG" >/dev/null 2>&1; then die "GitHub 已存在 Release ${TAG}，拒绝覆盖"; fi
  gh auth status >/dev/null 2>&1 || die "gh 未登录或无权限"
else
  if [[ -n "$(git status --porcelain)" ]]; then
    echo "提示：dry-run 允许未提交工作区（将标记为 dirty 构建号），正式发布前需提交。"
  fi
fi

# --- Phase 2: tests ---
say "2/7 Go tests, race detector, vet and Swift tests"
( cd "$ROOT/core" && go test -race -count=1 ./... && go vet ./... ) || die "Go 测试或静态检查失败"
( cd "$ROOT/macos" && swift test ) || die "Swift 单元测试失败"

# --- Phase 3: one official build ---
say "3/7 Building signed app (single source: VERSION=${VERSION})"
if [[ -n "${BUDDY_APP:-}" ]]; then
  [[ -d "$BUDDY_APP" ]] || die "BUDDY_APP 不存在"
  SRC_APP="$(python3 -c 'import os,sys; print(os.path.realpath(sys.argv[1]))' "$BUDDY_APP")"
  echo "使用已签名 App：$SRC_APP"
else
  BUDDY_APP_OUT="$APP_OUT_DIR" BUDDY_BUILD_DIR="$BUILD_DIR" "$ROOT/scripts/build-app.sh" --build-only | tail -8
  SRC_APP="$(python3 -c 'import os,sys; print(os.path.realpath(sys.argv[1]))' "$(cat "$BUILD_DIR/last-build.path")")"
fi
REPORT_JSON="$BUILD_DIR/build-report.json"
[[ -f "$REPORT_JSON" ]] || die "缺少构建报告 $REPORT_JSON"
python3 - "$SRC_APP" "$REPORT_JSON" "$VERSION" <<'PY'
import json, plistlib, sys
from pathlib import Path
app, rep, version = Path(sys.argv[1]), json.load(open(sys.argv[2])), sys.argv[3]
info = plistlib.loads((app/"Contents/Info.plist").read_bytes())
assert info["CFBundleShortVersionString"] == version == rep["version"], "version mismatch"
assert info["CFBundleVersion"] == rep["build"], "build number mismatch"
assert info["SourceRevision"] == rep["sourceRevision"], "source revision mismatch"
print(f"Build identity: v{info['CFBundleShortVersionString']} · build {info['CFBundleVersion']} · {info['SourceRevision']}")
PY

# --- Phase 4: package + verify (same artifact) ---
say "4/7 Packaging DMG/ZIP/SHA256 and verifying"
rm -rf "$RELEASE_DIR/.staging"
BUDDY_BUILD_DIR="$BUILD_DIR" BUDDY_RELEASE_DIR="$RELEASE_DIR" "$ROOT/scripts/package-release.sh" --app "$SRC_APP" --out "$RELEASE_DIR" | tail -12
python3 "$ROOT/scripts/verify-release.py" --app "$SRC_APP" --release-dir "$RELEASE_DIR" --quiet || die "发布包一致性/签名/隐私校验失败"
python3 - "$RELEASE_DIR/verify-report.json" <<'PY'
import json, sys
r = json.load(open(sys.argv[1]))
assert r["ok"], r["problems"]
print("发布包校验通过：DMG/ZIP/SHA256/签名/隐私/版本一致")
PY

# --- Phase 5: smoke-boot isolated core from the exact built app ---
say "5/7 Isolated smoke test of the exact built app"
python3 - "$SRC_APP" <<'PY'
import json, os, socket, subprocess as sp, sys, tempfile, time
from pathlib import Path
app = Path(sys.argv[1])
with tempfile.TemporaryDirectory(prefix="BuddyGateway-smoke-", dir="/private/tmp") as tmp:
    data = Path(tmp) / "data"; data.mkdir(mode=0o700)
    s = socket.socket(); s.bind(("127.0.0.1", 0)); port = s.getsockname()[1]; s.close()
    (data/"config.json").write_text(json.dumps({"host":"127.0.0.1","port":port,"requireApiKey":True}))
    p = sp.Popen([str(app/"Contents/Resources/buddy-core"), "--data-dir", str(data), "--socket", str(data/"admin.sock")], stdout=sp.DEVNULL, stderr=sp.DEVNULL)
    try:
        ok = False
        for _ in range(100):
            if p.poll() is not None: break
            try:
                st = json.loads(sp.check_output(["curl","-q","-fs","--max-time","1","--noproxy","*","--unix-socket",str(data/"admin.sock"),"http://localhost/admin/status"]))
                if st.get("running") and not st.get("usageWarning"): ok = True; break
            except Exception: pass
            time.sleep(0.2)
        if not ok: sys.exit("隔离内核未通过健康检查")
        health = json.loads(sp.check_output(["curl","-q","-fs","--max-time","2","--noproxy","*",f"http://127.0.0.1:{port}/health"]))
        chans = health.get("channels", [])
        if not any("/qwenwork-intl/health" in c for c in chans): sys.exit("四渠道健康列表缺失")
        print(f"隔离内核通过：端口 {port}，{len(chans)} 个渠道健康入口；正常退出中")
    finally:
        if p.poll() is None:
            p.terminate()
            try: p.wait(timeout=10)
            except sp.TimeoutExpired: p.kill(); p.wait()
        if p.returncode not in (0, -15): sys.exit(f"内核退出码异常：{p.returncode}")
PY

if [[ "$MODE" == "dry-run" ]]; then
  say "dry-run complete — formal app, git remote and GitHub untouched"
  echo "DRY_RUN_OK version=${VERSION} build=$(python3 -c 'import json;print(json.load(open("'"$REPORT_JSON"'"))["build"])')"
  echo "构建产物：$SRC_APP"
  echo "本地验证包：${RELEASE_DIR}（仅供预检，正式发布将使用干净提交重新构建的产物）"
  exit 0
fi

# ============================ PUBLISH MODE ============================
# The build above was produced from the clean committed tree required in phase 1.
say "6/7 Installing the exact built app to $TARGET_APP and restoring state"
BUDDY_GATEWAY_DATA_DIR="${BUDDY_GATEWAY_DATA_DIR:-}" python3 "$ROOT/scripts/install-app.py" "$SRC_APP" "$TARGET_APP" || die "本机安装失败，未推送或发布"
python3 "$ROOT/scripts/verify-release.py" --app "$SRC_APP" --release-dir "$RELEASE_DIR" --installed "$TARGET_APP" --quiet || die "安装后的一致性复核失败"
# Verify resolved data path after install.
if pgrep -f "${TARGET_APP}/Contents/MacOS/BuddyGateway" >/dev/null 2>&1; then
  echo "本机安装版已启动运行（升级前运行状态已恢复）"
else
  echo "本机安装版未运行（升级前为关闭状态，保持关闭）"
fi

say "7/7 Pushing commit/tag and creating GitHub Release $TAG"
cd "$ROOT"
git tag -a "$TAG" -m "BuddyGateway ${TAG}"
git push origin main
git push origin "$TAG"
# Verify remote refs match the built commit.
REMOTE_MAIN="$(git ls-remote origin refs/heads/main | awk '{print $1}')"
REMOTE_TAG_COMMIT="$(git ls-remote origin "refs/tags/${TAG}^{}" | awk '{print $1}')"
LOCAL="$(git rev-parse HEAD)"
[[ "$REMOTE_MAIN" == "$LOCAL" && "$REMOTE_TAG_COMMIT" == "$LOCAL" ]] || die "远端 main/tag 与本地提交不一致，停止发布（Release 未创建）"

NOTES_FILE="$BUILD_DIR/release-notes-${TAG}.md"
cat > "$NOTES_FILE" <<'NOTES'
**BuddyGateway v1.2.0**

BuddyGateway 是一款 macOS 本地 AI 网关，可在一个原生桌面应用中管理 WorkBuddy、WorkBuddy AI、QwenWork 国内站和 QwenWork 国际站，将已有账号接入兼容客户端。

支持四渠道独立管理、多账号调度和拖拽排序、模型目录同步及探测、OpenAI 和 Anthropic 兼容接口、流式响应、Token 统计、调用详情和积分变化记录。各渠道可用能力以实际模型与账号权限为准。

**系统要求**　macOS 14.0 或更高版本，Apple Silicon。无需安装 Go 或 Swift。

**标准安装**　下载并打开 DMG，将 BuddyGateway 拖入 Applications，启动后添加自己的账号。

**便携使用**　解压 ZIP，将 App 放入普通可写目录运行。升级便携版时退出应用，只替换 App，保留同级的 BuddyGatewayData 文件夹。

**首次运行**　当前采用本地签名，尚未进行 Apple Developer ID 签名及公证。请确认下载来源，使用 SHA256SUMS.txt 校验文件，并参考 README 的首次运行说明。

**文件校验**　在下载目录执行 `shasum -a 256 -c SHA256SUMS.txt`。
NOTES

gh release create "$TAG" "$RELEASE_DIR/${BASE}.dmg" "$RELEASE_DIR/${BASE}.zip" "$RELEASE_DIR/SHA256SUMS.txt" \
  -R "$REPO_SLUG" --target "$LOCAL" --draft --title "BuddyGateway ${TAG}" --notes-file "$NOTES_FILE" >/dev/null \
  || die "创建 GitHub 草稿 Release 失败；上传失败时草稿可能已存在，请用 gh release view '$TAG' 查看后重试上传"
# Verify draft before publishing.
python3 - "$TAG" "$RELEASE_DIR" <<'PY'
import json, subprocess as sp, sys
tag, rel = sys.argv[1], sys.argv[2]
r = json.loads(sp.check_output(["gh", "release", "view", tag, "-R", "hdc-hub/BuddyGateway", "--json", "isDraft,tagName,assets,name"]))
assets = sorted(a["name"] for a in r["assets"])
want = sorted(["BuddyGateway-" + tag + "-macOS-arm64.dmg", "BuddyGateway-" + tag + "-macOS-arm64.zip", "SHA256SUMS.txt"])
if not r["isDraft"]: sys.exit("Release 不是草稿状态")
if assets != want: sys.exit(f"草稿附件不符：{assets}")
print("草稿附件核验通过：" + ", ".join(assets))
PY
gh release edit "$TAG" -R "$REPO_SLUG" --draft=false --latest=true --prerelease=false --title "BuddyGateway ${TAG}" --notes-file "$NOTES_FILE"

say "Published ${TAG}"
gh release view "$TAG" -R "$REPO_SLUG" --json url,isDraft,isPrerelease,isLatest,tagName,assets \
  --jq '{url, isDraft, isPrerelease, isLatest, tagName, assets: [.assets[] | {name, size, url: .url}]}'
