#!/bin/sh
# Build the pointer and annotation helper. Usage: build.sh OUTPUT [arm64|x86_64]
set -eu
[ "$(uname -s)" = Darwin ] || { echo "The stage helper currently supports macOS only" >&2; exit 2; }
root=$(cd "$(dirname "$0")" && pwd)
output=${1:?output path required}
arch=${2:-$(uname -m)}
mkdir -p "$(dirname "$output")"
swiftc -swift-version 5 -O -target "$arch-apple-macos14" -o "$output" "$root"/macos/*.swift
codesign --force --sign - --timestamp=none --identifier nexus.assist.stage "$output" 2>/dev/null
printf '%s\n' "$output"
