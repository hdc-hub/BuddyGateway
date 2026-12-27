#!/usr/bin/env bash
set -euo pipefail

# Never write __pycache__/*.pyc into the source tree during release tasks.
export PYTHONDONTWRITEBYTECODE=1

# =============================================================================
# 从指定的已签名 App 生成发布包：
#   BuddyGateway-v<VER>-macOS-arm64.dmg
#   BuddyGateway-v<VER>-macOS-arm64.zip
#   SHA256SUMS.txt
#
# 用法：
#   scripts/package-release.sh [--app /path/to/BuddyGateway.app] [--out DIR]
#
# 目录变量：
#   BUDDY_APP            已签名 App；默认读取 $BUDDY_BUILD_DIR/last-build.path，
#                        否则使用 $BUDDY_APP_OUT/BuddyGateway.app
#   BUDDY_RELEASE_DIR    输出目录；默认 ~/Downloads/BuddyGateway-Releases/<VERSION>
#   BUDDY_BUILD_DIR      编译缓存（查找上次构建产物）；默认 $TMPDIR/BuddyGateway.build-<UID>
#
# 同一份输入 App 只打包一次；脚本不会重新编译或修改该 App。
# =============================================================================

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
VERSION="$(tr -d '[:space:]' < "$ROOT/VERSION")"
BUILD_DIR="${BUDDY_BUILD_DIR:-${TMPDIR:-/tmp}/BuddyGateway.build-$UID}"
RELEASE_DIR="${BUDDY_RELEASE_DIR:-$HOME/Downloads/BuddyGateway-Releases/$VERSION}"
APP_SRC="${BUDDY_APP:-}"
ARCH="arm64"
BASE="BuddyGateway-v${VERSION}-macOS-${ARCH}"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --app) APP_SRC="${2:-}"; shift 2 ;;
    --out) RELEASE_DIR="${2:-}"; shift 2 ;;
    -h|--help) sed -n '2,20p' "$0"; exit 0 ;;
    *) echo "ERROR: 未知参数 $1" >&2; exit 2 ;;
  esac
done

if [[ -z "$APP_SRC" ]]; then
  if [[ -f "$BUILD_DIR/last-build.path" ]]; then
    APP_SRC="$(cat "$BUILD_DIR/last-build.path")"
  else
    # Find a sibling APP run directory like build-app.sh does.
    for C in "$(cd "$ROOT/../.." && pwd)/APP/BuddyGateway.app" "$(cd "$ROOT/.." && pwd)/APP/BuddyGateway.app"; do
      [[ -d "$C" ]] && APP_SRC="$C" && break
    done
  fi
fi
[[ -n "$APP_SRC" && -d "$APP_SRC" ]] || { echo "ERROR: 找不到已签名 App，请先执行 scripts/build-app.sh --build-only 或传入 --app" >&2; exit 1; }
APP_SRC="$(python3 -c 'import os,sys; print(os.path.realpath(sys.argv[1]))' "$APP_SRC")"

# Normalize output dir and reject any overlap with source, build cache,
# formal run directory/data directory or an App bundle. All comparisons use
# real paths (symlinks resolved) and path-component boundaries.
RELEASE_DIR="$(python3 - "$ROOT" "$RELEASE_DIR" "$BUILD_DIR" "$APP_SRC" "${BUDDY_APP_OUT:-}" "${BUDDY_GATEWAY_DATA_DIR:-}" <<'PY'
import os, sys
from pathlib import Path

def norm(p: str) -> Path:
    return Path(os.path.realpath(os.path.expanduser(p)))

def inside(child: Path, parent: Path) -> bool:
    return child == parent or parent in child.parents

root, out, build, app = (norm(x) for x in sys.argv[1:5])
# Data locations that must never contain release artifacts:
# explicit env, the sibling BuddyGatewayData of the app, and the standard dir.
sibling_data = app.parent / "BuddyGatewayData"
standard_data = Path.home() / "Library" / "Application Support" / "BuddyGateway"
protected_dirs = [sibling_data, standard_data]
for x in sys.argv[5:7]:
    if x.strip():
        protected_dirs.append(norm(x))
