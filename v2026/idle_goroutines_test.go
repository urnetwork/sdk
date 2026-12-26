package sdk

// Goroutine counts for the idle goroutine tests (the 2026-12-16 idle goroutine
// inventory of the phone). A count names the function a goroutine waits in:
// the first frame of its stack outside the runtime and the standard library's
// synchronization, so a goroutine that merely called, or was created by, a
// function with the name does not count.

import (
	"runtime"
	"strings"
)

// The frames a parked goroutine's stack starts with before its own code.
var idleGoroutineSkippedFramePrefixes = []string{
	"runtime.",
	"internal/",
	"sync.",
	"time.",
	"context.",
	"reflect.",
	"github.com/urnetwork/connect/v2026.HandleError",
	"github.com/urnetwork/connect/v2026.(*Monitor).",
	"github.com/urnetwork/connect/v2026.(*MonitorValue[",
}

// A complete goroutine dump, grown past the first buffer instead of truncated.
func idleGoroutineStacks() string {
	for byteCount := 1024 * 1024; ; byteCount *= 2 {
		stackBytes := make([]byte, byteCount)
		writtenByteCount := runtime.Stack(stackBytes, true)
		if writtenByteCount < len(stackBytes) {
			return string(stackBytes[:writtenByteCount])
		}
	}
}

// The function a goroutine's stack waits in: its first frame that is not one
// of idleGoroutineSkippedFramePrefixes.
func idleGoroutineWaitFrame(goroutine string) string {
	lines := strings.Split(goroutine, "\n")
	for _, line := range lines[1:] {
		if line == "" || strings.HasPrefix(line, "\t") || strings.HasPrefix(line, "created by ") {
			continue
		}
		skipped := false
		for _, prefix := range idleGoroutineSkippedFramePrefixes {
			if strings.HasPrefix(line, prefix) {
				skipped = true
				break
			}
		}
		if !skipped {
			return line
		}
	}
	return ""
}

// The goroutines of the process that wait in a function whose name starts
// with any of the prefixes, and every goroutine's wait frame for a failure
// message. Inside a synctest bubble, only the bubble's goroutines count.
func idleGoroutinesWaitingIn(prefixes ...string) (int, map[string]int) {
	callerStack := make([]byte, 4096)
	callerHeader, _, _ := strings.Cut(string(callerStack[:runtime.Stack(callerStack, false)]), "\n")
	bubbleTag := ""
	if _, tag, ok := strings.Cut(callerHeader, ", synctest bubble "); ok {
		bubbleTag = ", synctest bubble " + tag
	}
	goroutineCount := 0
	waitFrames := map[string]int{}
	for _, goroutine := range strings.Split(idleGoroutineStacks(), "\n\n") {
		header, _, _ := strings.Cut(goroutine, "\n")
		if bubbleTag != "" && !strings.HasSuffix(header, bubbleTag) {
			continue
		}
		waitFrame := idleGoroutineWaitFrame(goroutine)
		name, _, _ := strings.Cut(waitFrame, "(0x")
		waitFrames[name] += 1
		for _, prefix := range prefixes {
			if strings.HasPrefix(waitFrame, prefix) {
				goroutineCount += 1
				break
			}
		}
	}
	return goroutineCount, waitFrames
}
