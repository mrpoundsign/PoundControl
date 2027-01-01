#!/usr/bin/env bash
set -euo pipefail

# PoundControl Build Script (WSL / Linux / macOS)
# Builds the native Blood Desktop Studio application (blood/pc-desktop) for Linux,
# Windows, and macOS, plus the slim Go Windows Guided Setup Installer (cmd/installer)
# and the example WASI WebAssembly plugin (examples/wasm-pomodoro).
#
# Usage:
#   ./build.sh               # Run lint, tests, and build native Linux/macOS Blood GUI
#   ./build.sh gui           # Build native Blood GUI -> build/bin/poundcontrol
#   ./build.sh gui-win       # Build/stage Blood Windows GUI -> build/bin/PoundControl-blood.exe & poundcontrol.exe
#   ./build.sh installer     # Pack Blood Windows binary into Go PoundControl-Setup.exe
#   ./build.sh package-linux # Build & package Linux Blood archive into dist/
#   ./build.sh package-mac   # Build & package macOS Blood .app bundle into dist/
#   ./build.sh wasm          # Build example WebAssembly plugin (WASI reactor) -> build/bin/pomodoro.wasm
#   ./build.sh test          # Run Go installer tests (-race) + Blood check & tests
#   ./build.sh screenshots   # Generate isolated headless Blood docshots -> docs/screenshots/
#   ./build.sh screenshots-mobile # Generate isolated Wear OS docshots -> docs/screenshots/
#   ./build.sh lint          # Run Go installer lint + Blood lint
#   ./build.sh clean         # Clean build & dist outputs

TARGET="${1:-all}"
ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BLOOD_DIR="$ROOT_DIR/blood"
BUILD_DIR="$ROOT_DIR/build"
BIN_DIR="$BUILD_DIR/bin"
DIST_DIR="$ROOT_DIR/dist"
mkdir -p "$BUILD_DIR" "$BIN_DIR"

# Ensure blood and Go toolchains are in PATH
for dir in "$HOME/.blood/bin" "$HOME/go/bin" "/usr/local/go/bin"; do
    if [ -d "$dir" ] && [[ ":$PATH:" != *":$dir:"* ]]; then
        export PATH="$dir:$PATH"
    fi
done

GO_PKGS=(./cmd/installer/... ./internal/version/... ./assets/...)

