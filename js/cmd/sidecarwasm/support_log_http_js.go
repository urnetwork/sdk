//go:build js && wasm && sidecar_http

// The read-only HTTP leg keeps the page support lifecycle empty.

package main

import "github.com/urnetwork/sidecar"

// The HTTP leg's empty lifecycle.
type pageSupportLog struct{}

// Leaves the HTTP leg without a writer.
func newPageSupportLog(*sidecar.SidecarSettings, bool) *pageSupportLog { return nil }

// The HTTP worker has no attachment to prepare.
func (self *pageSupportLog) PrepareAttach(sidecar.SidecarStore) func() { return nil }

// The HTTP worker has no ring to drain.
func (self *pageSupportLog) Close() {}
