package sdk

import (
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect/releasesig"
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

	// now (state 1, a release before RequireBothFrom): stripped installs, and
	// the log says so
	check, err = checkReleaseSignatures(releasesig.DefaultPolicy, keys, version, fileName, sums, sig, stripped)
	if err != nil || check.MlDsa87 != "missing" || check.State != 1 || !strings.Contains(check.Log, "ml-dsa-87 missing") {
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
	// an unsigned release was let through on the digest in state 0; it is
	// refused now
	if check, err := checkReleaseSignatures(releasesig.DefaultPolicy, keys, version, fileName, sums, nil, nil); err == nil {
		t.Fatalf("unsigned, now: %+v", check)
	}
}

// What the apps call (SdkCheckReleaseSignatures on macOS, the cgo export on
// Linux) applies the built-in policy, which demands Ed25519 since release
// A+1: a release without a signature is refused, not let through on its
// digest. The built-in keys cannot sign here, so only unsigned releases.
func TestCheckReleaseSignaturesUsesBuiltInPolicy(t *testing.T) {
	const version = "2026.12.24-1121000000"
	const fileName = "URnetwork-2026.12.24-1121000000-macos.zip"
	for name, sums := range map[string][]byte{
		"SHA256SUMS without a signature": []byte(strings.Repeat("ab", 32) + "  " + fileName + "\n"),
		"no files at all":                nil,
	} {
		if check, err := CheckReleaseSignatures(version, fileName, sums, nil, nil); err == nil {
			t.Errorf("%s: let through (%+v)", name, check)
		} else if !strings.Contains(err.Error(), "Ed25519 signature of SHA256SUMS is missing") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// From the built-in RequireBothFrom on (release A's date plus 28 days), the
// apps demand both signatures: a release of that date or later without
// ML-DSA-87 is refused, and one from before it, after release A, installs
// with the missing signature in the log. connect/releasesig holds the exact
// day.
func TestCheckReleaseSignaturesDemandsBothFromTheBuiltInDate(t *testing.T) {
	edPublic, edPrivate, _ := ed25519.GenerateKey(rand.Reader)
	mlKey, err := mldsa.GenerateKey(mldsa.MLDSA87())
	if err != nil {
		t.Fatal(err)
	}
	keys := releasesig.Keys{Ed25519: []ed25519.PublicKey{edPublic}, MlDsa87: []*mldsa.PublicKey{mlKey.PublicKey()}}
	releaseA := releaseADay(t)
	bothFrom := releaseVersionDay(t, releasesig.DefaultPolicy.RequireBothFrom)
	if want := releaseA.AddDate(0, 0, 28); !bothFrom.Equal(want) {
		t.Fatalf("the built-in RequireBothFrom %s is not release A %s plus 28 days", releasesig.DefaultPolicy.RequireBothFrom, releasesig.ReleaseA)
	}
	from := releasesig.DefaultPolicy.RequireBothFrom + "-1130100000"
	for _, c := range []struct {
		version string
		ml      bool
		// the state applied; 0 means refused
		wantState int
	}{
		{version: dayVersion(releaseA.AddDate(0, 0, 1)) + "-1121000000", ml: false, wantState: 1},
		{version: dayVersion(bothFrom.AddDate(0, 0, -1)) + "-1130000000", ml: false, wantState: 1},
		{version: from, ml: false, wantState: 0},
		{version: from, ml: true, wantState: 2},
	} {
		fileName := "URnetwork-" + c.version + "-macos.zip"
		sum := sha256.Sum256([]byte("the app"))
		sums := []byte(hex.EncodeToString(sum[:]) + "  " + fileName + "\n")
		edSig := ed25519.Sign(edPrivate, sums)
		lines := []releasesig.SigLine{{Name: releasesig.Ed25519Name, KeyId: releasesig.KeyId(releasesig.Ed25519Name, edPublic), Signature: edSig}}
		if c.ml {
			mlSig, err := mlKey.Sign(nil, sums, &mldsa.Options{Context: releasesig.ReleaseContext})
			if err != nil {
				t.Fatal(err)
			}
			lines = append(lines, releasesig.SigLine{Name: releasesig.MlDsa87Name, KeyId: releasesig.KeyId(releasesig.MlDsa87Name, mlKey.PublicKey().Bytes()), Signature: mlSig})
		}
		sig := []byte(base64.StdEncoding.EncodeToString(edSig) + "\n")
		check, err := checkReleaseSignatures(releasesig.DefaultPolicy, keys, c.version, fileName, sums, sig, releasesig.RenderSigs(lines))
		if c.wantState == 0 {
			if err == nil || !strings.Contains(err.Error(), "both signatures are demanded") {
				t.Errorf("%s without ml-dsa-87: %+v %v", c.version, check, err)
			}
			continue
		}
		if err != nil || check.State != c.wantState || check.Sha256 != hex.EncodeToString(sum[:]) {
			t.Errorf("%s, ml-dsa-87 %v: %+v %v, want state %d", c.version, c.ml, check, err, c.wantState)
		}
		if !c.ml && !strings.Contains(check.Log, "ml-dsa-87 missing (state 1)") {
			t.Errorf("%s: the log does not say ml-dsa-87 is missing: %q", c.version, check.Log)
		}
	}
}

// releaseADay is the day of connect/releasesig's ReleaseA, or the test stops:
// release A+1 merges only once release A has landed and its day is filled in.
func releaseADay(t *testing.T) time.Time {
	t.Helper()
	if releasesig.ReleaseA == "" {
		t.Fatal("connect/releasesig ReleaseA is empty: fill in the day release A landed before release A+1 merges")
	}
	return releaseVersionDay(t, releasesig.ReleaseA)
}

// releaseVersionDay is the day a release version (yyyy.m.d) names.
func releaseVersionDay(t *testing.T, version string) time.Time {
	t.Helper()
	var year, month, day int
	if n, err := fmt.Sscanf(version, "%d.%d.%d", &year, &month, &day); n != 3 || err != nil {
		t.Fatalf("%q is not a release day: %v", version, err)
	}
	return time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
}

// dayVersion is the release version of a day, unpadded as warpctl writes it.
func dayVersion(day time.Time) string {
	return fmt.Sprintf("%d.%d.%d", day.Year(), int(day.Month()), day.Day())
}

// The apps take the date from which both signatures are demanded from
// connect/releasesig alone (ReleaseA plus 28 days). No Go file in the sdk
// sets a Policy's RequireBothFrom to a literal outside its tests, or names the
// both-signatures day the 12-10 plan assumed, ReleaseA's day or the day it
// gives.
func TestNoHardCodedReleaseSignatureDate(t *testing.T) {
	literal := regexp.MustCompile(`RequireBothFrom:\s*"`)
	stale := []string{"2027.1.7"}
	if releasesig.ReleaseA != "" {
		stale = append(stale, `"`+releasesig.ReleaseA+`"`, `"`+releasesig.DefaultPolicy.RequireBothFrom+`"`)
	}
	var checked int
	err := filepath.WalkDir(".", func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if name := entry.Name(); path != "." && (strings.HasPrefix(name, ".") || name == "vendor" || name == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		checked++
		for i, line := range strings.Split(string(data), "\n") {
			if !strings.HasSuffix(path, "_test.go") && literal.MatchString(line) {
				t.Errorf("%s:%d: RequireBothFrom set by hand; use releasesig.DefaultPolicy: %s", path, i+1, strings.TrimSpace(line))
			}
			for _, date := range stale {
				if strings.Contains(line, date) && !strings.Contains(line, "stale := ") {
					t.Errorf("%s:%d: names %s; derive it from releasesig.ReleaseA", path, i+1, date)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked < 50 {
		t.Fatalf("checked %d Go files; the walk did not reach the module", checked)
	}
}
