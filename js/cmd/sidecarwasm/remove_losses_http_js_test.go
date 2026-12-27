//go:build js && wasm && sidecar_http && !sidecar_page

package main

// The core of this build reviews no sign-out.
type testLosesSidecar struct{}
