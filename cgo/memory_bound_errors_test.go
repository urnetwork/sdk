//go:build cgo

package main

// The c abi's record of the errors it handed out by their text (errors.go),
// the record that keeps an api error's kind for a host that classifies it
// later: at most RetainedErrorCount of the errors with a kind or a wait, the
// newest, each text once, and none of the ordinary failures. An app that
// meets an error with a kind every few seconds for as long as it runs keeps
// no more than the count.
//
// TestCgoErrorRegistryKeepsTheMostRecentErrors pins the order with a count of
// two and TestCgoErrorsWithoutAKindTakeNoPlace the ordinary failures; this
// test drives the registry, and the abi's own through cError, with many times
// its count in distinct errors.

import (
	"fmt"
	"testing"
)

// Distinct errors with a kind, 1, 4 and 16 times the default count, each also
// handed out a second time later (a host that meets the same failure again):
// the registry keeps exactly the count, each text once, in an order array
// within four times the count, whatever the number of errors. The abi's own
// registry, fed through cError, keeps the same bound.
func TestMemoryBoundCgoErrorRegistryKeepsAtMostItsCount(t *testing.T) {
	// the errors a registry keeps and the array behind its order
	counts := func(registry *cgoErrorRegistry) (errorCount int, textCount int, textCap int, textByteCount int) {
		registry.stateLock.Lock()
		defer registry.stateLock.Unlock()
		for _, text := range registry.texts {
			textByteCount += len(text)
		}
		return len(registry.textErrors), len(registry.texts), cap(registry.texts), textByteCount
	}
	settings := defaultCgoErrorSettings()
	count := settings.RetainedErrorCount
	registry := newCgoErrorRegistry(settings)
	failure := func(i int) error {
		return fmt.Errorf("synthetic operation %d: %w", i, testingInProgressFailure())
	}
	maxTextByteCount := len(failure(16 * count).Error())

	added := 0
	for _, factor := range []int{1, 4, 16} {
		for added < factor*count {
			err := failure(added)
			registry.add(err.Error(), err)
			if 0 < added {
				again := failure(added - 1)
				registry.add(again.Error(), again)
			}
			added += 1
		}
		errorCount, textCount, textCap, textByteCount := counts(registry)
		if errorCount != count || textCount != count || 4*count < textCap || count*maxTextByteCount < textByteCount {
			t.Fatalf("after %d errors the registry keeps %d errors under %d texts of %d bytes in an array of %d, want %d",
				added, errorCount, textCount, textByteCount, textCap, count)
		}
		if _, ok := registry.get(failure(added - 1).Error()); !ok {
			t.Fatalf("after %d errors the newest is not kept", added)
		}
		if _, ok := registry.get(failure(added - count - 1).Error()); ok {
			t.Fatalf("after %d errors one older than the newest %d is kept", added, count)
		}
	}

	for i := range 4 * count {
		cStringFree(cError(fmt.Errorf("synthetic abi failure %d: %w", i, testingInProgressFailure())))
	}
	if errorCount, textCount, textCap, _ := counts(errorRegistry); errorCount != count || textCount != count || 4*count < textCap {
		t.Fatalf("after %d errors through the abi its registry keeps %d errors under %d texts in an array of %d, want %d",
			4*count, errorCount, textCount, textCap, count)
	}
}
