//go:build js && wasm && sidecar_http

// The read-only HTTP leg keeps the page support lifecycle empty.

package main

import "github.com/urnetwork/sidecar"

// The HTTP leg's empty lifecycle.
type pageSupportLog struct{}

// Leaves the HTTP leg without a writer.
func newPageSupportLog(*sidecar.SidecarSettings, bool) *pageSupportLog { return nil }

// The HTTP worker never starts a page ring.
func (self *pageSupportLog) Start(sidecar.SidecarStore) error { return nil }

// The HTTP worker has no ring to drain.
func (self *pageSupportLog) Close() {}
