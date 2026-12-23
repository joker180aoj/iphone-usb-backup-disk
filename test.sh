#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
if [[ "${TEST_MAC_MOUNT:-0}" == 1 && -e /Volumes/iPhoneX-Backup ]]; then
    echo '已有同名卷，请先安全弹出再运行集成测试。' >&2
    exit 1
fi
plutil -lint Info.plist
go mod verify
go vet ./...
go test -v -race -cover -count=1 -timeout=3m .
swiftc -parse-as-library -swift-version 6 -strict-concurrency=complete -warnings-as-errors \
    -target arm64-apple-macos14.0 PhoneDisk.swift PhoneDiskTests.swift -o "$tmp/PhoneDiskTests"
"$tmp/PhoneDiskTests"
