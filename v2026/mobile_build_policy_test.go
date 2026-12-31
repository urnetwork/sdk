package sdk

import (
	"os"
	"runtime"
	"strconv"
	"testing"
)

// TestMobileBuildMemoryProfileRate is exercised by
// build/check_mobile_runtime_policy with the same linker setting used by all
// Android and Apple gomobile artifacts. Ordinary `go test` runs skip it because
// their runtime policy is controlled by the Go tool, not the release Makefile.
func TestMobileBuildMemoryProfileRate(t *testing.T) {
	expectedText := os.Getenv("SDK_EXPECT_MEMORY_PROFILE_RATE")
	if expectedText == "" {
		t.Skip("mobile release linker policy is not active")
	}
	expected, err := strconv.Atoi(expectedText)
	if err != nil {
		t.Fatalf("parse SDK_EXPECT_MEMORY_PROFILE_RATE: %v", err)
	}
	if runtime.MemProfileRate != expected {
		t.Fatalf("runtime.MemProfileRate = %d, want %d", runtime.MemProfileRate, expected)
	}
	var reader mobileMemoryRuntimeReader
	var snapshot mobileMemoryRuntimeSnapshot
	reader.read(&snapshot, nil)
	if snapshot.memoryProfileRateByteCount != int64(expected) {
		t.Fatalf(
			"sampler memory profile rate = %d, want %d",
			snapshot.memoryProfileRateByteCount,
			expected,
		)
	}
}

// TestMobileBuildAdaptiveStackStart is exercised by
// build/check_mobile_runtime_policy beside the profile rate. A library linked
// with adaptivestackstart=0 (MOBILE_RUNTIME_GODEBUG_EXTRA, the Android iOS
// surrogate's ios-memory-audit-v5) keeps new goroutines at the minimum stack
// even after a GC scans deep stacks; every other library raises the starting
// size at that GC. Ordinary `go test` runs skip it.
func TestMobileBuildAdaptiveStackStart(t *testing.T) {
	expected := os.Getenv("SDK_EXPECT_ADAPTIVE_STACK_START")
	if expected == "" {
		t.Skip("mobile release linker policy is not active")
	}
	if expected != "0" && expected != "1" {
		t.Fatalf("SDK_EXPECT_ADAPTIVE_STACK_START = %q, want 0 or 1", expected)
	}
	before := GetMemoryStats().StackStartingByteCount
	after := mobileBuildPolicyTestDeepStackStart()
	if expected == "0" && (before != 2048 || after != 2048) {
		t.Fatalf("with adaptivestackstart=0 the starting stack went %d -> %d across a deep-stack GC, want 2048 throughout", before, after)
	}
	if expected == "1" && after <= 2048 {
		t.Fatalf("with the adaptive stack start the starting stack is %d after a deep-stack GC, want above the 2048 minimum", after)
	}
}

// The starting stack size read during a GC that scans 200 goroutines parked
// deep in a recursion.
func mobileBuildPolicyTestDeepStackStart() int64 {
	ready := make(chan struct{}, 200)
	done := make(chan struct{})
	var deep func(n int) byte
	deep = func(n int) byte {
		var pad [512]byte
		pad[n%len(pad)] = byte(n)
		if n == 0 {
			ready <- struct{}{}
			<-done
			return pad[0]
		}
		return deep(n-1) + pad[n%len(pad)]
	}
	for i := 0; i < 200; i += 1 {
		go deep(40)
	}
	for i := 0; i < 200; i += 1 {
		<-ready
	}
	runtime.GC()
	starting := GetMemoryStats().StackStartingByteCount
	close(done)
	return starting
}
