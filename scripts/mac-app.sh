#!/usr/bin/env bash
# Builds Curia.app from macos/ (docs/decisions/0047): one Swift file, ad-hoc signed,
# installed to ~/Applications. Usage: scripts/mac-app.sh [out-dir] (default .bin/).
# INSTALL=0 stops after the build (the tests use it, so a real install is never touched).
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
out=${1:-.bin}
app="$out/Curia.app"

rm -rf "$app"
mkdir -p "$app/Contents/MacOS"
swiftc -O -o "$app/Contents/MacOS/Curia" macos/Curia.swift
cp macos/Info.plist "$app/Contents/Info.plist"
# Icon: render the SVG with Quick Look (no new dependency), scale with sips, pack with iconutil.
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
qlmanage -t -s 1024 -o "$tmp" macos/icon.svg >/dev/null 2>&1
mkdir "$tmp/Curia.iconset"
for s in 16 32 128 256 512; do
	sips -z $s $s "$tmp/icon.svg.png" --out "$tmp/Curia.iconset/icon_${s}x${s}.png" >/dev/null
	sips -z $((s * 2)) $((s * 2)) "$tmp/icon.svg.png" --out "$tmp/Curia.iconset/icon_${s}x${s}@2x.png" >/dev/null
done
mkdir -p "$app/Contents/Resources"
iconutil -c icns "$tmp/Curia.iconset" -o "$app/Contents/Resources/Curia.icns"
codesign --force -s - "$app"
echo "built $app"

if [[ ${INSTALL:-1} == 1 ]]; then
	mkdir -p "$HOME/Applications"
	rm -rf "$HOME/Applications/Curia.app"
	cp -R "$app" "$HOME/Applications/Curia.app"
	echo "installed $HOME/Applications/Curia.app"
fi
