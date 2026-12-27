#!/usr/bin/env bash
set -euo pipefail

# Never write __pycache__/*.pyc into the source tree during release tasks.
export PYTHONDONTWRITEBYTECODE=1

# =============================================================================
# BuddyGateway 发布编排
#
#   ./scripts/release.sh --dry-run   完整本地预检：在独立临时目录完成测试、
#                                    构建、打包、一致性/签名/隐私校验。不替换
#                                    正式版、不写正式发布目录、不推送、不发布。
#   ./scripts/release.sh --publish   正式执行：在当前干净提交上构建同一份产物，
#                                    更新本机 App、推送 main 与标签、创建草稿
#                                    Release、核验附件并公开为 Latest。
#
# 未知参数报错退出。只有 --publish 会修改正式 App、Git 远端或 GitHub。
#
# 目录变量：
#   BUDDY_APP_OUT           正式 App 输出目录，默认检测到的运行目录
#   BUDDY_BUILD_DIR         编译缓存，默认 $TMPDIR/BuddyGateway.build-<UID>
#   BUDDY_RELEASE_DIR       --publish 的本地交付目录，默认
#                           ~/Downloads/BuddyGateway-Releases/<VERSION>
#                           （--dry-run 始终使用自动创建的隔离临时目录，
#                            传入的 BUDDY_RELEASE_DIR 会被忽略并明确提示）
#   BUDDY_GATEWAY_DATA_DIR  自定义数据目录（仅验证用；默认自动识别）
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
DEFAULT_RUN_DIR=""
for C in "$(cd "$ROOT/../.." && pwd)/APP" "$(cd "$ROOT/.." && pwd)/APP"; do
  if [[ -d "$C" && ( -d "$C/BuddyGateway.app" || -d "$C/BuddyGatewayData" ) ]]; then DEFAULT_RUN_DIR="$C"; break; fi
done
APP_OUT_DIR="${BUDDY_APP_OUT:-${DEFAULT_RUN_DIR:-$ROOT/../BuddyGateway-Run}}"
TARGET_APP="$APP_OUT_DIR/BuddyGateway.app"
REPO_SLUG="hdc-hub/BuddyGateway"

say() { printf '\n==> %s\n' "$*"; }
die() { printf 'ERROR: %s\n' "$*" >&2; exit 1; }

# The build that --publish installs and ships must be produced by this run from
# the clean HEAD. Reusing a prebuilt App is intentionally not supported in
# --publish (no BUDDY_APP override), so the binary is provably tied to HEAD.

# ---------- dry-run isolation setup (before touching anything) ----------
DRY_BUILD_DIR=""
DRY_RELEASE_DIR=""
if [[ "$MODE" == "dry-run" ]]; then
  if [[ -n "${BUDDY_RELEASE_DIR:-}" ]]; then
    echo "提示：--dry-run 始终写入隔离临时目录，忽略 BUDDY_RELEASE_DIR=${BUDDY_RELEASE_DIR}" >&2
  fi
  DRY_ROOT="$(mktemp -d "${TMPDIR:-/tmp}/BuddyGateway-dryrun.XXXXXX")"
  DRY_RELEASE_DIR="$DRY_ROOT/release"
  # Separate build directory, but reuse the existing read-only compiler cache
  # locations if present so the dry-run does not recompile the whole world.
  DRY_BUILD_DIR="$DRY_ROOT/build"
  mkdir -p "$DRY_RELEASE_DIR" "$DRY_BUILD_DIR"
  if [[ -d "$BUILD_DIR/go-cache" ]]; then mkdir -p "$DRY_BUILD_DIR/go-cache"; cp -R "$BUILD_DIR/go-cache/." "$DRY_BUILD_DIR/go-cache/" 2>/dev/null || true; fi
  if [[ -d "$BUILD_DIR/go-mod" ]]; then mkdir -p "$DRY_BUILD_DIR/go-mod"; cp -R "$BUILD_DIR/go-mod/." "$DRY_BUILD_DIR/go-mod/" 2>/dev/null || true; fi
  if [[ -d "$BUILD_DIR/swiftpm-cache" ]]; then mkdir -p "$DRY_BUILD_DIR/swiftpm-cache"; cp -R "$BUILD_DIR/swiftpm-cache/." "$DRY_BUILD_DIR/swiftpm-cache/" 2>/dev/null || true; fi
  RELEASE_DIR="$DRY_RELEASE_DIR"
  BUILD_DIR="$DRY_BUILD_DIR"
  BUILD_APP_OUT="$DRY_ROOT/appout"
