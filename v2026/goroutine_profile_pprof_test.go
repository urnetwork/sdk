//go:build !ios

// writeGoroutineProfile (goroutine_profile_pprof.go) is behind !ios, like the
// heap profile writers, so its test is too.
package sdk

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// Stays parked until its goroutine profile has been written.
//
//go:noinline
func goroutineProfileFixture(started *sync.WaitGroup, release <-chan struct{}) {
	started.Done()
	<-release
}

// The goroutine profile counts the goroutines of each distinct stack (debug=1)
// into a private file that replaces any file there: three goroutines parked
// at one site are one record of three.
func TestWriteGoroutineProfileAggregatesByStack(t *testing.T) {
	release := make(chan struct{})
	var started sync.WaitGroup
	started.Add(3)
	for i := 0; i < 3; i += 1 {
		go goroutineProfileFixture(&started, release)
	}
	started.Wait()
	t.Cleanup(func() { close(release) })

	path := filepath.Join(t.TempDir(), "goroutines.txt")
	if err := os.WriteFile(path, []byte("stale"), 0o666); err != nil {
		t.Fatalf("write stale destination: %v", err)
	}
	if err := os.Chmod(path, 0o666); err != nil {
		t.Fatalf("broaden stale destination: %v", err)
	}
	if err := writeGoroutineProfile(path); err != nil {
		t.Fatalf("writeGoroutineProfile: %v", err)
	}
	profile, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read profile: %v", err)
	}
	text := string(profile)
	if !strings.HasPrefix(text, "goroutine profile: total ") || strings.Contains(text, "stale") {
		t.Fatalf("the profile is not a fresh debug=1 goroutine profile: %.200q", text)
	}
	found := false
	for _, record := range strings.Split(text, "\n\n") {
		header := regexp.MustCompile(`(?m)^(\d+) @`).FindStringSubmatch(record)
		if header != nil && strings.Contains(record, "goroutineProfileFixture") {
			count, _ := strconv.Atoi(header[1])
			found = count == 3
		}
	}
	if !found {
		t.Fatalf("the three parked goroutines are not one record of three:\n%s", text)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the profile is not private: %v %v", info, err)
	}
	if err := writeGoroutineProfile(filepath.Join(t.TempDir(), "missing", "goroutines.txt")); !os.IsNotExist(err) {
		t.Fatalf("a missing directory returned %v, want not exist", err)
	}
}
