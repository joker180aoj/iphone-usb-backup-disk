#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")"
APP="${1:-$PWD/iPhone USB 备份盘.app}"
TMPBUILD="$(mktemp -d)"
trap 'rm -rf "$TMPBUILD"' EXIT
CONT="$APP/Contents"
mkdir -p "$CONT/MacOS" "$CONT/Resources"
cp Info.plist "$CONT/Info.plist"
export MACOSX_DEPLOYMENT_TARGET=14.0
go build -trimpath -ldflags='-s -w' -o "$CONT/MacOS/PhoneStorage" .
swiftc -O -swift-version 6 -strict-concurrency=complete -parse-as-library -target arm64-apple-macos14.0 PhoneDisk.swift PhoneDiskApp.swift -o "$CONT/MacOS/PhoneDisk"
swift Icon.swift "$TMPBUILD/PhoneDisk.iconset"
iconutil -c icns "$TMPBUILD/PhoneDisk.iconset" -o "$CONT/Resources/PhoneDisk.icns"
{
  echo "Go $(go env GOVERSION)"
  if [ -f "$(go env GOROOT)/LICENSE" ];then cat "$(go env GOROOT)/LICENSE";else cat "$(go env GOROOT)/../LICENSE";fi
  go list -deps -f '{{if .Module}}{{.Module.Path}} {{.Module.Version}} {{.Module.Dir}}{{end}}' . | sort -u | while read -r name ver dir;do
    if [ -z "$dir" ]; then continue;fi
    printf '\n\n%s  %s\n' "$name" "$ver"
    for file in "$dir"/LICENSE* "$dir"/NOTICE* "$dir"/COPYING*;do
       if [ -f "$file" ];then cat "$file";fi
    done
  done
} >"$CONT/Resources/ThirdPartyNotices.txt"
codesign -f -s - "$CONT/MacOS/PhoneStorage"
codesign -f -s - "$APP"
codesign --verify --deep --strict --verbose=2 "$APP"