else
  RELEASE_DIR="${BUDDY_RELEASE_DIR:-$HOME/Downloads/BuddyGateway-Releases/${VERSION}}"
  BUILD_APP_OUT="$APP_OUT_DIR"
fi

# Swift test scratch/cache/config/security dirs must stay outside the source tree
# (swift test without --scratch-path writes macos/.build). Remove them on exit.
SWIFT_TEST_TMP="$(mktemp -d "${TMPDIR:-/tmp}/BuddyGateway-swifttest.XXXXXX")"
SWIFT_TEST_SCRATCH="$SWIFT_TEST_TMP/scratch"
mkdir -p "$SWIFT_TEST_SCRATCH" "$SWIFT_TEST_TMP/cache" "$SWIFT_TEST_TMP/config" "$SWIFT_TEST_TMP/security"
cleanup_all() {
  local rc=$?
  if [[ -n "${SWIFT_TEST_TMP:-}" && -d "$SWIFT_TEST_TMP" ]]; then rm -rf "$SWIFT_TEST_TMP"; fi
  if [[ -n "${DRY_ROOT:-}" && -d "$DRY_ROOT" ]]; then rm -rf "$DRY_ROOT"; fi
  exit $rc
}
trap cleanup_all EXIT

# Fingerprint of every file/dir entry under the source tree (excluding only .git,
# which git fetch/status legitimately touch). Includes ignored files such as
# macos/.build, .DS_Store and __pycache__.
tree_snapshot() {
  python3 -B - "$ROOT" <<'SNAP_PY'
import hashlib, os, sys
from pathlib import Path
root = Path(sys.argv[1])
items = []
for base, dirs, files in os.walk(root):
    rel_base = Path(base).relative_to(root)
    dirs[:] = [d for d in dirs if not (rel_base == Path('.') and d == '.git')]
    for d in dirs:
        rel = str(rel_base / d)
        items.append((rel, 'dir'))
    for f in files:
        p = Path(base) / f
        st = p.lstat()
        items.append((str(rel_base / f), f'{st.st_size}:{st.st_mtime_ns}:{int(p.is_symlink())}'))
items.sort()
print(hashlib.sha256(repr(items).encode()).hexdigest())
SNAP_PY
}

# Check overlap of the chosen release dir against source, cache, formal app,
# data directory and the App bundle before creating or deleting anything.
RELEASE_DIR="$(python3 - "$ROOT" "$RELEASE_DIR" "$BUILD_DIR" "${TARGET_APP}" "${APP_OUT_DIR}" "${BUDDY_GATEWAY_DATA_DIR:-}" <<'PY'
import os, sys
from pathlib import Path
def norm(p): return Path(os.path.realpath(os.path.expanduser(p)))
def inside(c,p): return c==p or p in c.parents
root, out, build, target_app, app_out = (norm(x) for x in sys.argv[1:6])
extra = [Path(os.path.realpath(os.path.expanduser(x))) for x in sys.argv[6:7] if x.strip()]
protected = [target_app, app_out, target_app.parent / "BuddyGatewayData",
             Path.home() / "Library/Application Support/BuddyGateway"] + extra
if inside(out, root) or inside(root, out): sys.exit("ERROR: 发布目录必须与源码树完全分离")
if inside(out, build) or inside(build, out): sys.exit("ERROR: 发布目录与编译缓存不能重叠")
if inside(out, target_app) or inside(target_app, out): sys.exit("ERROR: 发布目录不能与正式 App 重叠")
for p in protected:
    if inside(out, p) or inside(p, out): sys.exit(f"ERROR: 发布目录不能与运行目录/数据目录重叠：{p}")
if out.name.endswith(".app") or ".app" in out.parts: sys.exit("ERROR: 发布目录不能是 App 包")
if out.exists() and not out.is_dir(): sys.exit(f"ERROR: 发布目录不是目录：{out}")
print(out)
PY
)"
mkdir -p "$RELEASE_DIR"

APP_OUT_DIR_ABS="$(python3 -c 'import os,sys; print(os.path.realpath(sys.argv[1]))' "$APP_OUT_DIR")"
TARGET_WAS_RUNNING=0
if pgrep -f "${TARGET_APP}/Contents/MacOS/BuddyGateway" >/dev/null 2>&1; then TARGET_WAS_RUNNING=1; fi

