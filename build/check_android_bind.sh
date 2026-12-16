#!/usr/bin/env bash
# AN-6's Android bind check, which make check_android_bind runs with the release
# bind arguments (build_android's flags and tags) in an offline environment.
# Binds android/arm64 alone into a directory under ../temp, which git ignores
# and which this removes on exit, extracts the generated Java from the sources
# JAR, and runs mobileexports' strict check on it: no unexpected omission, and
# no generated setter of a field marked //gomobile:noexport except the accessors
# an owner decision keeps (check_android_bind_exceptions.txt), which the check
# reports on every run.
set -euo pipefail
# the relative paths below are the build module's, wherever make started
cd "$(dirname "${BASH_SOURCE[0]}")"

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
go run ./cmd/mobileexports -check-noexport .. \
	-noexport-exceptions check_android_bind_exceptions.txt \
	"$output_dir/sources"