if inside(out, root) or inside(root, out):
    sys.exit("ERROR: 发布目录必须与源码树完全分离")
if inside(out, build) or inside(build, out):
    sys.exit("ERROR: 发布目录与编译缓存目录不能重叠")
if inside(out, app) or inside(app, out):
    sys.exit("ERROR: 发布目录不能是 App 包本身、位于 App 包内部或包含 App 包")
if out.name.endswith(".app") or ".app" in out.parts:
    sys.exit("ERROR: 发布目录不能是 App 包")
for extra in protected_dirs:
    if inside(out, extra) or inside(extra, out):
        sys.exit(f"ERROR: 发布目录不能与运行数据目录重叠：{extra}")
if out.exists() and not out.is_dir():
    sys.exit(f"ERROR: 发布目录路径不是目录：{out}")
print(out)
PY
)"
mkdir -p "$RELEASE_DIR"

echo "版本     : $VERSION"
echo "输入 App : $APP_SRC"
echo "发布目录 : $RELEASE_DIR"

# Verify the input pipeline: signed, arm64, expected version. Uses the
# metadata-aware strict check of install-app.py so desktop-sync FinderInfo on the
# formal directory is not mistaken for signature tampering.
python3 - "$APP_SRC" "$VERSION" "$ROOT" <<'PY'
import importlib.util, plistlib, sys
from pathlib import Path
app, version, root = Path(sys.argv[1]), sys.argv[2], Path(sys.argv[3])
spec = importlib.util.spec_from_file_location("buddy_installer", root / "scripts" / "install-app.py")
mod = importlib.util.module_from_spec(spec); spec.loader.exec_module(mod)
info = plistlib.loads((app/"Contents/Info.plist").read_bytes())
if info.get("CFBundleShortVersionString") != version:
    sys.exit(f"ERROR: App 版本 {info.get('CFBundleShortVersionString')} 与 VERSION {version} 不一致")
if info.get("CFBundleIdentifier") != "com.hdc.buddygateway":
    sys.exit("ERROR: App Bundle ID 不匹配")
sig = mod.signature_check(app)
if not sig["ok"]:
    sys.exit(f"ERROR: 输入 App 签名校验失败：\n{sig['detail']}")
for key in ("CFBundleVersion", "SourceRevision", "BuildTime"):
    if not info.get(key):
        sys.exit(f"ERROR: Info.plist 缺少 {key}")
if sig.get("metadata_detritus"):
    print("提示：输入 App 位于同步目录，严格校验使用了去 FinderInfo 元数据的副本（签名内容通过）")
print(f"输入 App : v{info['CFBundleShortVersionString']} build {info['CFBundleVersion']} （{info['SourceRevision']}）")
PY

DMG_PATH="$RELEASE_DIR/${BASE}.dmg"
ZIP_PATH="$RELEASE_DIR/${BASE}.zip"
SUMS_PATH="$RELEASE_DIR/SHA256SUMS.txt"
# Refuse stale artifacts from a different build silently: they are regenerated below.
WORK="$(mktemp -d "${TMPDIR:-/tmp}/BuddyGateway-package.XXXXXX")"
MOUNT_POINT=""
cleanup() {
  if [[ -n "$MOUNT_POINT" ]]; then
    hdiutil detach "$MOUNT_POINT" -force >/dev/null 2>&1 || true
  fi
  rm -rf "$WORK"
}
trap cleanup EXIT

