//go:build !ios_extension && !js

package sdk

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/sidecar"
)

func requireSidecarComponentState(t *testing.T, local *Sidecar, name string, want string) {
	t.Helper()
	if got, err := local.GetComponentState(name); err != nil || got != want {
		t.Fatalf("%s state: got %q, %v, want %q", name, got, err, want)
	}
}

// A components listener that runs a function, for the tests that hold or count its calls.
type testFuncComponentsListener func()

func (self testFuncComponentsListener) OnComponentsChanged() {
	self()
}

// An app's components listener: each call reads both snapshots back from inside the call, as an app re-reads them.
type testSnapshotComponentsListener struct {
	local *Sidecar
	// the mail and search snapshots of each call, in order
	reads chan [2]string
	// the calls whose read reads could not hold, never waited for
	droppedCount atomic.Int32
}

func (self *testSnapshotComponentsListener) OnComponentsChanged() {
	mail, mailErr := self.local.GetComponentState("mail")
	search, searchErr := self.local.GetComponentState("search")
	if mailErr != nil || searchErr != nil {
		mail, search = "error", "error"
	}
	select {
	case self.reads <- [2]string{mail, search}:
	default:
		self.droppedCount.Add(1)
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

// The app's listener hears a deferred attachment after it is published, reads it back from inside the call while the
// next component is still being attached, and hears the last attachment; a removed listener hears nothing, and Close
// ends delivery.
func TestSidecarComponentsListenerHearsDeferredAttachment(t *testing.T) {
	world := newTestSidecarWorld(t)
	settings := DefaultSidecarSettings()
	settings.HostClass = SidecarHostClassAndroid
	settings.Components.Add(SidecarComponentMail)
	settings.Components.Add(SidecarComponentEvs)
	var canBuild atomic.Bool
	mailBuilding := make(chan struct{})
	resumeMail := make(chan struct{})
	var resumeMailOnce sync.Once
	resumeMailBuild := func() { resumeMailOnce.Do(func() { close(resumeMail) }) }
	searchBuilding := make(chan struct{})
	resumeSearch := make(chan struct{})
	var resumeSearchOnce sync.Once
	resumeSearchBuild := func() { resumeSearchOnce.Do(func() { close(resumeSearch) }) }
	local := world.openWith(t, settings, &sidecarLocalOptions{
		componentFactories: map[string]sidecarComponentFactory{
			SidecarComponentMail: func(ctx context.Context, local *sidecar.Sidecar, settings *SidecarSettings) (sidecar.SidecarComponent, error) {
				if !canBuild.Load() {
					return nil, errSidecarComponentNotEnrolled
				}
				close(mailBuilding)
				select {
				case <-resumeMail:
					return sidecar.NewMailClient(&sidecar.MailClientArgs{Store: testEmptySidecarStore{}})
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			},
			SidecarComponentEvs: func(ctx context.Context, local *sidecar.Sidecar, settings *SidecarSettings) (sidecar.SidecarComponent, error) {
				if !canBuild.Load() {
					return nil, errSidecarComponentNotEnrolled
				}
				close(searchBuilding)
				select {
				case <-resumeSearch:
					return testSearchEvsComponent(ctx, local, settings)
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			},
		},
	})

	// the app's order: the listener first, then the snapshot
	listener := &testSnapshotComponentsListener{local: local, reads: make(chan [2]string, 8)}
	sub := local.AddComponentsListener(listener)
	defer sub.Close()
	var removedCount atomic.Int32
	local.AddComponentsListener(testFuncComponentsListener(func() { removedCount.Add(1) })).Close()
	waiting := `{"v":1,"state":"waiting","reason":"attachment_pending"}`
	attached := `{"v":1,"state":"attached"}`
	for _, name := range []string{"mail", "search"} {
		requireSidecarComponentState(t, local, name, waiting)
	}

	canBuild.Store(true)
	built := make(chan struct{})
	go func() {
		defer close(built)
		local.addDeferredComponents(local.Core())
	}()
	defer func() {
		resumeMailBuild()
		resumeSearchBuild()
		select {
		case <-built:
		case <-time.After(testSidecarTimeout):
			t.Error("the deferred component build did not end")
		}
	}()
	awaitRead := func(want [2]string) {
		t.Helper()
		select {
		case read := <-listener.reads:
			if read != want {
				t.Fatalf("the listener read %v, want %v", read, want)
			}
		case <-time.After(testSidecarTimeout):
			t.Fatalf("the listener was not told of %v", want)
		}
	}
	select {
	case <-mailBuilding:
	case <-time.After(testSidecarTimeout):
		t.Fatal("the mail build did not start")
	}
	resumeMailBuild()
	select {
	case <-searchBuilding:
	case <-time.After(testSidecarTimeout):
		t.Fatal("the search build did not start")
	}
	// mail is published and told while search's build still holds the deferred build open
	awaitRead([2]string{attached, waiting})
	resumeSearchBuild()
	select {
	case <-built:
	case <-time.After(testSidecarTimeout):
		t.Fatal("the deferred components did not attach")
	}
	awaitRead([2]string{attached, attached})
	if local.GetMail() == nil || local.GetSearch() == nil {
		t.Fatal("a component the listener heard of did not wrap")
	}
	if 0 < removedCount.Load() || 0 < listener.droppedCount.Load() {
		t.Fatalf("a removed listener heard %d changes, and %d reads were dropped", removedCount.Load(), listener.droppedCount.Load())
	}

	local.Close()
	select {
	case <-local.componentsNotify.done:
	case <-time.After(testSidecarTimeout):
		t.Fatal("the components delivery outlived Close")
	}
	// one change each, and none at Close
	select {
	case read := <-listener.reads:
		t.Fatalf("the listener heard an extra change: %v", read)
	default:
	}
	requireSidecarComponentState(t, local, "mail", `{"v":1,"state":"refused","reason":"closed"}`)
	local.AddComponentsListener(testFuncComponentsListener(func() { removedCount.Add(1) })).Close()
}

// Offers made while a call runs are told in one more round. Close ends delivery at once, even with a call in flight,
// and a change still waiting is then never told.
func TestSidecarComponentsNotifyCoalescesAndEndsAtClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		notify := newSidecarComponentsNotify(context.Background())
		var callCount atomic.Int32
		firstGate := make(chan struct{})
		thirdGate := make(chan struct{})
		notify.add(testFuncComponentsListener(func() {
			switch callCount.Add(1) {
			case 1:
				<-firstGate
			case 3:
				<-thirdGate
			}
		}))

		notify.offer()
		synctest.Wait()
		if callCount.Load() != 1 {
			t.Fatalf("one offer made %d calls", callCount.Load())
		}
		for range 3 {
			notify.offer()
		}
		synctest.Wait()
		close(firstGate)
		synctest.Wait()
		if callCount.Load() != 2 {
			t.Fatalf("three offers during a call made %d more calls, want 1", callCount.Load()-1)
		}

		notify.offer()
		synctest.Wait()
		if callCount.Load() != 3 {
			t.Fatalf("an offer between calls made %d calls in all, want 3", callCount.Load())
		}
		notify.offer()
		notify.close()
		close(thirdGate)
		synctest.Wait()
		select {
		case <-notify.done:
		default:
			t.Fatal("the delivery did not end at close")
		}
		if callCount.Load() != 3 {
			t.Fatalf("a change waiting at close was told: %d calls", callCount.Load())
		}
	})
}

// A listener that panics loses its own call, never the delivery or another listener, and one that removes itself from
// inside its call hears nothing after.
func TestSidecarComponentsNotifySurvivesListenerFaults(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		notify := newSidecarComponentsNotify(context.Background())
		defer notify.close()
		var toldCount, selfRemovedCount atomic.Int32
		notify.add(testFuncComponentsListener(func() { panic("a listener's own fault") }))
		var removeSelf func()
		removeSelf = notify.add(testFuncComponentsListener(func() {
			selfRemovedCount.Add(1)
			removeSelf()
		}))
		notify.add(testFuncComponentsListener(func() { toldCount.Add(1) }))

		for want := int32(1); want <= 2; want += 1 {
			notify.offer()
			synctest.Wait()
			if toldCount.Load() != want {
				t.Fatalf("after %d offers the listener after a panicking one heard %d", want, toldCount.Load())
			}
		}
		if selfRemovedCount.Load() != 1 {
			t.Fatalf("a listener that removed itself heard %d changes", selfRemovedCount.Load())
		}
	})
}

// No notify, no listener: an answer whose Close is safe, twice, and no dial on the remote backend.
func TestSidecarComponentsListenerInertWithoutNotify(t *testing.T) {
	never := testFuncComponentsListener(func() { t.Error("an inert registration called its listener") })
	for _, local := range []*Sidecar{nil, {}} {
		sub := local.AddComponentsListener(never)
		sub.Close()
		sub.Close()
	}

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
	if remote.componentsNotify != nil {
		t.Fatal("the remote backend delivers components changes it never has")
	}
	remote.AddComponentsListener(never).Close()
	if dials.Load() != 0 {
		t.Fatal("adding a listener dialed the daemon")
	}

	local := newTestSidecarWorld(t).open(t)
	sub := local.AddComponentsListener(nil)
	sub.Close()
	sub.Close()
	live := local.AddComponentsListener(never)
	live.Close()
	live.Close()
	if 0 < len(local.componentsNotify.listeners.Get()) {
		t.Fatal("a closed registration stayed")
	}
}
