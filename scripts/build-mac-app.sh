#!/bin/bash
# Builds dist/LinkFusion.app (menu bar app) and dist/linkfusion (command line)
# for the Mac this runs on. Needs Go and the Xcode command line tools.
set -euo pipefail
cd "$(dirname "$0")/.."
VERSION=$(grep -m1 'var version' cmd/linkfusion-app/main.go | sed -E 's/.*"(.*)".*/\1/')
export CGO_ENABLED=1 CGO_CFLAGS=-mmacosx-version-min=13.0 CGO_LDFLAGS=-mmacosx-version-min=13.0
APP=dist/LinkFusion.app
rm -rf "$APP"
mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources" "$APP/Contents/Helpers"
# Universal binaries: Apple Silicon and Intel.
TMP=$(mktemp -d)
for ARCH in arm64 amd64; do
  CLANG_ARCH=$ARCH; [ $ARCH = amd64 ] && CLANG_ARCH=x86_64
  GOARCH=$ARCH CC="clang -arch $CLANG_ARCH" go build -trimpath -ldflags "-s -w" -o "$TMP/app-$ARCH" ./cmd/linkfusion-app 2> >(grep -v '^ld: warning' >&2)
  GOARCH=$ARCH CC="clang -arch $CLANG_ARCH" go build -trimpath -ldflags "-s -w" -o "$TMP/cli-$ARCH" ./cmd/linkfusion 2> >(grep -v '^ld: warning' >&2)
done
lipo -create -output "$APP/Contents/MacOS/LinkFusion" "$TMP/app-arm64" "$TMP/app-amd64"
lipo -create -output dist/linkfusion "$TMP/cli-arm64" "$TMP/cli-amd64"
rm -rf "$TMP"
# The command line tool travels inside the app (Helpers/, since MacOS/LinkFusion
# and MacOS/linkfusion would be the same file on a case-insensitive disk).
cp dist/linkfusion "$APP/Contents/Helpers/linkfusion"
ICONSET=$(mktemp -d)/LinkFusion.iconset
"$APP/Contents/MacOS/LinkFusion" -export-icons "$ICONSET"
iconutil -c icns "$ICONSET" -o "$APP/Contents/Resources/LinkFusion.icns"
cat > "$APP/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleName</key><string>LinkFusion</string>
	<key>CFBundleDisplayName</key><string>LinkFusion</string>
	<key>CFBundleIdentifier</key><string>com.linkfusion.app</string>
	<key>CFBundleExecutable</key><string>LinkFusion</string>
	<key>CFBundleIconFile</key><string>LinkFusion</string>
	<key>CFBundlePackageType</key><string>APPL</string>
	<key>CFBundleShortVersionString</key><string>${VERSION%%-*}</string>
	<key>CFBundleVersion</key><string>${VERSION}</string>
	<key>LSMinimumSystemVersion</key><string>13.0</string>
	<key>LSUIElement</key><true/>
	<key>NSHighResolutionCapable</key><true/>
</dict>
</plist>
PLIST
codesign --force --deep --sign - "$APP"   # ad-hoc signature for internal use
echo "Built $APP and dist/linkfusion ($VERSION)"
