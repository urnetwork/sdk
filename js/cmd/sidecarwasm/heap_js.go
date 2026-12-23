//go:build js && wasm && (sidecar_http || sidecar_page)

// The Worker's heap budget (sidecar §18.4). Linear memory never shrinks, and the collector lets a heap double before
// its next cycle, so what one large save leaves behind stays with the tab. The runtime's soft memory limit counts what
// the runtime mapped and not the wasm's data, which is what the budget counts, and collects sooner as the heap nears
// it. A heap that needs more still gets it: the collector then takes at most half of the Worker's time.

package main

import (
	"runtime/debug"
)

type pageHeapSettings struct {
	// The heap's budget above the wasm's data; 0 or less leaves the runtime's own.
	ByteCount int64
}

func defaultPageHeapSettings() *pageHeapSettings {
	return &pageHeapSettings{ByteCount: 64 * 1024 * 1024}
}

// Holds the program's heap to settings, answering the limit it had.
func holdPageHeap(settings *pageHeapSettings) int64 {
	if settings.ByteCount <= 0 {
		return debug.SetMemoryLimit(-1)
	}
	return debug.SetMemoryLimit(settings.ByteCount)
}
