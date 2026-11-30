//go:build js && wasm && sidecar_http

// The page Worker on the sidecar_http leg, the extension's Worker's (§18.10, D-SDK-19; owner decision 794): no file
// registers a part there, so a network opens as it did before the page leg, its status naming none.

package main

import (
	"testing"

	"github.com/urnetwork/sidecar"
)

// The leg this file builds for, with no part registered, and an opened network's status naming none.
func TestHttpLegTakesNoParts(t *testing.T) {
	if pageLegName != "sidecar_http" {
		t.Fatalf("built for %s", pageLegName)
	}
	if len(pageComponentRegistrations) != 0 {
		t.Fatalf("%d parts registered on the sidecar_http leg", len(pageComponentRegistrations))
	}
	status := testOpenNetwork(t, testPageWorker(t), sidecar.NewId())
	if status.Components != nil {
		t.Fatalf("the status names parts: %+v", status.Components)
	}
}
