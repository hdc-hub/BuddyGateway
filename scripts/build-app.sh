#!/bin/bash
set -euo pipefail

# Never write __pycache__/*.pyc into the source tree during release tasks.
export PYTHONDONTWRITEBYTECODE=1

# =============================================================================
# BuddyGateway 构建与安装
#
#   ./scripts/build-app.sh --build-only   只构建 App（不替换本机 App）
#   ./scripts/build-app.sh                构建并更新本机 App（先临时备份，失败回滚）
#
# 目录隔离：
#   源码树           ROOT
#   产物目录         BUDDY_APP_OUT（默认：检测到的运行目录或 ../BuddyGateway-Run）
#   编译缓存         BUDDY_BUILD_DIR（默认：$TMPDIR/BuddyGateway.build-<UID>）
#   数据目录         BUDDY_GATEWAY_DATA_DIR（仅安装器/健康检查参考，不写入）
#   发布目录         BUDDY_RELEASE_DIR（由 package-release.sh / release.sh 使用）
#
# 版本唯一来源：仓库根目录 VERSION。构建号继续使用时间戳。
# =============================================================================

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
APP_NAME="BuddyGateway"
BUILD_ONLY=0
for arg in "$@"; do
  case "$arg" in
    --build-only) BUILD_ONLY=1 ;;
    -h|--help) sed -n '2,20p' "$0"; exit 0 ;;
    *) echo "ERROR: 未知参数 ${arg}（支持：--build-only）" >&2; exit 2 ;;
  esac
done

if [[ ! -f "$ROOT/VERSION" ]]; then
  echo "ERROR: 缺少 VERSION 文件" >&2; exit 1
