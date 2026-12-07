//go:build !ios_extension && !js

package sdk

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

func requireSidecarComponentState(t *testing.T, local *Sidecar, name string, want string) {
	t.Helper()
	if got, err := local.GetComponentState(name); err != nil || got != want {
		t.Fatalf("%s state: got %q, %v, want %q", name, got, err, want)
	}
}

func TestSidecarComponentStateReportsPendingNativeSetup(t *testing.T) {
	world := newTestSidecarWorld(t)
	settings := DefaultSidecarSettings()
	settings.HostClass = SidecarHostClassAndroid
	settings.Components.Add(SidecarComponentMail)
	settings.Components.Add(SidecarComponentEvs)
	local := world.openWith(t, settings, &sidecarLocalOptions{})

	for _, name := range []string{"mail", "search"} {
		requireSidecarComponentState(t, local, name, `{"v":1,"state":"waiting","reason":"attachment_pending"}`)
	}
	if local.GetMail() != nil || local.GetSearch() != nil {
		t.Fatal("an unenrolled handle exposed a deferred component")
	}
}

func TestSidecarComponentStateTracksDeferredAttachment(t *testing.T) {
	world := newTestSidecarWorld(t)
	settings := DefaultSidecarSettings()
	settings.HostClass = SidecarHostClassAndroid
	settings.Components.Add(SidecarComponentMail)
	settings.Components.Add(SidecarComponentEvs)
	var canBuild atomic.Bool
	building := make(chan struct{})
	resume := make(chan struct{})
	var resumeOnce sync.Once
	resumeBuild := func() { resumeOnce.Do(func() { close(resume) }) }
	local := world.openWith(t, settings, &sidecarLocalOptions{
		componentFactories: map[string]sidecarComponentFactory{
			SidecarComponentMail: func(ctx context.Context, local *sidecar.Sidecar, settings *SidecarSettings) (sidecar.SidecarComponent, error) {
				if !canBuild.Load() {
					return nil, errSidecarComponentNotEnrolled
				}
				close(building)
				select {
				case <-resume:
					return sidecar.NewMailClient(&sidecar.MailClientArgs{Store: testEmptySidecarStore{}})
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			},
			SidecarComponentEvs: func(ctx context.Context, local *sidecar.Sidecar, settings *SidecarSettings) (sidecar.SidecarComponent, error) {
				if !canBuild.Load() {
					return nil, errSidecarComponentNotEnrolled
				}
				return testSearchEvsComponent(ctx, local, settings)
			},
		},
	})
	canBuild.Store(true)
	built := make(chan struct{})
	var waiting []string
	go func() {
		defer close(built)
		waiting = local.addDeferredComponents(local.Core())
	}()
	defer func() {
		resumeBuild()
		select {
		case <-built:
		case <-time.After(testSidecarTimeout):
			t.Error("the deferred component build did not end")
		}
	}()
	select {
	case <-building:
	case <-time.After(testSidecarTimeout):
		t.Fatal("the deferred component build did not start")
	}

	// The build temporarily takes the pending names off the queue. Reads still report them as waiting.
	read := make(chan error, 1)
	go func() {
		for _, name := range []string{"mail", "search"} {
			state, err := local.GetComponentState(name)
			if err != nil {
				read <- err
				return
			}
			if state != `{"v":1,"state":"waiting","reason":"attachment_pending"}` {
				read <- errors.New("a component in a running build was not waiting")
				return
			}
		}
		read <- nil
	}()
	select {
	case err := <-read:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(testSidecarTimeout):
		t.Fatal("a snapshot waited for the deferred build")
	}
	resumeBuild()
	select {
	case <-built:
	case <-time.After(testSidecarTimeout):
		t.Fatal("the deferred components did not attach")
	}
	if len(waiting) != 0 || local.GetMail() == nil || local.GetSearch() == nil {
		t.Fatalf("the SDK did not attach both components: %v still waiting", waiting)
	}
	for _, name := range []string{"mail", "search"} {
		requireSidecarComponentState(t, local, name, `{"v":1,"state":"attached"}`)
	}
	local.Close()
	for _, name := range []string{"mail", "search"} {
		requireSidecarComponentState(t, local, name, `{"v":1,"state":"refused","reason":"closed"}`)
	}
}

func TestSidecarComponentStateChecksConfiguredCapability(t *testing.T) {
	world := newTestSidecarWorld(t)
	settings := DefaultSidecarSettings()
	settings.HostClass = SidecarHostClassAndroid
	settings.Components.Add(SidecarComponentMail)
	local := world.openWith(t, settings, &sidecarLocalOptions{
		componentFactories: map[string]sidecarComponentFactory{
			SidecarComponentMail: func(ctx context.Context, local *sidecar.Sidecar, settings *SidecarSettings) (sidecar.SidecarComponent, error) {
				return &testSidecarComponent{name: SidecarComponentMail, closed: make(chan struct{})}, nil
			},
		},
	})

	requireSidecarComponentState(t, local, "mail", `{"v":1,"state":"refused","reason":"component_unavailable"}`)
	requireSidecarComponentState(t, local, "search", `{"v":1,"state":"refused","reason":"not_configured"}`)
	requireSidecarComponentState(t, local, "unknown", `{"v":1,"state":"refused","reason":"unsupported_component"}`)
	if local.GetMail() != nil || local.GetSearch() != nil {
		t.Fatal("the SDK exposed an unavailable component")
	}
}

func TestSidecarComponentStateRefusesMissingFactory(t *testing.T) {
	world := newTestSidecarWorld(t)
	settings := DefaultSidecarSettings()
	settings.HostClass = SidecarHostClassAndroid
	local := world.openWith(t, settings, &sidecarLocalOptions{
		componentFactories: map[string]sidecarComponentFactory{SidecarComponentEvs: nil},
	})
	requireSidecarComponentState(t, local, "search", `{"v":1,"state":"refused","reason":"not_built"}`)
}

func TestSidecarComponentStateRefusesRemoteWithoutDial(t *testing.T) {
	var dials atomic.Int32
	remote, err := newSidecarRemote(t.Context(), nil, DefaultSidecarSettings(), &sidecarRemoteOptions{
		noStatusPoll: true,
		dial: func(context.Context) (sidecarControlChannel, error) {
			dials.Add(1)
			return nil, errors.New("unexpected daemon read")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(remote.Close)
	for _, name := range []string{"mail", "search"} {
		requireSidecarComponentState(t, remote, name, `{"v":1,"state":"refused","reason":"remote_unavailable"}`)
	}
	if dials.Load() != 0 {
		t.Fatal("the snapshot dialed the daemon")
	}
}
