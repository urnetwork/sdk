//go:build js && wasm && sidecar_page

// The page Worker checks a public host's certificate itself (roots_js.go): it holds the public authorities, where Go under
// js finds none. test/sidecarwasm_boot.test.ts runs it.

package main

import (
	"crypto/x509"
	"testing"
)

func TestPageTrustsPublicAuthorities(t *testing.T) {
	roots, err := x509.SystemCertPool()
	if err != nil {
		t.Fatal(err)
	}
	if roots.Equal(x509.NewCertPool()) {
		t.Fatal("the page Worker trusts no authority, so no TLS session it opens over the network verifies")
	}
}
