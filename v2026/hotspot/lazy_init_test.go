package hotspot

import (
	"regexp"
	"slices"
	"sync"
	"testing"
)

// The package's patterns compile on first use rather than at init (the ios
// network extension's memory budget). Each test below covers all of them, so
// a new one is added here.

// The lazily compiled pattern is the pattern that was compiled at init, so it
// matches exactly as it did. The literal is the one the package compiled at
// init before.
func TestLazyPatternsAreTheInitPatterns(t *testing.T) {
	if source := darwinSharingBridgeName().String(); source != `^bridge([0-9]+)$` {
		t.Errorf("darwinSharingBridgeName is %q, expected the init pattern", source)
	}
}

// Callers that reach the pattern at the same time all get the one pattern, and
// match with it while others compile or use it. Released together at a
// barrier; run alone (go test -race -run TestLazyInitConcurrentFirstUse) it is
// the pattern's first use, and the race detector watches the compile.
func TestLazyInitConcurrentFirstUse(t *testing.T) {
	const callerCount = 16
	start := make(chan struct{})
	patterns := make([]*regexp.Regexp, callerCount)
	names := make([][]string, callerCount)
	var wait sync.WaitGroup
	for i := 0; i < callerCount; i += 1 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			patterns[i] = darwinSharingBridgeName()
			names[i] = hotspotInterfaceNames(darwinHotspotInterfaces(testDarwinSystemInterfaces()))
		}()
	}
	close(start)
	wait.Wait()

	for i := 0; i < callerCount; i += 1 {
		if patterns[i] == nil || patterns[i] != patterns[0] {
			t.Errorf("caller %d got pattern %p, expected the one %p", i, patterns[i], patterns[0])
		}
		if !slices.Equal(names[i], []string{"bridge100", "bridge101"}) {
			t.Errorf("caller %d found the downstreams %v", i, names[i])
		}
	}
}
