#!/bin/bash
# Builds dist/LinkFusion-Windows-Acceptance-<version>.zip: both Windows Setup
# programs plus the one-click acceptance test (packaging/windows/acceptance).
set -euo pipefail
cd "$(dirname "$0")/.."
bash scripts/build-windows-setup.sh
VERSION=$(grep -m1 'var version' cmd/linkfusion-setup/setup_windows.go | sed -E 's/.*"(.*)".*/\1/')
NAME=LinkFusion-Windows-Acceptance-$VERSION
WORK=dist/.build-acceptance
rm -rf "${WORK:?}"
trap 'rm -rf "${WORK:?}"' EXIT
mkdir -p "$WORK/$NAME"
cp packaging/windows/acceptance/* "$WORK/$NAME/"
cp dist/LinkFusion-Setup-$VERSION-windows-amd64.exe dist/LinkFusion-Setup-$VERSION-windows-arm64.exe "$WORK/$NAME/"
rm -f "dist/$NAME.zip"
(cd "$WORK" && COPYFILE_DISABLE=1 zip -qrX "../$NAME.zip" "$NAME")
echo "Built dist/$NAME.zip"
