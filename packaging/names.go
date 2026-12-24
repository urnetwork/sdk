// SPDX-License-Identifier: MPL-2.0
package main

// The names the package registries know the SDK by.
//
// PyPI's `urnetwork-sdk` is another publisher's project.
const (
	// PyPI, RubyGems, crates.io, npm, Maven's io.ur group, Conan and vcpkg
	packageName        = "urnetwork"
	androidPackageName = packageName + "-android"
	nugetPackageName   = "URnetwork"
	// npm's first name for the SDK. Projects depend on it, so each release has
	// the same files under both names.
	npmScopedName = "@urnetwork/sdk"
	npmLegacyName = "@urnetwork/sdk-js"
)
