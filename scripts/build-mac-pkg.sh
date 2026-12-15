#!/bin/bash
# Builds dist/LinkFusion-<version>.pkg: installs LinkFusion.app into
# /Applications, starts the background service and adds the `linkfusion`
# command. Remove it all with: sudo linkfusion uninstall
set -euo pipefail
cd "$(dirname "$0")/.."
bash scripts/build-mac-app.sh
VERSION=$(grep -m1 'var version' cmd/linkfusion-app/main.go | sed -E 's/.*"(.*)".*/\1/')
WORK=dist/.build-pkg
rm -rf "$WORK"
trap 'rm -rf "$WORK"' EXIT
mkdir -p "$WORK/root/Applications"
# No extended attributes: they would become ._ files inside the package.
export COPYFILE_DISABLE=1
ditto --norsrc --noextattr --noqtn dist/LinkFusion.app "$WORK/root/Applications/LinkFusion.app"
# Always install into /Applications, even if another copy exists elsewhere.
pkgbuild --analyze --root "$WORK/root" "$WORK/component.plist" >/dev/null
plutil -replace 0.BundleIsRelocatable -bool NO "$WORK/component.plist"
plutil -replace 0.BundleOverwriteAction -string upgrade "$WORK/component.plist"
pkgbuild --root "$WORK/root" --component-plist "$WORK/component.plist" \
  --scripts packaging/macos/scripts --identifier com.linkfusion.pkg \
  --version "${VERSION%%-*}" --install-location / "$WORK/LinkFusion-component.pkg" >/dev/null \
  2> >(grep -v "^write: Permission denied" >&2)  # pkgbuild cannot strip macOS provenance attributes; harmless
cat > "$WORK/distribution.xml" <<XML
<?xml version="1.0" encoding="utf-8"?>
<installer-gui-script minSpecVersion="2">
  <title>LinkFusion</title>
  <options customize="never" require-scripts="true" hostArchitectures="arm64,x86_64"/>
  <volume-check><allowed-os-versions><os-version min="13.0"/></allowed-os-versions></volume-check>
  <domains enable_localSystem="true" enable_anywhere="false" enable_currentUserHome="false"/>
  <choices-outline><line choice="default"><line choice="com.linkfusion.pkg"/></line></choices-outline>
  <choice id="default"/>
  <choice id="com.linkfusion.pkg" visible="false"><pkg-ref id="com.linkfusion.pkg"/></choice>
  <pkg-ref id="com.linkfusion.pkg" version="${VERSION%%-*}" onConclusion="none">LinkFusion-component.pkg</pkg-ref>
</installer-gui-script>
XML
OUT="dist/LinkFusion-${VERSION}.pkg"
productbuild --distribution "$WORK/distribution.xml" --package-path "$WORK" "$OUT" >/dev/null
echo "Built $OUT"
