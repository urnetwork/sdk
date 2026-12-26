package sdk

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The order the extender statuses are handed over in. The space's watch, the
// always use extenders switch, the gossip mode and a reset each tell the
// listeners, on threads of their own, and an app shows the last status it was
// told until the next one. So the last one told is the newest.

// A space whose next status can be held while it is built, once it has read the
// always use extenders setting and before any listener is called.
type heldExtenderStatusSpace struct {
	networkSpace *NetworkSpace
	// whether the next status built waits for release
	hold atomic.Bool
	// closed once it waits
	held    chan struct{}
	release chan struct{}
}

func newHeldExtenderStatusSpace(t *testing.T) *heldExtenderStatusSpace {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	space := &heldExtenderStatusSpace{
		held:    make(chan struct{}),
		release: make(chan struct{}),
	}
	settings := connect.DefaultExtenderDirectorySettings()
	settings.Log = connect.NewNoopLogger()
	// the status reads the directory's clock for its count of events. A
	// directory without a store reads it for nobody else
	settings.Now = func() time.Time {
		if space.hold.CompareAndSwap(true, false) {
			close(space.held)
			<-space.release
		}
		return time.Now()
	}
	directory := connect.NewExtenderDirectory(ctx, settings)
	t.Cleanup(directory.Close)
	strategySettings := connect.DefaultClientStrategySettings()
	strategySettings.Log = connect.NewNoopLogger()
	clientStrategy := connect.NewClientStrategy(ctx, strategySettings)
	t.Cleanup(clientStrategy.Close)
	space.networkSpace = &NetworkSpace{
		ctx:                           ctx,
		clientStrategy:                clientStrategy,
		extenderDirectory:             directory,
		extenderNodeMonitor:           connect.NewMonitor(),
		extenderStatusChangeListeners: connect.NewCallbackList[ExtenderStatusChangeListener](),
	}
	return space
}

// Has another thread tell the listeners, and returns once it holds the status it
// is building. The channel closes when its call returned.
func (self *heldExtenderStatusSpace) tellHeld() chan struct{} {
	self.hold.Store(true)
	done := make(chan struct{})
	go func() {
		defer close(done)
		self.networkSpace.extenderStatusChanged()
	}()
	<-self.held
	return done
}

// As the switch does: the setting, then its notice.
func (self *heldExtenderStatusSpace) setAlwaysUseExtenders(alwaysUseExtenders bool) {
	self.networkSpace.clientStrategy.SetAlwaysUseExtenders(alwaysUseExtenders)
	self.networkSpace.extenderStatusChanged()
}

// The switch is turned on while the space builds a status that still says off:
// the last status told says on.
func TestExtenderStatusLastToldIsTheNewest(t *testing.T) {
	space := newHeldExtenderStatusSpace(t)
	// told on both threads; the test reads it when both are done
	told := make(chan bool, 16)
	sub := space.networkSpace.AddExtenderStatusChangeListener(extenderStatusChangeListenerFunc(func(status *ExtenderStatus) {
		told <- status.AlwaysUseExtenders
	}))
	defer sub.Close()

	done := space.tellHeld()
	space.setAlwaysUseExtenders(true)
	close(space.release)
	<-done

	close(told)
	alwaysUseExtenders := []bool{}
	for value := range told {
		alwaysUseExtenders = append(alwaysUseExtenders, value)
	}
	if len(alwaysUseExtenders) == 0 || !alwaysUseExtenders[len(alwaysUseExtenders)-1] {
		t.Fatalf("the switch is on, and the statuses told say %v", alwaysUseExtenders)
	}
}

// A listener that turns the switch on while it is told the status: nothing
// waits for itself, and every listener, whichever is called first, is told last
// that the switch is on.
func TestExtenderStatusListenerCausesTheNextStatus(t *testing.T) {
	space := newHeldExtenderStatusSpace(t)
	toldByListener := [3][]bool{}
	for i := range toldByListener {
		sub := space.networkSpace.AddExtenderStatusChangeListener(extenderStatusChangeListenerFunc(func(status *ExtenderStatus) {
			toldByListener[i] = append(toldByListener[i], status.AlwaysUseExtenders)
			if i == 1 && !status.AlwaysUseExtenders {
				space.setAlwaysUseExtenders(true)
			}
		}))
		defer sub.Close()
	}

	space.networkSpace.extenderStatusChanged()

	for i, told := range toldByListener {
		if !slices.Equal(told, []bool{false, true}) {
			t.Errorf("listener %d was told %v, expected off and then on", i, told)
		}
	}
}

// A listener closed while a status is built is not told it, and the next change
// is told as ever.
func TestExtenderStatusListenerClosedDuringABuildIsNotTold(t *testing.T) {
	space := newHeldExtenderStatusSpace(t)
	closedToldCount, openToldCount := 0, 0
	closedSub := space.networkSpace.AddExtenderStatusChangeListener(extenderStatusChangeListenerFunc(func(status *ExtenderStatus) {
		closedToldCount += 1
	}))
	openSub := space.networkSpace.AddExtenderStatusChangeListener(extenderStatusChangeListenerFunc(func(status *ExtenderStatus) {
		openToldCount += 1
	}))
	defer openSub.Close()

	done := space.tellHeld()
	closedSub.Close()
	close(space.release)
	<-done
	if closedToldCount != 0 || openToldCount != 1 {
		t.Fatalf("the closed listener was told %d times and the open one %d, expected 0 and 1", closedToldCount, openToldCount)
	}
	space.networkSpace.extenderStatusChanged()
	if closedToldCount != 0 || openToldCount != 2 {
		t.Fatalf("after one more change the closed listener was told %d times and the open one %d, expected 0 and 2", closedToldCount, openToldCount)
	}
}

// A listener that panics keeps neither the other listeners nor the next status
// from being told.
func TestExtenderStatusToldAfterAPanic(t *testing.T) {
	space := newHeldExtenderStatusSpace(t)
	toldCount := 0
	panickingSub := space.networkSpace.AddExtenderStatusChangeListener(extenderStatusChangeListenerFunc(func(status *ExtenderStatus) {
		panic("a listener's own failure")
	}))
	defer panickingSub.Close()
	sub := space.networkSpace.AddExtenderStatusChangeListener(extenderStatusChangeListenerFunc(func(status *ExtenderStatus) {
		toldCount += 1
	}))
	defer sub.Close()
	for expected := 1; expected <= 3; expected += 1 {
		space.networkSpace.extenderStatusChanged()
		if toldCount != expected {
			t.Fatalf("told %d times after %d changes", toldCount, expected)
		}
	}
}
