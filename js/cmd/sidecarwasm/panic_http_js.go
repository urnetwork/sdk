//go:build js && wasm && sidecar_http

// The HTTP leg's guard of a call that may panic. The leg takes connect through operator-core alone (owner decision 251),
// so it has a guard of its own.

package main

import (
	"fmt"
	"os"
	"runtime/debug"
)

// Runs do, and keeps a panic in it from ending the Worker's program. The browser's console gets the panic's type and its
// stack, never its value, which could name a path or a value of the person's (I-13).
func containPanic(do func()) {
	defer func() {
		if panicked := recover(); panicked != nil {
			fmt.Fprintf(os.Stderr, "[page]a call panicked: %T\n%s", panicked, debug.Stack())
		}
	}()
	do()
}
