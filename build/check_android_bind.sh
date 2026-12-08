#!/usr/bin/env bash
# Runs the Android arm64 contract check with the release bind arguments from Make.
set -euo pipefail

# Keep the temporary artifact outside the release output cleaned by build/Makefile.
mkdir -p ../temp
output_dir="$(mktemp -d ../temp/android-bind-check.XXXXXX)"
trap 'rm -rf "$output_dir"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

gomobile bind -target android/arm64 -o "$output_dir/URnetworkSdk.aar" "$@"
test -s "$output_dir/URnetworkSdk.aar"
test -s "$output_dir/URnetworkSdk-sources.jar"
mkdir "$output_dir/sources"
(cd "$output_dir/sources" && jar xf ../URnetworkSdk-sources.jar)
go run ./cmd/mobileexports -check-noexport .. "$output_dir/sources"
