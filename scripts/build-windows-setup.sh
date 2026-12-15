#!/bin/bash
# Builds dist/LinkFusion-Setup-<version>-windows-<arch>.exe for amd64 and
# arm64: one file holding the window app, the command line tool and the
# signed wintun.dll from third_party/wintun. Unsigned (internal use).
set -euo pipefail
cd "$(dirname "$0")/.."
VERSION=$(grep -m1 'var version' cmd/linkfusion-setup/setup_windows.go | sed -E 's/.*"(.*)".*/\1/')
P=cmd/linkfusion-setup/payload
trap 'rm -f "${P:?}"/*.exe "${P:?}"/*.dll' EXIT
mkdir -p dist
for ARCH in amd64 arm64; do
  rm -f "${P:?}"/*.exe "${P:?}"/*.dll
  GOOS=windows GOARCH=$ARCH go build -trimpath -ldflags "-s -w -H windowsgui" -o $P/LinkFusion.exe ./cmd/linkfusion-app
  GOOS=windows GOARCH=$ARCH go build -trimpath -ldflags "-s -w" -o $P/linkfusion-cli.exe ./cmd/linkfusion
  cp third_party/wintun/$ARCH/wintun.dll $P/wintun.dll
  # Every payload file must be there (names that differ only in case collide).
  for f in LinkFusion.exe linkfusion-cli.exe wintun.dll; do [ -s "$P/$f" ] || { echo "missing $f" >&2; exit 1; }; done
  [ "$(ls "$P" | wc -l)" -eq 4 ] || { echo "unexpected files in $P" >&2; exit 1; }
  OUT=dist/LinkFusion-Setup-$VERSION-windows-$ARCH.exe
  GOOS=windows GOARCH=$ARCH go build -trimpath -ldflags "-s -w" -o "$OUT" ./cmd/linkfusion-setup
  echo "Built $OUT"
done
