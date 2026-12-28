// SPDX-License-Identifier: MPL-2.0
package main

import (
	"path/filepath"
	"strings"
)

// A folder of stable bundles, for a nightly whose release has none and takes no
// more files. factury/release publishes from it as it does from the nightly's
// assets. sdk-packages.json says which nightly the packages belong to, the
// commit whose publisher uploads them, and each bundle's sum.
const packageFolderIndex = "sdk-packages.json"

type packageFolder struct {
	Nightly        string            `json:"nightly"`
	StableVersion  string            `json:"stable_version"`
	SourceRevision string            `json:"source_revision"`
	Bundles        map[string]bundle `json:"bundles"`
}
type bundle struct {
	Name      string            `json:"name"`
	SHA256    string            `json:"sha256"`
	Libraries map[string]string `json:"libraries,omitempty"`
}

// Copies the staged bundles that built, and the `urnetwork` npm package when it
// is checked, to the folder.
func releaseFolder(folder string) {
	require(filepath.IsAbs(folder), "SDK_STABLE_FOLDER must be an absolute path")
	nightly := packageVersion()
	require(strings.TrimSpace(string(output(root, nil, "git", "status", "--porcelain", "--untracked-files=no"))) == "", "the package sources have changes that no commit holds")
	var index stableIndex
	jsonRead(path("packaging/release/assets", stableIndexName(nightly)), &index)
	require(index.Nightly == nightly, "stale stable SDK index")
	mkdir(folder)
	result := packageFolder{
		Nightly: releaseTag(), StableVersion: index.StableVersion,
		SourceRevision: strings.TrimSpace(string(output(root, nil, "git", "rev-parse", "HEAD"))),
		Bundles:        map[string]bundle{},
	}
	for language, status := range index.Languages {
		if status != "ok" {
			continue
		}
		name := stableBundleName(language, nightly)
		copyFile(path("packaging/release/assets", name), filepath.Join(folder, name))
		result.Bundles[language] = folderBundle(folder, name)
	}
	if exists(filepath.Join(npmNameOut(), "checked.json")) {
		verifiedFiles(npmNameOut(), nightly, true)
		name := stableBundleName("npm", nightly)
		must(tarGzDir(npmNameOut(), filepath.Join(folder, name), "manifest.json", "checked.json", "artifacts"))
		result.Bundles["npm"] = folderBundle(folder, name)
	}
	require(len(result.Bundles) > 0, "no stable SDK bundle was built")
	jsonWrite(filepath.Join(folder, packageFolderIndex), result)
}

// The sum of a bundle and of the native libraries its packages carry.
func folderBundle(folder, name string) bundle {
	p := filepath.Join(folder, name)
	result := bundle{Name: name, SHA256: hash(p)}
	staging, cleanup := temporary("urnetwork-sdk-folder-")
	defer cleanup()
	manifest := filepath.Join(staging, "manifest.json")
	write(manifest, tarFiles(p)["manifest.json"])
	var inv inventory
	jsonRead(manifest, &inv)
	if inv.Native != nil {
		result.Libraries = map[string]string{}
		for _, entry := range inv.Native.Libraries {
			result.Libraries[entry.Platform] = entry.SHA256
		}
	}
	return result
}
