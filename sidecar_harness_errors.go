//go:build !ios_extension && (!js || sidecar_page)

package sdk

// What the calls to a Harness are refused with, on ur.io's page as in the apps.

import (
	"errors"
)

var (
	// A spec or a response the method cannot take; the text names no value it held.
	errSidecarHarnessRequest = errors.New("harness: the request is malformed")
	// No agent of that id is open in this Harness.
	errSidecarHarnessAgent = errors.New("harness: no such agent is open")
	// What a Harness answers with neither a local core nor a remote backend: a closed Sidecar.
	errSidecarHarnessNoCore = errors.New("harness: this Sidecar has no core, local or remote")
)
