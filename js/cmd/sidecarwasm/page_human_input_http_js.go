//go:build js && wasm && sidecar_http

package main

// This leg runs no agents, so its host asks the person nothing.
type pageHostInputs struct{}
