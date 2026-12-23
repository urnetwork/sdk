//go:build !ios_extension

package sdk

import (
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/urnetwork/connect/v2026/releasesig"
)

// The cases themselves are connect/releasesig's (its shared vectors); this
// checks what the apps get back.
func TestCheckReleaseSignatures(t *testing.T) {
	edPublic, edPrivate, _ := ed25519.GenerateKey(rand.Reader)
	mlKey, err := mldsa.GenerateKey(mldsa.MLDSA87())
	if err != nil {
		t.Fatal(err)
	}
	keys := releasesig.Keys{Ed25519: []ed25519.PublicKey{edPublic}, MlDsa87: []*mldsa.PublicKey{mlKey.PublicKey()}}

	const version = "2026.12.4-1112000000"
	const fileName = "URnetwork-2026.12.4-1112000000-macos.zip"
	sum := sha256.Sum256([]byte("the app"))
	sums := []byte(hex.EncodeToString(sum[:]) + "  " + fileName + "\n")
	edSig := ed25519.Sign(edPrivate, sums)
	sig := []byte(base64.StdEncoding.EncodeToString(edSig) + "\n")
	mlSig, err := mlKey.Sign(nil, sums, &mldsa.Options{Context: releasesig.ReleaseContext})
	if err != nil {
		t.Fatal(err)
	}
	edLine := releasesig.SigLine{Name: releasesig.Ed25519Name, KeyId: releasesig.KeyId(releasesig.Ed25519Name, edPublic), Signature: edSig}
	mlLine := releasesig.SigLine{Name: releasesig.MlDsa87Name, KeyId: releasesig.KeyId(releasesig.MlDsa87Name, mlKey.PublicKey().Bytes()), Signature: mlSig}
	both := releasesig.RenderSigs([]releasesig.SigLine{edLine, mlLine})
	stripped := releasesig.RenderSigs([]releasesig.SigLine{edLine})

	check, err := checkReleaseSignatures(releasesig.Policy{State: releasesig.State2}, keys, version, fileName, sums, sig, both)
	if err != nil || check.Sha256 != hex.EncodeToString(sum[:]) || check.Ed25519 != "good" || check.MlDsa87 != "good" || check.State != 2 {
		t.Fatalf("both: %+v %v", check, err)
	}

	// now: stripped installs, and the log says so
	check, err = checkReleaseSignatures(releasesig.DefaultPolicy, keys, version, fileName, sums, sig, stripped)
	if err != nil || check.MlDsa87 != "missing" || !strings.Contains(check.Log, "ml-dsa-87 missing") {
		t.Fatalf("stripped, now: %+v %v", check, err)
	}
	// later: refused
	if _, err := checkReleaseSignatures(releasesig.Policy{State: releasesig.State2}, keys, version, fileName, sums, sig, stripped); err == nil {
		t.Fatal("stripped in state 2 was accepted")
	}
	// another release's list: no line for this file
	if _, err := checkReleaseSignatures(releasesig.Policy{State: releasesig.State2}, keys, version, "URnetwork-2026.12.4-1112000000-x64.msi", sums, sig, both); err == nil {
		t.Fatal("a file the list does not name was accepted")
	}
	// an unsigned release is let through on the digest, now
	check, err = checkReleaseSignatures(releasesig.DefaultPolicy, keys, version, fileName, sums, nil, nil)
	if err != nil || check.Sha256 != "" {
		t.Fatalf("unsigned, now: %+v %v", check, err)
	}
}

func TestCheckReleaseSignaturesUsesBuiltInPolicy(t *testing.T) {
	// the built-in Ed25519 key cannot be signed with here: an unsigned
	// release passes on its digest alone, as it does today
	check, err := CheckReleaseSignatures("2026.12.4-1112000000", "URnetwork-2026.12.4-1112000000-macos.zip", []byte("x  URnetwork-2026.12.4-1112000000-macos.zip\n"), nil, nil)
	if err != nil || check.Sha256 != "" || check.State != int(releasesig.DefaultPolicy.State) {
		t.Fatalf("%+v %v", check, err)
	}
}
