//go:build !sidecar_page && !ios_extension

// release signatures: the check the macOS and Linux apps run on an update
// before they install it. The rules, the built-in keys and the built-in
// policy are connect/releasesig's, the same as the provider program's, so
// every Go updater demands the same thing.
//
// The ios and macos network extensions' binding (ios_extension) leaves it
// out: only the apps update, and they link the app binding. Leaving it out
// keeps connect/releasesig, and its built-in ML-DSA-87 keys parsed at init
// (about 12 KiB), out of the extension.
package sdk

import (
	"strings"

	"github.com/urnetwork/connect/releasesig"
)

// ReleaseSignatureCheck is what CheckReleaseSignatures found.
type ReleaseSignatureCheck struct {
	// Sha256 is the hash (lower hex) that the signed SHA256SUMS gives for the
	// file. The download must have it. "" only for an unsigned release that
	// this build lets through on GitHub's digest alone.
	Sha256 string
	// State is the state that was applied (0 to 3, design H4).
	State int
	// Ed25519 and MlDsa87 are "good", "missing" or "bad".
	Ed25519 string
	MlDsa87 string
	// Log is what to write to the app's log, one line per check. While
	// ML-DSA-87 is only logged, this is where a missing or bad one shows.
	Log string
}

// CheckReleaseSignatures checks one file of a release against the release's
// signed list of hashes. version is the release's version as its file names
// carry it (2026.12.4-1112000000). Pass nil for a file the release does not
// have. An error means: do not install, and delete the download.
func CheckReleaseSignatures(version string, fileName string, sha256Sums []byte, sig []byte, sigs []byte) (*ReleaseSignatureCheck, error) {
	return checkReleaseSignatures(releasesig.DefaultPolicy, releasesig.ReleaseKeys, version, fileName, sha256Sums, sig, sigs)
}

func checkReleaseSignatures(policy releasesig.Policy, keys releasesig.Keys, version string, fileName string, sha256Sums []byte, sig []byte, sigs []byte) (*ReleaseSignatureCheck, error) {
	verdict, err := releasesig.Check(policy, keys, releasesig.Release{
		Version:    version,
		Sha256Sums: sha256Sums,
		Sig:        sig,
		Sigs:       sigs,
	}, fileName)
	if err != nil {
		return nil, err
	}
	return &ReleaseSignatureCheck{
		Sha256:  verdict.Sha256,
		State:   int(verdict.State),
		Ed25519: verdict.Ed25519.String(),
		MlDsa87: verdict.MlDsa87.String(),
		Log:     strings.Join(verdict.Log, "\n"),
	}, nil
}