say "Release preflight (${MODE}) · ${VERSION}"
echo "源码树   : $ROOT"
echo "正式 App : ${TARGET_APP}（当前运行：$([[ "$TARGET_WAS_RUNNING" == 1 ]] && echo 是 || echo 否)）"
echo "编译缓存 : ${BUILD_DIR}"
echo "发布目录 : ${RELEASE_DIR}"
if [[ "$MODE" == "dry-run" ]]; then
  echo "隔离说明 : dry-run 临时目录 ${DRY_ROOT}，结束后自动删除；正式发布目录与正式 App 不会被写入"
fi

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
  git merge-base --is-ancestor origin/main HEAD || die "本地 main 落后或偏离 origin/main，请先同步后再发布"
  if git rev-parse -q --verify "refs/tags/$TAG" >/dev/null; then die "本地已存在标签 ${TAG}，拒绝覆盖"; fi
  if git ls-remote --exit-code --tags origin "refs/tags/$TAG" >/dev/null 2>&1; then die "远端已存在标签 ${TAG}，拒绝覆盖"; fi
  if gh release view "$TAG" -R "$REPO_SLUG" >/dev/null 2>&1; then die "GitHub 已存在 Release ${TAG}，拒绝覆盖"; fi
  gh auth status >/dev/null 2>&1 || die "gh 未登录或无权限"
else
  if [[ -n "$(git status --porcelain)" ]]; then
    echo "提示：dry-run 允许未提交工作区（构建报告标记 dirty），正式发布前需提交。"
  fi
fi
PUBLISH_COMMIT="$(git rev-parse HEAD)"
# Snapshot AFTER Phase 1 (git fetch may touch .git). Everything else in ROOT,
# tracked or ignored, must remain identical through build/package/smoke.
SOURCE_SNAPSHOT_BEFORE="$(tree_snapshot)"

# --- Phase 2: tests ---
say "2/7 Go tests, race detector, vet and Swift tests"
( cd "$ROOT/core" && go test -race -count=1 ./... && go vet ./... ) || die "Go 测试或静态检查失败"
( cd "$ROOT/macos" && swift test \
    --scratch-path "$SWIFT_TEST_SCRATCH" \
    --cache-path "$SWIFT_TEST_TMP/cache" \
    --config-path "$SWIFT_TEST_TMP/config" \
    --security-path "$SWIFT_TEST_TMP/security" ) || die "Swift 单元测试失败"

# --- Phase 3: one fresh build from current HEAD ---
say "3/7 Building signed app (single source: VERSION=${VERSION})"
BUDDY_APP_OUT="$BUILD_APP_OUT" BUDDY_BUILD_DIR="$BUILD_DIR" "$ROOT/scripts/build-app.sh" --build-only | tail -8
SRC_APP="$(python3 -c 'import os,sys; print(os.path.realpath(sys.argv[1]))' "$(cat "$BUILD_DIR/last-build.path")")"
REPORT_JSON="$BUILD_DIR/build-report.json"
if [[ "$MODE" == "publish" ]]; then
  python3 "$ROOT/scripts/lib/build_inputs.py" check "$REPORT_JSON" "$SRC_APP" "$VERSION" --commit "$PUBLISH_COMMIT" || die "构建报告与当前提交/源码指纹不一致，停止发布"
  [[ -z "$(git status --porcelain)" && "$(git rev-parse HEAD)" == "$PUBLISH_COMMIT" ]] || die "构建后工作区或 HEAD 发生变化，停止发布"
else
  # dry-run may be invoked from a dirty working tree; record that state in the
  # report but still verify the build matches the current tree fingerprint.
  python3 "$ROOT/scripts/lib/build_inputs.py" check "$REPORT_JSON" "$SRC_APP" "$VERSION" --commit "$PUBLISH_COMMIT" --allow-dirty || die "构建报告与当前源码指纹不一致，停止预演"
fi
python3 - "$REPORT_JSON" <<'PY'
import json, sys
r = json.load(open(sys.argv[1]))
print(f"Build identity: v{r['version']} · build {r['build']} · commit {r['commit'][:7]} · fingerprint {r['fingerprint']} · dirty={r['dirty']}")
PY

