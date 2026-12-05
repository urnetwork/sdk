//go:build !ios_extension && !js

// The native remote harness shell refuses every operation that needs discovery or attach.

package sdk

import (
	"context"
	"errors"
	"go/build"
	"sync"
	"sync/atomic"
	"testing"
)

// A backend that counts calls and close without opening any transport.
type testRemoteHarnessesBackend struct {
	sidecarBackend
	calls  atomic.Int32
	closes atomic.Int32
}

// Records an unexpected dispatch.
func (self *testRemoteHarnessesBackend) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	self.calls.Add(1)
	return errors.New("remote harness fixture received a backend call")
}

// Records the owning Sidecar's teardown.
func (self *testRemoteHarnessesBackend) close() {
	self.closes.Add(1)
}

// Counts unexpected notifications, including any from a worker.
type testRemoteHarnessesListener struct {
	changes atomic.Int32
}

// Records a notification if one reaches the fixture.
func (self *testRemoteHarnessesListener) OnChange(changeJson string) {
	self.changes.Add(1)
}

// The shell refuses before dispatch and offers a closable, silent subscription on both sides of owner teardown.
func TestRemoteHarnessesShellAnswersNotBuilt(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	events := newSidecarEventDispatch(ctx, defaultSidecarEventSettings())
	backend := &testRemoteHarnessesBackend{}
	owner := &Sidecar{
		ctx:       ctx,
		cancel:    cancel,
		events:    events,
		closeDone: make(chan struct{}),
		remote:    backend,
	}
	t.Cleanup(func() {
		owner.Close()
		cancel()
		<-events.done
	})

	controller := owner.RemoteHarnesses()
	if controller == nil {
		t.Fatal("RemoteHarnesses returned a nil controller")
	}
	listener := &testRemoteHarnessesListener{}
	assertUnavailable := func(phase string) {
		t.Helper()
		if output, err := controller.List(); output != "" || !errors.Is(err, ErrSidecarComputeNotBuilt) {
			t.Errorf("%s List returned %q, %v", phase, output, err)
		}
		for _, harness := range []string{"", "device:fixture", "enclave:fixture"} {
			if output, err := controller.Attach(harness, "fixture-session"); output != "" || !errors.Is(err, ErrSidecarComputeNotBuilt) {
				t.Errorf("%s Attach(%q) returned %q, %v", phase, harness, output, err)
			}
			if err := controller.Manage(harness); !errors.Is(err, ErrSidecarComputeNotBuilt) {
				t.Errorf("%s Manage(%q) returned %v", phase, harness, err)
			}
		}
		for _, candidate := range []SidecarRemoteHarnessesListener{nil, listener} {
			sub := controller.AddListener(candidate)
			if sub == nil {
				t.Fatalf("%s AddListener(%T) returned a nil subscription", phase, candidate)
			}
			sub.Close()
			sub.Close()
		}
	}
	assertUnavailable("open")

	owner.Close()
	select {
	case <-owner.closeDone:
	default:
		t.Fatal("the synthetic owner did not finish Close")
	}
	<-events.done
	if ctx.Err() != context.Canceled {
		t.Errorf("the owner context returned %v after Close", ctx.Err())
	}
	if afterClose := owner.RemoteHarnesses(); afterClose != controller {
		t.Errorf("RemoteHarnesses after Close returned %p, want %p", afterClose, controller)
	}
	assertUnavailable("closed")
	owner.Close()
	if closes := backend.closes.Load(); closes != 1 {
		t.Errorf("the backend closed %d times, want one", closes)
	}
	if calls := backend.calls.Load(); calls != 0 {
		t.Errorf("the shell reached the backend %d times", calls)
	}
	if changes := listener.changes.Load(); changes != 0 {
		t.Errorf("the shell notified its listener %d times", changes)
	}
}

// Concurrent first calls share one controller, enumerated once for teardown by its own Sidecar.
func TestRemoteHarnessesMadeOnce(t *testing.T) {
	owner := &Sidecar{}
	if owner.remoteHarnesses != nil {
		t.Fatal("a fresh Sidecar already has a remote harness controller")
	}
	const callerCount = 8
	var started sync.WaitGroup
	started.Add(callerCount)
	release := make(chan struct{})
	controllers := make(chan *SidecarRemoteHarnesses, callerCount)
	for range callerCount {
		go func() {
			started.Done()
			<-release
			controllers <- owner.RemoteHarnesses()
		}()
	}
	started.Wait()
	close(release)

	first := <-controllers
	if first == nil {
		t.Fatal("the first caller received a nil controller")
	}
	for range callerCount - 1 {
		if controller := <-controllers; controller != first {
			t.Errorf("concurrent caller received %p, want %p", controller, first)
		}
	}
	if next := owner.RemoteHarnesses(); next != first {
		t.Errorf("a later caller received %p, want %p", next, first)
	}
	if other := (&Sidecar{}).RemoteHarnesses(); other == nil || other == first {
		t.Errorf("a separate owner received %p, first owner has %p", other, first)
	}

	owner.stateLock.Lock()
	wrappers := owner.computeWrappersWithLock()
	owner.stateLock.Unlock()
	if len(wrappers) != 1 || wrappers[0] != first {
		t.Errorf("owner teardown enumerated %v, want only %p", wrappers, first)
	}
}

// The controller and listener use the SDK's existing gomobile-safe types.
func TestRemoteHarnessesShellSignaturesAreGomobileSafe(t *testing.T) {
	for _, finding := range testComputeSignatureFindings(t, []string{"sidecar_remote_harnesses.go"}, map[string]string{"Sub": "interface"}) {
		t.Error(finding)
	}
}

// The controller and its fixture stay on the app build legs.
func TestRemoteHarnessesShellIsNativeOnly(t *testing.T) {
	for _, leg := range []struct {
		os      string
		arch    string
		tags    []string
		include bool
	}{
		{os: "android", arch: "arm64", tags: []string{"sdk_mobile_bind"}, include: true},
		{os: "ios", arch: "arm64", tags: []string{"sdk_mobile_bind", "ios"}, include: true},
		{os: "ios", arch: "arm64", tags: []string{"sdk_mobile_bind", "macos"}, include: true},
		{os: "ios", arch: "arm64", tags: []string{"sdk_mobile_bind", "ios", "ios_extension"}},
		{os: "ios", arch: "arm64", tags: []string{"sdk_mobile_bind", "macos", "ios_extension"}},
		{os: "darwin", arch: "arm64", include: true},
		{os: "linux", arch: "amd64", include: true},
		{os: "windows", arch: "amd64", include: true},
		{os: "js", arch: "wasm"},
	} {
		buildContext := build.Default
		buildContext.GOOS = leg.os
		buildContext.GOARCH = leg.arch
		buildContext.BuildTags = leg.tags
		for _, fileName := range []string{"sidecar.go", "sidecar_remote_harnesses.go", "sidecar_remote_harnesses_shell_test.go"} {
			included, err := buildContext.MatchFile(".", fileName)
			if err != nil {
				t.Fatal(err)
			}
			if included != leg.include {
				t.Errorf("%s included=%t for %s/%s %v, want %t", fileName, included, leg.os, leg.arch, leg.tags, leg.include)
			}
		}
	}
}
