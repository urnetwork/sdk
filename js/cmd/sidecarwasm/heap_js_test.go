//go:build js && wasm && (sidecar_http || sidecar_page)

// The Worker's heap budget (heap_js.go): the default is §18.4's, and garbage made beside a large live heap is collected
// before the heap passes the budget, where the collector alone lets it double.

package main

import (
	"runtime"
	"runtime/debug"
	"testing"
)

func TestPageHeapStaysWithinItsBudget(t *testing.T) {
	previous := debug.SetMemoryLimit(-1)
	defer debug.SetMemoryLimit(previous)
	if holdPageHeap(defaultPageHeapSettings()); debug.SetMemoryLimit(-1) != 64*1024*1024 {
		t.Fatalf("the Worker's heap is held to %d bytes", debug.SetMemoryLimit(-1))
	}
	holdPageHeap(&pageHeapSettings{ByteCount: previous})

	const pieceByteCount = 2 * 1024 * 1024
	live := make([][]byte, 32)
	for i := range live {
		live[i] = make([]byte, pieceByteCount)
	}
	runtime.GC()
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	held := stats.HeapAlloc
	// the most the heap holds while garbage of four times the live heap is made, over what was live
	churn := func() uint64 {
		peak := uint64(0)
		for range 4 * len(live) {
			live[0] = make([]byte, pieceByteCount)
			runtime.ReadMemStats(&stats)
			peak = max(peak, stats.HeapAlloc)
		}
		return peak - min(peak, held)
	}
	const room = 24 * 1024 * 1024
	// the limit counts all the runtime mapped, less what it gave back
	runtime.GC()
	debug.FreeOSMemory()
	runtime.ReadMemStats(&stats)
	holdPageHeap(&pageHeapSettings{ByteCount: int64(stats.Sys-stats.HeapReleased) + room})
	if grown := churn(); room+pieceByteCount < grown {
		t.Errorf("under a budget with %d bytes to spare the heap grew by %d", room, grown)
	}
	holdPageHeap(&pageHeapSettings{ByteCount: previous})
	if grown := churn(); grown <= room+pieceByteCount {
		t.Errorf("with no budget the heap grew by %d bytes, so this shows nothing", grown)
	}
	runtime.KeepAlive(live)
}
