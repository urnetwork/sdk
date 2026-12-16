//go:build js && !ios_extension

package sdk

// The cloud setup wizard is the apps' alone (§18.5's js row; owner decision 817): on js, CloudSetup answers nil.

import (
	"testing"
)

// A js Sidecar has no cloud setup, made or not.
func TestSidecarCloudSetupNilOnJs(t *testing.T) {
	sidecar := &Sidecar{}
	if setup := sidecar.CloudSetup(); setup != nil {
		t.Fatalf("CloudSetup answered %+v on js", setup)
	}
	var none *Sidecar
	if setup := none.CloudSetup(); setup != nil {
		t.Fatal("a nil Sidecar's CloudSetup answered one on js")
	}
}
