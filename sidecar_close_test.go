//go:build !ios_extension && !js

// Hold a real local teardown at a component barrier and reopen through the SDK's normal constructor.

package sdk

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"github.com/urnetwork/sidecar"
)

type testSidecarClosingComponent struct {
	closing chan struct{}
	release chan struct{}
}

func (self *testSidecarClosingComponent) Name() string {
	return "sdk-close-barrier"
}

func (self *testSidecarClosingComponent) Attach(env *sidecar.SidecarEnv) error {
	return nil
}

func (self *testSidecarClosingComponent) Close() {
	close(self.closing)
	<-self.release
}

func holdTestSidecarClose(t *testing.T, local *Sidecar) (<-chan struct{}, func()) {
	t.Helper()
	component := &testSidecarClosingComponent{closing: make(chan struct{}), release: make(chan struct{})}
	if _, err := local.Core().AddComponent(component); err != nil {
		t.Fatal(err)
	}
	release := sync.OnceFunc(func() { close(component.release) })
	t.Cleanup(release)
	return component.closing, release
}

func awaitTestSidecarCloseValue[T any](t *testing.T, values <-chan T) T {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
	defer cancel()
	select {
	case value := <-values:
		return value
	case <-ctx.Done():
		t.Fatal("the close or reopen did not advance")
		var value T
		return value
	}
}

func TestSidecarCloseCallbackAndReopenWaitForTeardown(t *testing.T) {
	world := newTestSidecarWorld(t)
	local := world.open(t)
	closing, release := holdTestSidecarClose(t, local)
	callback, completed := testSidecarResultCallback()
	local.CloseWithCallback(callback)
	awaitTestSidecarCloseValue(t, closing)
	again, repeated := testSidecarResultCallback()
	local.CloseWithCallback(again)

	// Different path strings still refer to the same on-disk directory.
	alias := world.stateDir + string(filepath.Separator) + "."
	if runtime.GOOS != "windows" {
		alias = filepath.Join(t.TempDir(), "alias")
		if err := os.Symlink(world.stateDir, alias); err != nil {
			t.Fatal(err)
		}
	}
	settings := DefaultSidecarSettings()
	settings.StateDir = alias
	settings.StateDirCloseWaitMillis = testSidecarTimeout.Milliseconds()
	waiting := make(chan struct{})
	type openResult struct {
		local *Sidecar
		err   error
	}
	opened := make(chan openResult, 1)
	go func() {
		local, err := newTestSidecarLocal(t.Context(), world.space, world.keyStore, nil, settings, &sidecarLocalOptions{
			stateDirWaiting: sync.OnceFunc(func() { close(waiting) }),
		})
		opened <- openResult{local: local, err: err}
	}()
	awaitTestSidecarCloseValue(t, waiting)
	select {
	case <-opened:
		t.Fatal("reopen completed while the first core was closing")
	case <-completed:
		t.Fatal("the first callback fired before teardown")
	case <-repeated:
		t.Fatal("the repeated close fired before teardown")
	default:
	}
	release()
	result := awaitTestSidecarCloseValue(t, opened)
	if result.err != nil {
		t.Fatal(result.err)
	}
	t.Cleanup(func() { world.close(t, result.local) })
	for _, result := range []<-chan *SidecarResult{completed, repeated} {
		if answer := awaitTestSidecarCloseValue(t, result); !answer.Ok {
			t.Fatalf("close answered %+v", answer)
		}
		select {
		case <-result:
			t.Fatal("a close callback answered twice")
		default:
		}
	}
}

func TestSidecarReopenReturnsRetryCodeAtCloseWaitBound(t *testing.T) {
	world := newTestSidecarWorld(t)
	local := world.open(t)
	closing, release := holdTestSidecarClose(t, local)
	local.Close()
	awaitTestSidecarCloseValue(t, closing)
	settings := DefaultSidecarSettings()
	settings.StateDir = world.stateDir
	settings.StateDirCloseWaitMillis = 1
	opened, err := NewSidecarLocal(world.space, world.keyStore, nil, settings)
	if opened != nil || err == nil || err.Error() != SidecarCodeStateDirBusy {
		t.Fatalf("expected the reopen retry code, got %v", err)
	}
	select {
	case <-local.closeDone:
		t.Fatal("teardown passed the barrier")
	default:
	}
	release()
	awaitTestSidecarCloseValue(t, local.closeDone)
	world.open(t)
}

func TestSidecarFailedStartupReleasesStateDirectory(t *testing.T) {
	world := newTestSidecarWorld(t)
	settings := DefaultSidecarSettings()
	settings.StateDir = world.stateDir
	settings.Components.Add(SidecarComponentMail)
	startFailure := errors.New("the test component could not start")
	local, err := newTestSidecarLocal(t.Context(), world.space, world.keyStore, nil, settings, &sidecarLocalOptions{
		componentFactories: map[string]sidecarComponentFactory{
			SidecarComponentMail: func(ctx context.Context, core *sidecar.Sidecar, settings *SidecarSettings) (sidecar.SidecarComponent, error) {
				return nil, startFailure
			},
		},
	})
	if local != nil || !errors.Is(err, startFailure) {
		t.Fatalf("the failed startup: %v", err)
	}
	world.open(t)
}