resolve_app_version() {
    if [ -n "${VERSION:-}" ]; then
        echo "${VERSION#v}"
        return 0
    fi
    local VER_FILE="$ROOT_DIR/internal/version/version.go"
    if [ -f "$VER_FILE" ]; then
        local PARSED
        PARSED="$(sed -n 's/.*Version = "\([^"]*\)".*/\1/p' "$VER_FILE" | head -n 1)"
        if [ -n "$PARSED" ]; then
            echo "${PARSED#v}"
            return 0
        fi
    fi
    echo "0.3.0"
}

run_lint() {
    echo "==> Verifying Go installer code modernizations (go fix -diff)..."
    local DIFF
    DIFF="$(go fix -diff "${GO_PKGS[@]}")"
    if [ -n "$DIFF" ]; then
        echo "$DIFF"
        echo "Error: Unfixed code modernization diffs found. Run 'go fix ${GO_PKGS[*]}' to apply them."
        exit 1
    fi
    echo "✓ Go code modernizations verified!"

    echo "==> Running go vet on Go installer packages..."
    go vet "${GO_PKGS[@]}"

    echo "==> Running golangci-lint-v2 on Go installer packages..."
    if command -v golangci-lint-v2 &>/dev/null; then
        golangci-lint-v2 run "${GO_PKGS[@]}"
    else
        echo "Error: golangci-lint-v2 not found in PATH"
        exit 1
    fi
    echo "✓ Go lint passed!"

    echo "==> Running Blood lint..."
    if ! command -v blood &>/dev/null; then
        echo "Error: blood CLI not found in PATH"
        exit 1
    fi
    (cd "$BLOOD_DIR" && blood lint)
    echo "✓ Blood lint passed!"
}

run_tests() {
    echo "==> Running Go installer unit tests..."
    go test -race -count=1 "${GO_PKGS[@]}"
    echo "✓ Go installer tests passed!"

    echo "==> Running Blood check & tests..."
    if ! command -v blood &>/dev/null; then
        echo "Error: blood CLI not found in PATH"
        exit 1
    fi
    (cd "$BLOOD_DIR" && blood check && blood test --timeout 60)
    echo "✓ Blood tests passed!"
}

generate_winres_syso() {
    local OUT_PREFIX="$1"
    local PRODUCT_NAME="$2"
    local DESCRIPTION="$3"
    local ORIG_FILENAME="$4"
    local ICON_PATH="$ROOT_DIR/assets/icon.png"
    if [ ! -f "$ICON_PATH" ]; then
        return 0
    fi
    local VER
    VER="$(resolve_app_version)"
    local FILE_VER="${VER%%-*}"
    go tool go-winres simply \
        --arch amd64 \
        --out "$OUT_PREFIX" \
        --icon "$ICON_PATH" \
        --manifest gui \
        --product-name "$PRODUCT_NAME" \
        --file-description "$DESCRIPTION" \
        --product-version "$VER" \
        --file-version "$FILE_VER" \
        --original-filename "$ORIG_FILENAME"
}

build_gui() {
    echo "==> Building native Blood PoundControl Desktop Studio GUI..."
    (cd "$BLOOD_DIR" && blood pkg fetch && blood build --release pc-desktop -o "$BIN_DIR/poundcontrol")
    chmod +x "$BIN_DIR/poundcontrol"
    echo "✓ Successfully built $BIN_DIR/poundcontrol"
}

build_gui_win() {
    echo "==> Preparing Blood Windows Desktop Studio GUI..."
    if [ -n "${PREBUILT_WIN_BIN:-}" ] && [ -f "$PREBUILT_WIN_BIN" ]; then
        echo "==> Using prebuilt Windows binary: $PREBUILT_WIN_BIN"
        local SRC_ABS DST_ABS
        SRC_ABS="$(readlink -f "$PREBUILT_WIN_BIN" 2>/dev/null || echo "$PREBUILT_WIN_BIN")"
        DST_ABS="$(readlink -f "$BIN_DIR/PoundControl-blood.exe" 2>/dev/null || echo "$BIN_DIR/PoundControl-blood.exe")"
        if [ "$SRC_ABS" != "$DST_ABS" ]; then
            cp -f "$PREBUILT_WIN_BIN" "$BIN_DIR/PoundControl-blood.exe"
        fi
    elif [ "${SKIP_BLOOD_BUILD:-0}" != "1" ] || [ ! -f "$BIN_DIR/PoundControl-blood.exe" ]; then
        bash "$BLOOD_DIR/scripts/build-windows.sh"
    fi
    cp -f "$BIN_DIR/PoundControl-blood.exe" "$BIN_DIR/poundcontrol.exe"
    echo "✓ Ready: $BIN_DIR/PoundControl-blood.exe (and $BIN_DIR/poundcontrol.exe)"
}

clean_installer_payload() {
    local PAYLOAD_DIR="$ROOT_DIR/cmd/installer/payload"
    mkdir -p "$PAYLOAD_DIR"
    find "$PAYLOAD_DIR" -mindepth 1 ! -name 'placeholder.txt' -exec rm -rf {} + 2>/dev/null || true
    touch "$PAYLOAD_DIR/placeholder.txt"
    rm -rf "$BUILD_DIR/installer_payload_stage_win"
    rm -f "$ROOT_DIR/cmd/installer/rsrc_windows_amd64.syso"
}

build_installer_win() {
    build_gui_win
    local SRC_EXE="$BIN_DIR/PoundControl-blood.exe"

    echo "==> Packing compressed Blood payload ($SRC_EXE) for PoundControl-Setup.exe..."
    local PAYLOAD_DIR="$ROOT_DIR/cmd/installer/payload"
    local STAGE_DIR="$BUILD_DIR/installer_payload_stage_win"
    clean_installer_payload
    trap 'clean_installer_payload' RETURN

    mkdir -p "$STAGE_DIR"
    cp -f "$SRC_EXE" "$STAGE_DIR/poundcontrol.exe"
    [ -f "$ROOT_DIR/LICENSE" ] && cp -f "$ROOT_DIR/LICENSE" "$STAGE_DIR/LICENSE"
    [ -f "$ROOT_DIR/README.md" ] && cp -f "$ROOT_DIR/README.md" "$STAGE_DIR/README.md"
    go run github.com/mrpoundsign/appinstaller/cmd/packpayload \
        -src "$STAGE_DIR" \
        -out "$PAYLOAD_DIR/payload.tar.zst"
    rm -rf "$STAGE_DIR"

    local APP_VER
    APP_VER="$(resolve_app_version)"
    local VER_LDFLAG=" -X main.AppVersion=${APP_VER}"

    generate_winres_syso "$ROOT_DIR/cmd/installer/rsrc" "PoundControl Setup" "PoundControl Guided Setup Installer" "PoundControl-Setup.exe"

    echo "==> Cross-compiling PoundControl-Setup.exe (via MinGW, v${APP_VER})..."
    CC=x86_64-w64-mingw32-gcc CGO_ENABLED=1 GOOS=windows GOARCH=amd64 \
        go build -trimpath -ldflags="-H windowsgui -s -w${VER_LDFLAG} -extldflags '-static-libgcc'" -o "$BIN_DIR/PoundControl-Setup.exe" ./cmd/installer
    echo "✓ Successfully built $BIN_DIR/PoundControl-Setup.exe"

    if [ -d "/mnt/c/Users/mrpou/Documents/Projects/Builds" ]; then
        local BRANCH
        BRANCH="$(git -C "$ROOT_DIR" rev-parse --abbrev-ref HEAD 2>/dev/null || echo "main")"
        BRANCH="${BRANCH//\//-}"
        local WIN_STAGE_DIR="/mnt/c/Users/mrpou/Documents/Projects/Builds/PoundControl/$BRANCH"
        mkdir -p "$WIN_STAGE_DIR"
        cp -f "$BIN_DIR/PoundControl-Setup.exe" "$WIN_STAGE_DIR/PoundControl-Setup.exe"
        echo "✓ Staged $WIN_STAGE_DIR/PoundControl-Setup.exe"
    fi

    if command -v x86_64-w64-mingw32-objdump &>/dev/null; then
        echo "==> Verifying PoundControl-Setup.exe DLL Dependencies..."
        x86_64-w64-mingw32-objdump -p "$BIN_DIR/PoundControl-Setup.exe" | grep "DLL Name"
    fi
}

package_linux() {
    build_gui
    local VER TAG STAGE TAR_FILE
    VER="$(resolve_app_version)"
    TAG="v${VER}"
    mkdir -p "$DIST_DIR"
    TAR_FILE="$DIST_DIR/PoundControl-${TAG}-linux-amd64.tar.gz"
    STAGE="$BUILD_DIR/stage/PoundControl-${TAG}-linux-amd64"
    rm -rf "$STAGE" "$TAR_FILE"
    mkdir -p "$STAGE"
    cp -f "$BIN_DIR/poundcontrol" "$STAGE/poundcontrol"
    [ -f "$ROOT_DIR/LICENSE" ] && cp -f "$ROOT_DIR/LICENSE" "$STAGE/LICENSE"
    [ -f "$ROOT_DIR/README.md" ] && cp -f "$ROOT_DIR/README.md" "$STAGE/README.md"
    [ -f "$ROOT_DIR/assets/icon.png" ] && cp -f "$ROOT_DIR/assets/icon.png" "$STAGE/icon.png"
    tar -czf "$TAR_FILE" -C "$STAGE" .
    rm -rf "$STAGE"
    echo "✓ Packaged $TAR_FILE"
}

package_mac() {
    build_gui
    local ARCH PKG_ARCH VER TAG STAGING APP_DIR ZIP_FILE
    ARCH="$(uname -m)"
    PKG_ARCH="arm64"
    if [ "$ARCH" = "x86_64" ]; then
        PKG_ARCH="amd64"
    fi
    VER="$(resolve_app_version)"
    TAG="v${VER}"
    mkdir -p "$DIST_DIR"
    ZIP_FILE="$DIST_DIR/PoundControl-${TAG}-darwin-${PKG_ARCH}.zip"
    STAGING="$BUILD_DIR/stage/PoundControl-${TAG}-darwin-${PKG_ARCH}"
    APP_DIR="$STAGING/PoundControl.app"
    rm -rf "$STAGING" "$ZIP_FILE"
    mkdir -p "$APP_DIR/Contents/MacOS" "$APP_DIR/Contents/Resources"

    cp -f "$BIN_DIR/poundcontrol" "$APP_DIR/Contents/MacOS/PoundControl"
    chmod +x "$APP_DIR/Contents/MacOS/PoundControl"

    if [ -f "$ROOT_DIR/assets/icon.png" ] && command -v sips >/dev/null 2>&1 && command -v iconutil >/dev/null 2>&1; then
        local ICONSET="$BUILD_DIR/PoundControl.iconset"
        rm -rf "$ICONSET"
        mkdir -p "$ICONSET"
        sips -z 16 16     "$ROOT_DIR/assets/icon.png" --out "$ICONSET/icon_16x16.png" >/dev/null 2>&1 || true
        sips -z 32 32     "$ROOT_DIR/assets/icon.png" --out "$ICONSET/icon_16x16@2x.png" >/dev/null 2>&1 || true
        sips -z 32 32     "$ROOT_DIR/assets/icon.png" --out "$ICONSET/icon_32x32.png" >/dev/null 2>&1 || true
        sips -z 64 64     "$ROOT_DIR/assets/icon.png" --out "$ICONSET/icon_32x32@2x.png" >/dev/null 2>&1 || true
        sips -z 128 128   "$ROOT_DIR/assets/icon.png" --out "$ICONSET/icon_128x128.png" >/dev/null 2>&1 || true
        sips -z 256 256   "$ROOT_DIR/assets/icon.png" --out "$ICONSET/icon_128x128@2x.png" >/dev/null 2>&1 || true
        sips -z 256 256   "$ROOT_DIR/assets/icon.png" --out "$ICONSET/icon_256x256.png" >/dev/null 2>&1 || true
        sips -z 512 512   "$ROOT_DIR/assets/icon.png" --out "$ICONSET/icon_256x256@2x.png" >/dev/null 2>&1 || true
        iconutil -c icns "$ICONSET" -o "$APP_DIR/Contents/Resources/icon.icns" >/dev/null 2>&1 || true
        rm -rf "$ICONSET"
    elif [ -f "$ROOT_DIR/assets/icon.png" ]; then
        cp -f "$ROOT_DIR/assets/icon.png" "$APP_DIR/Contents/Resources/icon.png"
    fi

    cat > "$APP_DIR/Contents/Info.plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>CFBundleName</key>
    <string>PoundControl</string>
    <key>CFBundleDisplayName</key>
    <string>PoundControl</string>
    <key>CFBundleIdentifier</key>
    <string>com.github.mrpoundsign.poundcontrol</string>
    <key>CFBundleVersion</key>
    <string>${VER}</string>
    <key>CFBundleShortVersionString</key>
    <string>${VER}</string>
    <key>CFBundlePackageType</key>
    <string>APPL</string>
    <key>CFBundleExecutable</key>
    <string>PoundControl</string>
    <key>CFBundleIconFile</key>
    <string>icon.icns</string>
    <key>NSHighResolutionCapable</key>
    <true/>
    <key>LSMinimumSystemVersion</key>
    <string>14.0</string>
</dict>
</plist>
EOF

    if command -v codesign >/dev/null 2>&1; then
        codesign --force --deep --sign - "$APP_DIR" 2>/dev/null || true
    fi

    (cd "$STAGING" && zip -r "$ZIP_FILE" PoundControl.app)
    rm -rf "$STAGING"
    echo "✓ Packaged $ZIP_FILE"
}

build_wasm() {
    echo "==> Building example WebAssembly plugins (WASI reactor)..."
    GOOS=wasip1 GOARCH=wasm CGO_ENABLED=0 go build -buildmode=c-shared -o "$BIN_DIR/pomodoro.wasm" ./examples/wasm-pomodoro
    echo "✓ Successfully built $BIN_DIR/pomodoro.wasm"
}

run_screenshots() {
    echo "==> Generating isolated Blood documentation screenshots into docs/screenshots/..."
    mkdir -p "$ROOT_DIR/docs/screenshots"
    build_gui
    "$BIN_DIR/poundcontrol" --screenshot "$ROOT_DIR/docs/screenshots"
    local COUNT
    COUNT=$(find "$ROOT_DIR/docs/screenshots" -maxdepth 1 -name '*.png' | wc -l)
    echo "✓ Generated $COUNT documentation screenshot(s) in $ROOT_DIR/docs/screenshots/"
}

run_mobile_screenshots() {
    echo "==> Generating isolated Wear OS screenshots into docs/screenshots/..."
    local SHOTS_DIR="$ROOT_DIR/docs/screenshots"
    mkdir -p "$SHOTS_DIR"
    (cd "$ROOT_DIR/mobile/android" && ./gradlew :wear:testDebugUnitTest -Ddocshots=true "-Ddocshots.outDir=$SHOTS_DIR" --tests '*WearDocShotsTest' --rerun-tasks --no-daemon)
    echo "✓ Generated Wear OS screenshots in $SHOTS_DIR/"
}

clean_artifacts() {
    echo "==> Cleaning build artifacts..."
    rm -rf "$BUILD_DIR" "$DIST_DIR" poundcontrol poundcontrol.exe
    mkdir -p "$BIN_DIR"
    echo "✓ Cleaned."
}

case "$TARGET" in
    all)
        run_lint
        run_tests
        build_gui
        ;;
    gui|linux|mac)
        build_gui
        ;;
    gui-win|win)
        build_gui_win
        ;;
    installer)
        build_installer_win
        ;;
    package-linux)
        package_linux
        ;;
    package-mac)
        package_mac
        ;;
    wasm)
        build_wasm
        ;;
    test)
        run_tests
        ;;
    screenshots)
        run_screenshots
        ;;
    screenshots-mobile)
        run_mobile_screenshots
        ;;
    lint)
        run_lint
        ;;
    clean)
        clean_artifacts
        ;;
    *)
        echo "Unknown target: $TARGET. Available: all, gui, gui-win, installer, package-linux, package-mac, wasm, test, screenshots, screenshots-mobile, lint, clean"
        exit 1
        ;;
esac
