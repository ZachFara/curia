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
codesign --force -s - "$app"
echo "built $app"

if [[ ${INSTALL:-1} == 1 ]]; then
	mkdir -p "$HOME/Applications"
	rm -rf "$HOME/Applications/Curia.app"
	cp -R "$app" "$HOME/Applications/Curia.app"
	echo "installed $HOME/Applications/Curia.app"
fi
