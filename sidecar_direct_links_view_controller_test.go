//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// A network whose switch the test turns.
type testDirectLinksSource struct {
	stateLock sync.Mutex
	links     sidecar.DirectLinksStatus
	readErr   error
	setErr    error
	sets      []bool
	changed   func()
}

func (self *testDirectLinksSource) current() bool { return true }

func (self *testDirectLinksSource) status(ctx context.Context) (*sidecar.DirectLinksStatus, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.readErr != nil {
		return nil, self.readErr
	}
	links := self.links
	return &links, nil
}

func (self *testDirectLinksSource) set(ctx context.Context, on bool) error {
	time.Sleep(time.Second)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.sets = append(self.sets, on)
	if self.setErr != nil {
		return self.setErr
	}
	self.links.On = on
	return nil
}

func (self *testDirectLinksSource) listen(changed func()) Sub {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.changed = changed
	return newSub(func() {})
}

func (self *testDirectLinksSource) move(move func(source *testDirectLinksSource)) {
	self.stateLock.Lock()
	move(self)
	changed := self.changed
	self.stateLock.Unlock()
	changed()
}

// The switch stands as the network's, turns at a tap and at another device's, takes one tap at a time, and goes back
// with a reason when the save fails.
func TestDirectLinksSwitch(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testDirectLinksSource{links: sidecar.DirectLinksStatus{On: true, MayChange: true}}
		vc := newSidecarDirectLinksViewController(ownerCtx, source, defaultSidecarViewSettings())
		defer vc.Close()
		if snapshot := vc.GetSnapshot(); snapshot.Read.State != SidecarReadLoading || snapshot.CanChange || snapshot.IsFixed {
			t.Errorf("before the first read: %+v", snapshot)
		}
		vc.Start()
		sidecarViewSettle()
		if snapshot := vc.GetSnapshot(); snapshot.Read.State != SidecarReadContent || !snapshot.On || !snapshot.CanChange || snapshot.IsFixed {
			t.Errorf("a new network: %+v", snapshot)
		}

		vc.SetOn(true)
		vc.SetOn(false)
		vc.SetOn(true)
		time.Sleep(500 * time.Millisecond)
		if snapshot := vc.GetSnapshot(); snapshot.On || !snapshot.Saving || snapshot.CanChange {
			t.Errorf("on its way: %+v", snapshot)
		}
		sidecarViewSettle()
		if snapshot := vc.GetSnapshot(); snapshot.On || snapshot.Saving || !snapshot.CanChange || snapshot.ErrorId != "" {
			t.Errorf("turned off: %+v", snapshot)
		}
		connect.AssertEqual(t, []bool{false}, source.sets)

		source.move(func(source *testDirectLinksSource) { source.links.On = true })
		sidecarViewSettle()
		if !vc.GetSnapshot().On {
			t.Error("another device's change isn't shown")
		}

		for _, failure := range []struct {
			err error
			id  string
		}{
			{err: errSidecarRemoteOffline, id: SidecarDirectLinksErrorOffline},
			{err: sidecar.ErrServiceSettingsSigner, id: SidecarDirectLinksErrorRole},
			{err: errors.New("no"), id: SidecarDirectLinksErrorFailed},
		} {
			source.move(func(source *testDirectLinksSource) { source.setErr = failure.err })
			vc.SetOn(false)
			sidecarViewSettle()
			if snapshot := vc.GetSnapshot(); !snapshot.On || snapshot.Saving || snapshot.ErrorId != failure.id {
				t.Errorf("%v: %+v", failure.err, snapshot)
			}
		}
	})
}

// A member sees how the switch stands and turns nothing; a device with no settings of its network has no row.
func TestDirectLinksSwitchOfAMember(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testDirectLinksSource{links: sidecar.DirectLinksStatus{On: true}}
		vc := newSidecarDirectLinksViewController(ownerCtx, source, defaultSidecarViewSettings())
		defer vc.Close()
		vc.Start()
		sidecarViewSettle()
		vc.SetOn(false)
		sidecarViewSettle()
		if snapshot := vc.GetSnapshot(); !snapshot.On || snapshot.CanChange || !snapshot.IsFixed || len(source.sets) != 0 {
			t.Errorf("a member's: %+v, saved %v", snapshot, source.sets)
		}
		source.move(func(source *testDirectLinksSource) {
			source.readErr = sidecarDirectLinksReadError(sidecar.ErrSidecarActNoAuthority)
		})
		sidecarViewSettle()
		if snapshot := vc.GetSnapshot(); snapshot.Read.State != SidecarReadUnavailable || snapshot.CanChange || snapshot.IsFixed {
			t.Errorf("a device that is still joining: %+v", snapshot)
		}
	})
}
