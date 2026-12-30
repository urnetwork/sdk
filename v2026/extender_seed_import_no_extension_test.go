//go:build !ios_extension

// The tests of extender_seed_import_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of extender_seed_import_test.go
// builds there.
package sdk

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// The account screen's import goes to the device's space, in every form, and
// dials nothing.
func TestExtenderSeedImportThroughTheViewController(t *testing.T) {
	space, clock, dialer := newTestSeedImportSpace(t, testSeedStoragePath(t))
	vc := newExtenderViewController(context.Background(), &testSeedImportDevice{networkSpace: space})
	t.Cleanup(vc.Close)

	envelope := testSeedEnvelope(t, clock.Now(), testSeedBundleSpec{sequence: 9})
	if result := vc.ImportSeed(testSeedText(t, envelope)); !result.Ok || result.Outcome != ExtenderSeedImportOutcomeAccepted {
		t.Fatalf("ImportSeed: %+v", result)
	}
	if result := vc.ImportSeedData(testSeedBytes(t, envelope)); !result.Ok || result.Outcome != ExtenderSeedImportOutcomeIdentical {
		t.Errorf("ImportSeedData: %+v", result)
	}
	path := filepath.Join(t.TempDir(), "seed.bin")
	if err := os.WriteFile(path, testSeedBytes(t, envelope), 0600); err != nil {
		t.Fatal(err)
	}
	if result := vc.ImportSeedFile(path); !result.Ok || result.Outcome != ExtenderSeedImportOutcomeIdentical {
		t.Errorf("ImportSeedFile: %+v", result)
	}
	forged := testSeedEnvelope(t, clock.Now(), testSeedBundleSpec{sequence: 10, signer: testSeedForgerPrivateKey})
	if result := vc.ImportSeed(testSeedText(t, forged)); result.Ok || result.Error != ExtenderSeedImportErrorForged {
		t.Errorf("a forged bundle through the controller: %+v", result)
	}
	if status := vc.GetSeedStatus(); status.Sequence != 9 || status.Source != ExtenderSeedSourceImport {
		t.Errorf("the controller's seed status is %+v", status)
	}
	// an import applies; it never dials
	if dialed := dialer.dialed(); len(dialed) != 0 {
		t.Errorf("an import through the controller dialed %v", dialed)
	}
}