fi
VERSION="$(tr -d '[:space:]' < "$ROOT/VERSION")"
if [[ ! "$VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "ERROR: VERSION 格式无效：${VERSION}（应为 X.Y.Z）" >&2; exit 1
fi
if [[ ! -f "$ROOT/README.md" ]] || ! grep -q "$VERSION" "$ROOT/README.md"; then
  echo "ERROR: README.md 中未找到版本号 ${VERSION}，请先更新文档" >&2; exit 1
fi
if [[ -f "$ROOT/CHANGELOG.md" ]] && ! grep -q "## \[$VERSION\]\|## $VERSION" "$ROOT/CHANGELOG.md"; then
  echo "ERROR: CHANGELOG.md 中未找到版本 $VERSION" >&2; exit 1
fi

# 优先定位与源码分离的 APP 运行目录，兼容旧目录名。
DEFAULT_RUN_DIR=""
for CANDIDATE in "$(cd "${ROOT}/../.." && pwd)/APP" "$(cd "${ROOT}/.." && pwd)/APP" "$(cd "${ROOT}/../.." && pwd)/opencode" "$(cd "${ROOT}/.." && pwd)/opencode"; do
  if [[ "${CANDIDATE##*/}" == APP && ! -d "${CANDIDATE}/BuddyGateway.app" && ! -d "${CANDIDATE}/BuddyGatewayData" ]]; then
    continue
  fi
  if [[ -d "${CANDIDATE}" ]]; then
    DEFAULT_RUN_DIR="${CANDIDATE}"
    break
  fi
done
if [[ -n "${DEFAULT_RUN_DIR}" ]]; then
  OUT_DIR="${BUDDY_APP_OUT:-${DEFAULT_RUN_DIR}}"
else
  OUT_DIR="${BUDDY_APP_OUT:-${ROOT}/../BuddyGateway-Run}"
fi
BUILD_DIR="${BUDDY_BUILD_DIR:-${TMPDIR:-/tmp}/BuddyGateway.build-$UID}"

# 规范化后检查目录重叠与隔离边界。
python3 - "$ROOT" "$OUT_DIR" "$BUILD_DIR" "${BUDDY_GATEWAY_DATA_DIR:-}" <<'PYTHON'
from pathlib import Path
import sys
root, out, build = (Path(p).resolve() for p in sys.argv[1:4])
data = Path(sys.argv[4]).expanduser().resolve() if sys.argv[4].strip() else None
def inside(child, parent):
    return child == parent or parent in child.parents
if inside(out, root) or inside(build, root):
    sys.exit("ERROR: 应用及编译缓存必须位于源码目录之外")
if inside(root, out) or inside(root, build):
    sys.exit("ERROR: 不能把源码目录或其父目录作为产物目录")
if out == build or inside(out, build) or inside(build, out):
    sys.exit("ERROR: 运行目录和编译缓存必须互相独立")
if data is not None and (inside(out, data) or inside(build, data)):
    sys.exit("ERROR: 产物目录、编译缓存不能位于数据目录内")
if out.name.endswith(".app") or ".app/" in f"{out}/":
    sys.exit("ERROR: 产物目录不能是 App 包本身或位于 App 包内部")
PYTHON
mkdir -p "$OUT_DIR" "$BUILD_DIR"
OUT_DIR="$(cd "$OUT_DIR" && pwd -P)"
BUILD_DIR="$(cd "$BUILD_DIR" && pwd -P)"
CORE_BIN="${BUILD_DIR}/buddy-core"
TMP_APP="${BUILD_DIR}/${APP_NAME}.app"
SWIFT_SCRATCH="${BUILD_DIR}/swift-scratch"
APP_BUNDLE="${OUT_DIR}/${APP_NAME}.app"

echo "版本     : ${VERSION}"
echo "源码树   : ${ROOT}"
echo "产物目录 : ${OUT_DIR}"
echo "中间产物 : ${BUILD_DIR}"
echo

echo "==> 1/4 Building Go core (buddy-core)..."
mkdir -p "${BUILD_DIR}/go-cache" "${BUILD_DIR}/go-mod" "${BUILD_DIR}/swiftpm-cache"
cd "${ROOT}/core"
GOCACHE="${BUILD_DIR}/go-cache" GOMODCACHE="${BUILD_DIR}/go-mod" \
  CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 \
  go build -trimpath -ldflags="-s -w" -o "${CORE_BIN}" ./cmd/buddy-core

echo "==> 2/4 Building SwiftUI macOS App..."
cd "${ROOT}/macos"
swift build -c release \
  -Xswiftc -file-prefix-map -Xswiftc "${ROOT}=." \
  --scratch-path "${SWIFT_SCRATCH}" \
  --cache-path "${BUILD_DIR}/swiftpm-cache" >/dev/null
SWIFT_BIN="$(swift build -c release --show-bin-path --scratch-path "${SWIFT_SCRATCH}" --cache-path "${BUILD_DIR}/swiftpm-cache")/${APP_NAME}"
if [[ ! -x "${SWIFT_BIN}" ]]; then
  echo "ERROR: Swift binary not found at ${SWIFT_BIN}" >&2; exit 1
fi

echo "==> 3/4 Packaging ${TMP_APP} (version ${VERSION})..."
rm -rf "${TMP_APP}"
mkdir -p "${TMP_APP}/Contents/MacOS" "${TMP_APP}/Contents/Resources"
cp "${SWIFT_BIN}" "${TMP_APP}/Contents/MacOS/${APP_NAME}"
cp "${CORE_BIN}" "${TMP_APP}/Contents/Resources/buddy-core"
for RES in AppIcon.icns MenuBarNormal.png MenuBarNormal@2x.png MenuBarError.png MenuBarError@2x.png; do
  cp "${ROOT}/macos/Resources/${RES}" "${TMP_APP}/Contents/Resources/${RES}"
done
chmod +x "${TMP_APP}/Contents/MacOS/${APP_NAME}" "${TMP_APP}/Contents/Resources/buddy-core"

# Track exact build inputs using Git's view of the source tree (tracked files +
# untracked files that are not ignored). Ignored caches such as __pycache__,
# .DS_Store and build artifacts never alter the fingerprint, so a clean checkout
# and a working tree with local caches produce the same value.
REV="$(git -C "$ROOT" rev-parse --short HEAD 2>/dev/null || echo local)"
if [[ "$REV" != local ]] && [[ -n "$(git -C "$ROOT" --no-optional-locks status --porcelain)" ]]; then
  REV="${REV}+dirty"
fi
DIGEST="$(python3 "$ROOT/scripts/lib/fingerprint.py" --fingerprint)"
if [[ -z "$DIGEST" ]]; then echo "ERROR: 无法计算源码指纹" >&2; exit 1; fi
BUILD_NUMBER="$(date -u +%Y%m%d%H%M%S)"
BUILD_TIME="$(date '+%Y-%m-%d %H:%M %Z')"
# Drop debug symbols so shipped binaries carry no build-time source paths.
strip -S "${TMP_APP}/Contents/MacOS/${APP_NAME}" 2>/dev/null || true
strip -S "${TMP_APP}/Contents/Resources/buddy-core" 2>/dev/null || true

cat > "${TMP_APP}/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>CFBundleDevelopmentRegion</key>
    <string>zh_CN</string>
    <key>CFBundleExecutable</key>
    <string>BuddyGateway</string>
    <key>CFBundleIconFile</key>
    <string>AppIcon</string>
    <key>CFBundleIdentifier</key>
    <string>com.hdc.buddygateway</string>
    <key>CFBundleInfoDictionaryVersion</key>
    <string>6.0</string>
    <key>CFBundleName</key>
    <string>BuddyGateway</string>
    <key>CFBundleDisplayName</key>
    <string>BuddyGateway</string>
    <key>CFBundlePackageType</key>
    <string>APPL</string>
    <key>CFBundleShortVersionString</key>
    <string>${VERSION}</string>
    <key>CFBundleVersion</key>
    <string>${BUILD_NUMBER}</string>
    <key>LSMinimumSystemVersion</key>
    <string>14.0</string>
    <key>NSHighResolutionCapable</key>
    <true/>
</dict>
</plist>
PLIST

plutil -insert BuildTime -string "${BUILD_TIME}" "${TMP_APP}/Contents/Info.plist"
plutil -insert SourceRevision -string "${REV} · ${DIGEST}" "${TMP_APP}/Contents/Info.plist"
plutil -insert Channel -string "release" "${TMP_APP}/Contents/Info.plist"

# Ad-hoc local signature. Not Developer ID; not notarized.
codesign --force --deep --sign - "${TMP_APP}"
codesign --verify --deep --strict --verbose=2 "${TMP_APP}"
for BIN in "${TMP_APP}/Contents/MacOS/${APP_NAME}" "${TMP_APP}/Contents/Resources/buddy-core"; do
  if ! lipo -archs "$BIN" | grep -qw arm64; then echo "ERROR: $BIN 不是 arm64" >&2; exit 1; fi
done

# Write a small build report next to the temp build (outside the app bundle).
# `commit` is the raw HEAD hash (or "local"); `dirty` records working-tree state.
HEADSHA="$(git -C "$ROOT" rev-parse HEAD 2>/dev/null || echo local)"
DIRTY="false"
if [[ "$REV" == *"+dirty" || "$HEADSHA" == local ]]; then DIRTY="true"; fi
python3 - "$TMP_APP" "$BUILD_DIR/build-report.json" "$VERSION" "$BUILD_NUMBER" "$HEADSHA" "$DIRTY" "$DIGEST" "$BUILD_TIME" <<'PYTHON'
import json, plistlib, sys
from pathlib import Path
app, out, version, build, commit, dirty, digest, when = sys.argv[1:9]
info = plistlib.loads((Path(app)/"Contents/Info.plist").read_bytes())
Path(out).write_text(json.dumps({
    "version": info.get("CFBundleShortVersionString"), "build": info.get("CFBundleVersion"),
    "sourceRevision": info.get("SourceRevision"), "commit": commit,
    "dirty": dirty == "true", "fingerprint": digest,
    "buildTime": when, "minimumSystemVersion": info.get("LSMinimumSystemVersion"),
}, ensure_ascii=False, indent=2) + "\n")
PYTHON

echo "==> 4/4 Installing / reporting..."
if [[ "$BUILD_ONLY" == "1" ]]; then
  echo "==> --build-only：产物位于 ${TMP_APP}（未替换本机 App）"
  echo "APP_PATH=${TMP_APP}"
  echo "BUILD_REPORT=${BUILD_DIR}/build-report.json"
  echo "${TMP_APP}" > "${BUILD_DIR}/last-build.path"
  exit 0
fi

python3 "${ROOT}/scripts/install-app.py" "${TMP_APP}" "${APP_BUNDLE}"
cp "${BUILD_DIR}/build-report.json" "${BUILD_DIR}/last-installed-report.json"
echo "${TMP_APP}" > "${BUILD_DIR}/last-build.path"
# The installer may have restarted the app; keep the temp build for packaging/smoke.
echo
echo "==> Done: ${APP_BUNDLE} (v${VERSION}, build ${BUILD_NUMBER})"
du -sh "${APP_BUNDLE}"
