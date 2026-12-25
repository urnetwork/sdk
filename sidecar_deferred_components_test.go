//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// A panic in the work that follows the identity ends that work alone: the app runs on, its sidecar keeps the identity,
// and it closes in time.
func TestEnrolledSidecarOutlivesAPanicInItsDeferredWork(t *testing.T) {
	panicked := make(chan struct{})
	local := newTestEnrolledSidecarWith(t, func() {
		defer close(panicked)
		panic(errors.New("a synthetic panic"))
	})
	select {
	case <-panicked:
	case <-time.After(testSidecarTimeout):
		t.Fatal("the work that follows the identity never ran")
	}
	if local.Core().Identity() == nil {
		t.Error("the sidecar lost its identity")
	}
	ctx, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
	defer cancel()
	if err := local.CloseAndWait(ctx); err != nil {
		t.Errorf("close: %v", err)
	}
}

// A component that panics as the core attaches it.
type testPanickingSidecarComponent struct {
	testSidecarComponent
}

func (self *testPanickingSidecarComponent) Name() string {
	panic(errors.New("a synthetic panic"))
}

// A component that panics as the core attaches it is closed and waits on, as one that refuses does: the ones after it
// are built in the same pass, and the next pass builds it.
func TestDeferredComponentsOutliveAPanicInAttachingOne(t *testing.T) {
	world := newTestSidecarWorld(t)
	settings := DefaultSidecarSettings()
	settings.HostClass = SidecarHostClassAndroid
	settings.Components.Add(SidecarComponentMail)
	settings.Components.Add(SidecarComponentEvs)
	panicking := &testPanickingSidecarComponent{testSidecarComponent: testSidecarComponent{name: SidecarComponentMail, closed: make(chan struct{})}}
	var canBuild, panicked atomic.Bool
	local := world.openWith(t, settings, &sidecarLocalOptions{componentFactories: map[string]sidecarComponentFactory{
		SidecarComponentMail: func(ctx context.Context, local *sidecar.Sidecar, settings *SidecarSettings) (sidecar.SidecarComponent, error) {
			if !canBuild.Load() {
				return nil, errSidecarComponentNotEnrolled
			}
			if panicked.CompareAndSwap(false, true) {
				return panicking, nil
			}
			return &testSidecarComponent{name: SidecarComponentMail, closed: make(chan struct{})}, nil
		},
		SidecarComponentEvs: func(ctx context.Context, local *sidecar.Sidecar, settings *SidecarSettings) (sidecar.SidecarComponent, error) {
			if !canBuild.Load() {
				return nil, errSidecarComponentNotEnrolled
			}
			return &testSidecarComponent{name: SidecarComponentEvs, closed: make(chan struct{})}, nil
		},
	}})
	canBuild.Store(true)
	if waiting := local.addDeferredComponents(local.Core()); !slices.Equal(waiting, []string{SidecarComponentMail}) {
		t.Errorf("after the panic %v wait", waiting)
	}
	if local.component(SidecarComponentEvs) == nil || local.component(SidecarComponentMail) != nil {
		t.Error("the component after the one that panicked was not built")
	}
	select {
	case <-panicking.closed:
	default:
		t.Error("the component that panicked was not closed")
	}
	if waiting := local.addDeferredComponents(local.Core()); len(waiting) != 0 || local.component(SidecarComponentMail) == nil {
		t.Errorf("after the next pass %v wait", waiting)
	}
}

// A component that panics as the core attaches it, and again as it is closed for that.
type testClosePanickingSidecarComponent struct {
	testPanickingSidecarComponent
}

func (self *testClosePanickingSidecarComponent) Close() {
	panic(errors.New("a second synthetic panic"))
}

// A component whose close panics after its attachment did is refused like any other: the pass goes on to the ones after
// it, and the next pass builds it.
func TestDeferredComponentsOutliveAPanicInClosingOne(t *testing.T) {
	world := newTestSidecarWorld(t)
	settings := DefaultSidecarSettings()
	settings.HostClass = SidecarHostClassAndroid
	settings.Components.Add(SidecarComponentMail)
	settings.Components.Add(SidecarComponentEvs)
	var canBuild, panicked atomic.Bool
	local := world.openWith(t, settings, &sidecarLocalOptions{componentFactories: map[string]sidecarComponentFactory{
		SidecarComponentMail: func(ctx context.Context, local *sidecar.Sidecar, settings *SidecarSettings) (sidecar.SidecarComponent, error) {
			if !canBuild.Load() {
				return nil, errSidecarComponentNotEnrolled
			}
			if panicked.CompareAndSwap(false, true) {
				return &testClosePanickingSidecarComponent{}, nil
			}
			return &testSidecarComponent{name: SidecarComponentMail, closed: make(chan struct{})}, nil
		},
		SidecarComponentEvs: func(ctx context.Context, local *sidecar.Sidecar, settings *SidecarSettings) (sidecar.SidecarComponent, error) {
			if !canBuild.Load() {
				return nil, errSidecarComponentNotEnrolled
			}
			return &testSidecarComponent{name: SidecarComponentEvs, closed: make(chan struct{})}, nil
		},
	}})
	canBuild.Store(true)
	pass := func() (waiting []string, err error) {
		err = traceWithError(func() error {
			waiting = local.addDeferredComponents(local.Core())
			return nil
		})
		return waiting, err
	}
	if waiting, err := pass(); err != nil || !slices.Equal(waiting, []string{SidecarComponentMail}) || local.component(SidecarComponentEvs) == nil {
		t.Errorf("after the panics %v wait, the pass ended with %v, and the component after stands: %t", waiting, err, local.component(SidecarComponentEvs) != nil)
	}
	if waiting, err := pass(); err != nil || len(waiting) != 0 || local.component(SidecarComponentMail) == nil {
		t.Errorf("after the next pass %v wait, and it ended with %v", waiting, err)
	}
}
