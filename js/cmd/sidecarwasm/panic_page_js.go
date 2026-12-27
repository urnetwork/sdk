//go:build js && wasm && sidecar_page

// The page leg's guard of a call that may panic. The leg links connect for its network, so connect's own guard logs it.

package main

import "github.com/urnetwork/connect"

// Runs do, and keeps a panic in it from ending the Worker's program.
func containPanic(do func()) {
	connect.HandleError(do)
}
