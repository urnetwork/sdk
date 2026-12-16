package sdk

// Android delivers onTrimMemory on its main thread, and the app relays it
// with ReportMemoryTrimLevel. A level that frees memory forces a collection
// and returns memory to the system, which takes as long as the heap is large:
// Play Android vitals (28 days to 12-01) had the Android main thread inside
// Sdk.reportMemoryTrimLevel when the system declared it not responding. The
// relay returns at once, and the reclamation runs on a goroutine.

import (
	"testing"
	"time"
)

func TestReportMemoryTrimLevelReturnsWhileTheReclamationRuns(t *testing.T) {
	freeEntered := make(chan struct{})
	freeRelease := make(chan struct{})
	released := false
	release := func() {
		if !released {
			released = true
			close(freeRelease)
		}
	}
	t.Cleanup(release)

	previous := defaultMobileTrimLevelReporter
	now := time.Unix(100, 0)
	defaultMobileTrimLevelReporter = &mobileTrimLevelReporter{
		cooldown:       time.Minute,
		now:            func() time.Time { return now },
		trimmerStarted: func() bool { return true },
		armQuiet:       func() {},
		trim:           func(force bool) ByteCount { return 0 },
		shed:           func() {},
		// the forced collection, held until the test releases it
		free: func() {
			close(freeEntered)
			<-freeRelease
		},
	}
	t.Cleanup(func() {
		defaultMobileTrimLevelReporter = previous
	})

	returned := make(chan struct{})
	go func() {
		defer close(returned)
		ReportMemoryTrimLevel(androidTrimMemoryComplete)
	}()
	select {
	case <-returned:
	case <-time.After(hotGetterTestGuardTimeout):
		t.Fatal("ReportMemoryTrimLevel waited for the reclamation it started")
	}

	// the reclamation still runs, after the relay returned
	select {
	case <-freeEntered:
	case <-time.After(hotGetterTestGuardTimeout):
		t.Fatal("the reclamation never ran")
	}
	release()
}