echo "==> Preparing staging folder..."
SRC_DIR="$WORK/dmgroot"
mkdir -p "$SRC_DIR"
ditto --norsrc "$APP_SRC" "$SRC_DIR/BuddyGateway.app"
# A regular symlink to /Applications gives the standard drag-to-install target.
ln -s /Applications "$SRC_DIR/Applications"
# Hidden background folder? Keep the background outside the visible root.
mkdir -p "$WORK/bg"
swift "$ROOT/scripts/make-dmg-background.swift" 640 400 > "$WORK/bg/background.png"
# .background is a Finder-only hidden folder; bash dotglob is off so remove it from visible check later.
mkdir -p "$SRC_DIR/.background"
cp "$WORK/bg/background.png" "$SRC_DIR/.background/background.png"

echo "==> Creating writable image for Finder layout..."
RW_DMG="$WORK/rw.dmg"
hdiutil create -volname "BuddyGateway" -srcfolder "$SRC_DIR" -ov -format UDRW -fs HFS+ "$RW_DMG" >/dev/null
# Finder only addresses volumes mounted under /Volumes by their volume name,
# so attach without an explicit -mountpoint (the image is expected to appear
# as /Volumes/BuddyGateway; a stray pre-existing mount is detached below).
MOUNT_POINT="/Volumes/BuddyGateway"
if hdiutil info | grep -q "image-path.*$(basename "$RW_DMG")" || [[ -d "$MOUNT_POINT" ]]; then
  echo "ERROR: $MOUNT_POINT 已存在或已被挂载，请先卸载同名卷" >&2; exit 1
fi
hdiutil attach "$RW_DMG" -nobrowse -readwrite >/dev/null
for i in $(seq 1 20); do [[ -d "$MOUNT_POINT" ]] && break; sleep 0.2; done
[[ -d "$MOUNT_POINT" ]] || { echo "ERROR: DMG 未挂载到 $MOUNT_POINT" >&2; exit 1; }

echo "==> Configuring Finder window (640x400 light layout)..."
# Finder needs an active GUI session; in headless runs the window layout is skipped
# and a standard drag-to-install DMG is still produced.
FINDER_OUT="$WORK/finder.out"
if osascript >"$FINDER_OUT" 2>&1 <<'APPLESCRIPT'
tell application "Finder"
    tell disk "BuddyGateway"
        open
        set current view of container window to icon view
        set toolbar visible of container window to false
        set statusbar visible of container window to false
        set the bounds of container window to {200, 200, 840, 600}
        set viewOptions to the icon view options of container window
        set arrangement of viewOptions to not arranged
        set icon size of viewOptions to 96
        set background picture of viewOptions to file ".background:background.png"
        set position of item "BuddyGateway.app" of container window to {165, 185}
        set position of item "Applications" of container window to {475, 185}
        close
        open
        update without registering applications
        delay 1
        close
    end tell
end tell
APPLESCRIPT
then
  # Ensure Finder's .DS_Store is on disk before detaching.
  sync
  sleep 1
else
  echo "警告：Finder 布局脚本失败（可能无 GUI 会话），使用标准拖拽布局继续" >&2
  sed 's/^/  Finder: /' "$FINDER_OUT" >&2 || true
fi
hdiutil detach "$MOUNT_POINT" >/dev/null || { hdiutil detach "$MOUNT_POINT" -force >/dev/null; }
MOUNT_POINT=""

echo "==> Compressing DMG (UDZO, zlib)..."
rm -f "$DMG_PATH"
hdiutil convert "$RW_DMG" -format UDZO -imagekey zlib-level=9 -o "$DMG_PATH" >/dev/null

echo "==> Creating ZIP (ditto preserves bundle, permissions and signature)..."
rm -f "$ZIP_PATH"
ditto -c -k --keepParent --norsrc "$APP_SRC" "$ZIP_PATH"

echo "==> Writing SHA256SUMS.txt..."
( cd "$RELEASE_DIR" && shasum -a 256 "${BASE}.dmg" "${BASE}.zip" > SHA256SUMS.txt && shasum -a 256 -c SHA256SUMS.txt )

echo
echo "==> Release artifacts:"
ls -lh "$DMG_PATH" "$ZIP_PATH" "$SUMS_PATH"
