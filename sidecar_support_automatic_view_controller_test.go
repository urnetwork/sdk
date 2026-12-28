//go:build !ios_extension && !js

package sdk

// The switch for automatic failure reports, over a source a test answers for.

import (
	"context"
	"errors"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The grant of a person. Used one act at a time.
type testSupportAutomatic struct {
	view   sidecar.SupportAutoView
	err    error
	setErr error
	sets   []bool
}

func (self *testSupportAutomatic) current() bool { return true }

func (self *testSupportAutomatic) automatic() (*sidecar.SupportAutoView, error) {
	view := self.view
	return &view, self.err
}

func (self *testSupportAutomatic) setAutomatic(on bool) (*sidecar.SupportAutoView, error) {
	self.sets = append(self.sets, on)
	if self.setErr != nil {
		return nil, self.setErr
	}
	self.view.On, self.view.ExpiresMillis = on, 0
	if on {
		self.view.ExpiresMillis = 7000
	}
	return self.automatic()
}

func TestSupportAutomaticReportsAreThePersonsSwitch(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := &testSupportAutomatic{view: sidecar.SupportAutoView{Network: true, DefaultDays: 7}}
		view := newSidecarSupportAutomaticViewController(ctx, source, defaultSidecarViewSettings())
		if snapshot := view.GetSnapshot(); snapshot.Shown || snapshot.CanSet {
			t.Fatalf("before it is read: %+v", snapshot)
		}
		shows := func(want SidecarSupportAutomaticSnapshot) {
			t.Helper()
			sidecarViewSettle()
			snapshot := *view.GetSnapshot()
			snapshot.Version = 0
			connect.AssertEqual(t, snapshot, want)
		}
		view.Start()
		off := SidecarSupportAutomaticSnapshot{Shown: true, DayCount: 7, CanSet: true}
		shows(off)
		view.Set(false)
		view.Set(true)
		view.Set(true)
		on := SidecarSupportAutomaticSnapshot{Shown: true, On: true, UntilMillis: 7000, DayCount: 7, CanSet: true}
		shows(on)
		connect.AssertEqual(t, source.sets, []bool{true})

		// one that wasn't kept says so, and shows what holds
		source.setErr = errors.New("no")
		view.Set(false)
		on.Failed = true
		shows(on)
		source.setErr = nil
		view.Set(false)
		shows(off)
	})
}

// The policy lets nobody turn it on, and never keeps it on.
func TestSupportAutomaticReportsUnderThePolicy(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := &testSupportAutomatic{view: sidecar.SupportAutoView{DefaultDays: 7}}
		view := newSidecarSupportAutomaticViewController(ctx, source, defaultSidecarViewSettings())
		view.Start()
		sidecarViewSettle()
		view.Set(true)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); !snapshot.NetworkOff || snapshot.CanSet || len(source.sets) != 0 {
			t.Fatalf("kept off: %+v after %v", snapshot, source.sets)
		}
		source.view.On, source.view.ExpiresMillis = true, 7000
		view.Stop()
		view.Start()
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); !snapshot.On || !snapshot.CanSet {
			t.Fatalf("still on: %+v", snapshot)
		}
		view.Set(false)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.On || snapshot.CanSet {
			t.Fatalf("turned off: %+v", snapshot)
		}
	})
}

// A device that keeps no such grant draws no switch, rather than one that is off.
func TestSupportAutomaticReportsThatCantBeRead(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := &testSupportAutomatic{err: errors.New("no store")}
		view := newSidecarSupportAutomaticViewController(ctx, source, defaultSidecarViewSettings())
		view.Start()
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Shown || snapshot.CanSet || snapshot.On {
			t.Fatalf("it shows %+v", snapshot)
		}
	})
}
