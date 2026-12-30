//go:build js && wasm && (sidecar_http || sidecar_page)

// The Worker's heap budget (heap_js.go): the default is §18.4's, garbage made beside a large live heap is collected
// before the heap passes the budget, where the collector alone lets it double, and a heap that needs more than its budget
// gets it without a cycle for each few bytes.

package main

import (
	"runtime"
	"runtime/debug"
	"testing"
)

func TestPageHeapStaysWithinItsBudget(t *testing.T) {
	previous := debug.SetMemoryLimit(-1)
	defer debug.SetMemoryLimit(previous)
	release := holdPageHeap(defaultPageHeapSettings())
	if held := debug.SetMemoryLimit(-1); held != 64*1024*1024 {
		t.Fatalf("the Worker's heap is held to %d bytes", held)
	}
	if release(); debug.SetMemoryLimit(-1) != previous {
		t.Fatalf("a released heap is held to %d bytes, want %d", debug.SetMemoryLimit(-1), previous)
	}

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
	release = holdPageHeap(&pageHeapSettings{ByteCount: int64(stats.Sys-stats.HeapReleased) + room, RoomPercent: 25})
	if grown := churn(); room+pieceByteCount < grown {
		t.Errorf("under a budget with %d bytes to spare the heap grew by %d", room, grown)
	}
	release()
	if grown := churn(); grown <= room+pieceByteCount {
		t.Errorf("with no budget the heap grew by %d bytes, so this shows nothing", grown)
	}
	runtime.KeepAlive(live)
}

// A heap that lives beyond its budget grows by its room between two cycles, from the program's first look at its heap on,
// which only a run of this test without the one above shows. Each piece yields, as a Worker's program does at its end, so
// a cycle that is due runs whether or not it stops the program.
func TestPageHeapBeyondItsBudgetIsNotCollectedForEachPiece(t *testing.T) {
	const pieceByteCount, liveByteCount, madeByteCount = 4 * 1024, 64 * 1024 * 1024, 32 * 1024 * 1024
	live := make([][]byte, 32)
	for i := range live {
		live[i] = make([]byte, liveByteCount/len(live))
	}
	release := holdPageHeap(&pageHeapSettings{ByteCount: liveByteCount / 2, RoomPercent: 25})
	defer release()
	// the cycle that shows the heap, and the pieces after which its look is over
	runtime.GC()
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	before := stats.NumGC
	// a cycle for each quarter of what is live, and as many again for a cycle that comes early
	const mostCycles = 2 * madeByteCount / (liveByteCount / 4)
	for made := 0; made < madeByteCount; made += pieceByteCount {
		pageHeapPiece = make([]byte, pieceByteCount)
		runtime.Gosched()
		if made%(64*pieceByteCount) != 0 {
			continue
		}
		if runtime.ReadMemStats(&stats); mostCycles < stats.NumGC-before {
			t.Fatalf("%d cycles for the first %d bytes beside %d live ones, want at most %d for %d", stats.NumGC-before, made, liveByteCount, mostCycles, madeByteCount)
		}
	}
	if limit := debug.SetMemoryLimit(-1); limit <= liveByteCount {
		t.Errorf("a heap with %d live bytes is held to %d", liveByteCount, limit)
	}
	runtime.KeepAlive(live)
}

// Keeps a piece on the heap until the next one.
var pageHeapPiece []byte

func TestPageHeapLimitFollowsTheHeap(t *testing.T) {
	const mib = 1024 * 1024
	settings := defaultPageHeapSettings()
	for _, heap := range []struct {
		live, held, other, limit int64
	}{
		{live: 0, held: 0, other: 0, limit: 64 * mib},
		{live: 40 * mib, held: 50 * mib, other: 5 * mib, limit: 64 * mib},
		// more than the budget from an earlier need, not given back yet
		{live: 10 * mib, held: 90 * mib, other: 5 * mib, limit: 90 * mib},
		{live: 100 * mib, held: 110 * mib, other: 5 * mib, limit: 130 * mib},
	} {
		if limit := settings.limitByteCount(heap.live, heap.held, heap.other); limit != heap.limit {
			t.Errorf("%d live of %d held bytes: a limit of %d, want %d", heap.live, heap.held, limit, heap.limit)
		}
	}
}
