package sdk

import (
	"testing"
	"time"
)

// iOS sends a packet tunnel near its warning line up to 42 memory-pressure
// warnings a second, and the tunnel sampled its memory before and after the
// release each one asked for: two ReadMemStats, each stopping the world, and
// four log lines per warning. Ten seconds of warnings at 42 a second now take
// two sample pairs, one per 5 s, and each pair counts the warnings before it
// that went unsampled, so the [memory] lines still account for all 420.
// Before, every warning was sampled: 420 pairs.
func TestExtensionMemoryPressureSamplesOnePairPerIntervalWithTheSkippedCount(t *testing.T) {
	admission := newPressureSampleAdmission(defaultPressureSampleSettings())
	start := time.Unix(1_000_000, 0)
	warningCount := 420
	sampledCount := 0
	skippedSum := int64(0)
	var skippedCounts []int64
	for i := 0; i < warningCount; i += 1 {
		at := start.Add(time.Duration(i) * time.Second / 42)
		if skippedCount, admitted := admission.admit(at); admitted {
			sampledCount += 1
			skippedSum += skippedCount
			skippedCounts = append(skippedCounts, skippedCount)
		}
	}
	if sampledCount != 2 {
		t.Fatalf("%d warnings over 10 s took %d sample pairs, want 2 (one per 5 s)", warningCount, sampledCount)
	}
	if skippedCounts[0] != 0 || skippedCounts[1] != 209 {
		t.Fatalf("the pairs reported %v unsampled warnings before them, want [0 209]", skippedCounts)
	}
	// the next pair reports the rest, so every warning is counted once
	skippedCount, admitted := admission.admit(start.Add(10 * time.Second))
	if !admitted || skippedCount != 209 {
		t.Fatalf("the pair after the burst was admitted=%t with %d unsampled before it, want true with 209", admitted, skippedCount)
	}
	if got := int64(sampledCount+1) + skippedSum + skippedCount; got != int64(warningCount)+1 {
		t.Fatalf("the pairs account for %d warnings, want %d", got, warningCount+1)
	}
}

// A quiet warning is sampled at once, and a non-positive interval samples
// every warning, as before.
func TestExtensionMemoryPressureSampleAdmitsAQuietWarningAndHonorsANonPositiveInterval(t *testing.T) {
	start := time.Unix(1_000_000, 0)
	admission := newPressureSampleAdmission(defaultPressureSampleSettings())
	if skippedCount, admitted := admission.admit(start); !admitted || skippedCount != 0 {
		t.Fatalf("the first warning was admitted=%t with %d skipped, want true with 0", admitted, skippedCount)
	}
	if _, admitted := admission.admit(start.Add(time.Hour)); !admitted {
		t.Fatal("a warning an hour after the last was not sampled")
	}

	every := newPressureSampleAdmission(&pressureSampleSettings{MinInterval: 0})
	for i := 0; i < 42; i += 1 {
		if _, admitted := every.admit(start.Add(time.Duration(i) * time.Millisecond)); !admitted {
			t.Fatalf("a non-positive interval did not sample warning %d", i)
		}
	}
}