# --- Phase 4: package + verify (the same build) ---
say "4/7 Packaging DMG/ZIP/SHA256 and verifying"
rm -rf "$RELEASE_DIR/.staging"
BUDDY_BUILD_DIR="$BUILD_DIR" BUDDY_RELEASE_DIR="$RELEASE_DIR" "$ROOT/scripts/package-release.sh" --app "$SRC_APP" --out "$RELEASE_DIR" | tail -12
python3 "$ROOT/scripts/verify-release.py" --app "$SRC_APP" --release-dir "$RELEASE_DIR" --quiet || die "发布包一致性/签名/隐私校验失败"
python3 - "$RELEASE_DIR/verify-report.json" "$SRC_APP" <<'PY'
import json, plistlib, sys
from pathlib import Path
r = json.load(open(sys.argv[1]))
assert r["ok"], r["problems"]
a = Path(sys.argv[2])
info = plistlib.loads((a/"Contents/Info.plist").read_bytes())
r["appInfo"] = {k: info.get(k) for k in ("CFBundleShortVersionString", "CFBundleVersion", "SourceRevision", "BuildTime")}
Path(sys.argv[1]).write_text(json.dumps(r, ensure_ascii=False, indent=2) + "\n")
print("发布包校验通过：DMG/ZIP/SHA256/签名/隐私/版本一致")
PY

# --- Phase 5: isolated smoke from the exact built app ---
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
        if len(chans) < 4: sys.exit(f"渠道健康列表不完整：{len(chans)}")
        print(f"隔离内核通过：端口 {port}，{len(chans)} 个渠道健康入口；正常退出中")
    finally:
        if p.poll() is None:
            p.terminate()
            try: p.wait(timeout=10)
            except sp.TimeoutExpired: p.kill(); p.wait()
        if p.returncode not in (0, -15): sys.exit(f"内核退出码异常：{p.returncode}")
PY

SOURCE_SNAPSHOT_AFTER_SMOKE="$(tree_snapshot)"
if [[ "$SOURCE_SNAPSHOT_BEFORE" != "$SOURCE_SNAPSHOT_AFTER_SMOKE" ]]; then
  die "源码目录文件（含忽略文件/缓存）在测试/构建/打包过程中发生变化，拒绝继续"
fi

if [[ "$MODE" == "dry-run" ]]; then
  say "dry-run complete — formal app, data, release dir, source tree (incl. ignored files), git remote and GitHub untouched"
  echo "SOURCE_TREE_SNAPSHOT_MATCH=1"
  echo "DRY_RUN_OK version=${VERSION} commit=${PUBLISH_COMMIT} build=$(python3 -c 'import json;print(json.load(open("'"$REPORT_JSON"'"))["build"])')"
  echo "隔离构建产物：$SRC_APP"
  echo "隔离验证包：${RELEASE_DIR}（随临时目录自动清理）"
  exit 0
fi

# ============================ PUBLISH MODE ============================
# Final source check AFTER packaging and smoke tests, immediately BEFORE the
# installer is invoked. If HEAD moved or any source file (tracked, untracked or
# ignored) changed since the build, refuse to install the stale build.
say "6/7 Pre-install final source verification (before install-app.py)"
cd "$ROOT"
CURRENT_HEAD="$(git rev-parse HEAD)"
if [[ "$CURRENT_HEAD" != "$PUBLISH_COMMIT" ]]; then
  die "安装前 HEAD 已变化（期望 ${PUBLISH_COMMIT}，当前 ${CURRENT_HEAD}）：拒绝用旧提交构建替换本机 App"
fi
if [[ -n "$(git status --porcelain)" ]]; then
  die "安装前工作区出现未提交或未跟踪改动：拒绝安装"
fi
CURRENT_SNAPSHOT="$(tree_snapshot)"
if [[ "$CURRENT_SNAPSHOT" != "$SOURCE_SNAPSHOT_BEFORE" ]]; then
  die "安装前源码目录快照（含忽略文件）与构建前不一致：拒绝安装"
fi
python3 "$ROOT/scripts/lib/build_inputs.py" check "$REPORT_JSON" "$SRC_APP" "$VERSION" --commit "$PUBLISH_COMMIT" \
  || die "安装前构建报告/App/源码指纹复核失败：拒绝安装"

