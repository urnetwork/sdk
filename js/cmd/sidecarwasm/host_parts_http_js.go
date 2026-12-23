//go:build js && wasm && sidecar_http

package main

// The HTTP leg's SidecarHost answers for no part of the network: it runs no Harness, so nothing asks the person here.
type pageHostParts struct{}
