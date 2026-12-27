#!/bin/bash
set -euo pipefail

# =============================================================================
# BuddyGateway 一键构建
#
# 设计原则：源码与产物严格分离。
#   - 最终 .app 写入 OUT_DIR（优先使用已有的 APP 运行目录）
#   - 所有中间产物（Go/Swift 缓存、临时 .app）写入 BUILD_DIR
#   - 产物绝不允许混进源码目录（core/、macos/、scripts/），脚本会强制校验
#
# 关于 .app 的输出位置
#   App 启动时会自动把【自己同级目录】下的 BuddyGatewayData/ 当作数据目录。
#   所以 .app 必须和 BuddyGatewayData/ 放在一起 —— 放在运行目录，而不是源码树里。
#
# 用法：
#   scripts/build-app.sh                          # 输出到默认运行目录
#   BUDDY_APP_OUT=/some/dir   scripts/build-app.sh  # 指定 .app 输出目录
#   BUDDY_BUILD_DIR=/some/dir scripts/build-app.sh  # 指定中间产物目录
# =============================================================================

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
APP_NAME="BuddyGateway"

# 优先定位与源码分离的 APP 运行目录，兼容之前的 opencode 目录。
# 仅在检测到本应用或数据目录时选择 APP，避免写入无关的同名目录。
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
# 编译缓存与打包目录独立于源码和账号数据。
BUILD_DIR="${BUDDY_BUILD_DIR:-${TMPDIR:-/tmp}/BuddyGateway.build-$UID}"
# Resolve symlinks and .. before writing any build products.
python3 - "$ROOT" "$OUT_DIR" "$BUILD_DIR" <<'PYTHON'
from pathlib import Path
import sys
root, out, build = (Path(p).resolve() for p in sys.argv[1:])
if any(d == root or root in d.parents for d in (out, build)):
    sys.exit("ERROR: 应用及编译缓存必须位于源码目录之外")
if out == build or out in build.parents or build in out.parents:
    sys.exit("ERROR: 运行目录和编译缓存必须互相独立")
PYTHON
mkdir -p "$OUT_DIR" "$BUILD_DIR"
OUT_DIR="$(cd "$OUT_DIR" && pwd -P)"
BUILD_DIR="$(cd "$BUILD_DIR" && pwd -P)"
CORE_BIN="${BUILD_DIR}/buddy-core"
TMP_APP="${BUILD_DIR}/${APP_NAME}.app"
SWIFT_SCRATCH="${BUILD_DIR}/swift-scratch"
APP_BUNDLE="${OUT_DIR}/${APP_NAME}.app"

echo "源码树   : ${ROOT}"
echo "产物目录 : ${OUT_DIR}"
echo "中间产物 : ${BUILD_DIR}"
echo

echo "==> 1/3 Building Go core (buddy-core)..."
mkdir -p "${BUILD_DIR}/go-cache" "${BUILD_DIR}/go-mod" "${BUILD_DIR}/swiftpm-cache"
cd "${ROOT}/core"
GOCACHE="${BUILD_DIR}/go-cache" GOMODCACHE="${BUILD_DIR}/go-mod" \
  CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 \
  go build -trimpath -ldflags="-s -w" -o "${CORE_BIN}" ./cmd/buddy-core

echo "==> 2/3 Building SwiftUI macOS App..."
cd "${ROOT}/macos"
swift build -c release \
  -Xswiftc -file-prefix-map -Xswiftc "${ROOT}=." \
  --scratch-path "${SWIFT_SCRATCH}" \
  --cache-path "${BUILD_DIR}/swiftpm-cache"

SWIFT_BIN="$(swift build -c release --show-bin-path --scratch-path "${SWIFT_SCRATCH}" --cache-path "${BUILD_DIR}/swiftpm-cache")/${APP_NAME}"
if [[ ! -x "${SWIFT_BIN}" ]]; then
  echo "ERROR: Swift binary not found at ${SWIFT_BIN}" >&2
  exit 1
fi

echo "==> 3/3 Packaging ${APP_BUNDLE}..."
rm -rf "${TMP_APP}"
mkdir -p "${TMP_APP}/Contents/MacOS" "${TMP_APP}/Contents/Resources"

cp "${SWIFT_BIN}" "${TMP_APP}/Contents/MacOS/${APP_NAME}"
cp "${CORE_BIN}" "${TMP_APP}/Contents/Resources/buddy-core"
cp "${ROOT}/macos/Resources/AppIcon.icns" "${TMP_APP}/Contents/Resources/AppIcon.icns"
cp "${ROOT}/macos/Resources/MenuBarNormal.png" "${TMP_APP}/Contents/Resources/MenuBarNormal.png"
cp "${ROOT}/macos/Resources/MenuBarNormal@2x.png" "${TMP_APP}/Contents/Resources/MenuBarNormal@2x.png"
cp "${ROOT}/macos/Resources/MenuBarError.png" "${TMP_APP}/Contents/Resources/MenuBarError.png"
cp "${ROOT}/macos/Resources/MenuBarError@2x.png" "${TMP_APP}/Contents/Resources/MenuBarError@2x.png"
chmod +x "${TMP_APP}/Contents/MacOS/${APP_NAME}" "${TMP_APP}/Contents/Resources/buddy-core"

# Drop debug symbols so the shipped bundle carries no build-time source paths.
strip -S "${TMP_APP}/Contents/MacOS/${APP_NAME}" 2>/dev/null || true
strip -S "${TMP_APP}/Contents/Resources/buddy-core" 2>/dev/null || true

cat > "${TMP_APP}/Contents/Info.plist" <<'PLIST'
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
    <string>1.2.0</string>
    <key>CFBundleVersion</key>
    <string>1</string>
    <key>LSMinimumSystemVersion</key>
    <string>14.0</string>
    <key>NSHighResolutionCapable</key>
    <true/>
</dict>
</plist>
PLIST

# Identify the exact inputs even for a local build with uncommitted edits.
REV="$(git -C "$ROOT" rev-parse --short HEAD 2>/dev/null || echo local)"
if [[ "$REV" != local && -n "$(git -C "$ROOT" --no-optional-locks status --porcelain -- core macos scripts)" ]]; then
  REV="$REV+local"
fi
DIGEST="$(cd "$ROOT" && find core macos/Sources macos/Resources scripts macos/Package.swift -type f ! -name '.DS_Store' -print | LC_ALL=C sort | while IFS= read -r f; do shasum -a 256 "$f"; done | shasum -a 256 | cut -c1-10)"
plutil -replace CFBundleVersion -string "$(date -u +%Y%m%d%H%M%S)" "$TMP_APP/Contents/Info.plist"
plutil -insert BuildTime -string "$(date '+%Y-%m-%d %H:%M %Z')" "$TMP_APP/Contents/Info.plist"
plutil -insert SourceRevision -string "$REV · $DIGEST" "$TMP_APP/Contents/Info.plist"

# Ad-hoc sign so macOS Gatekeeper / local launch runs smoothly.
codesign --force --deep --sign - "${TMP_APP}"
codesign --verify --deep --strict "${TMP_APP}"

# Temporary rollback copy is released only after installation checks.
python3 "$ROOT/scripts/install-app.py" "$TMP_APP" "$APP_BUNDLE"
rm -rf "$TMP_APP"

echo
echo "==> Done: ${APP_BUNDLE}"
du -sh "${APP_BUNDLE}"
