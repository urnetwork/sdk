//go:build js && !ios_extension && !sidecar_page

package sdk

// The cloud setup wizard is the apps' and ur.io's page's (§18.5's js row; owner decisions 817 and 1427): on any other js build,
// CloudSetup answers nil.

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