say "6/7 Installing the exact built app to ${TARGET_APP} and restoring state"
BUDDY_BUILD_DIR="$BUILD_DIR" BUDDY_GATEWAY_DATA_DIR="${BUDDY_GATEWAY_DATA_DIR:-}" python3 "$ROOT/scripts/install-app.py" "$SRC_APP" "$TARGET_APP" || die "本机安装失败，未推送或发布"
python3 "$ROOT/scripts/verify-release.py" --app "$SRC_APP" --release-dir "$RELEASE_DIR" --installed "$TARGET_APP" --quiet || die "安装后的一致性复核失败"
if pgrep -f "${TARGET_APP}/Contents/MacOS/BuddyGateway" >/dev/null 2>&1; then
  echo "本机安装版已启动运行（升级前运行状态已恢复）"
else
  echo "本机安装版未运行（升级前为关闭状态，保持关闭）"
fi
# Re-check HEAD and clean tree before creating tag/pushing.
cd "$ROOT"
[[ "$(git rev-parse HEAD)" == "$PUBLISH_COMMIT" && -z "$(git status --porcelain)" ]] || die "安装后源码提交或工作区发生变化，停止推送与发布"
[[ "$(tree_snapshot)" == "$SOURCE_SNAPSHOT_BEFORE" ]] || die "安装后源码目录快照（含忽略文件）发生变化，停止推送与发布"

say "7/7 Pushing commit/tag and creating GitHub Release ${TAG}"
git tag -a "$TAG" -m "BuddyGateway ${TAG}"
git push origin main
git push origin "$TAG"
REMOTE_MAIN="$(git ls-remote origin refs/heads/main | awk '{print $1}')"
REMOTE_TAG_COMMIT="$(git ls-remote origin "refs/tags/${TAG}^{}" | awk '{print $1}')"
[[ "$REMOTE_MAIN" == "$PUBLISH_COMMIT" && "$REMOTE_TAG_COMMIT" == "$PUBLISH_COMMIT" ]] || die "远端 main/tag 与本地提交不一致，停止发布（Release 未创建）"

NOTES_FILE="$BUILD_DIR/release-notes-${TAG}.md"
python3 - "$VERSION" "$ROOT/CHANGELOG.md" "$NOTES_FILE" <<'PY'
import sys
from pathlib import Path
sys.path.insert(0, str(Path.cwd() / "scripts"))
from lib.release_utils import render_release_notes
version, changelog, out = sys.argv[1], sys.argv[2], sys.argv[3]
Path(out).write_text(render_release_notes(version, changelog))
PY
# Release notes must be for this version, not hardcoded.
grep -q "BuddyGateway ${TAG}" "$NOTES_FILE" || die "Release 文案与版本 ${TAG} 不一致"

gh release create "$TAG" "$RELEASE_DIR/${BASE}.dmg" "$RELEASE_DIR/${BASE}.zip" "$RELEASE_DIR/SHA256SUMS.txt" \
  -R "$REPO_SLUG" --target "$PUBLISH_COMMIT" --draft --title "BuddyGateway ${TAG}" --notes-file "$NOTES_FILE" >/dev/null \
  || die "创建 GitHub 草稿 Release 失败；上传失败时草稿可能已存在，请用 gh release view '$TAG' 查看后重试上传"

# Gate: verify the draft (tag/target commit/title/body/all three assets
# uploaded with expected size and sha256 digest). Only a clean gate makes the
# release public; any mismatch exits non-zero and leaves it as a draft.
python3 "$ROOT/scripts/lib/publish_gate.py" draft "$TAG" "$RELEASE_DIR" "$PUBLISH_COMMIT" "$NOTES_FILE" "$REPO_SLUG" \
  || die "草稿核验失败：已保留草稿，未公开；修复/补传后可用 publish_gate.py 复验并公开"

# Public post-check: release is live, latest, targets the built commit and the
# downloadable assets match the local files byte-for-byte.
python3 "$ROOT/scripts/lib/publish_gate.py" public "$TAG" "$RELEASE_DIR" "$PUBLISH_COMMIT" "$REPO_SLUG" \
  || die "公开后复核失败：Release 已公开，请立即人工核查"

gh release view "$TAG" -R "$REPO_SLUG" --json name,tagName,isDraft,isPrerelease,url,assets \
  --jq '{name,tagName,isDraft,isPrerelease,url,assets:[.assets[]|{name,size,digest,state,url}]}'
