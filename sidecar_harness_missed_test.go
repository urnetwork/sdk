//go:build !ios_extension && !js && !sidecar_http

package sdk

// sidecar_harness_missed_test.go -- a managed harness whose view ended because it
// missed events is managed again by itself, and an app is told of nothing but a
// connection that was away.

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// A daemon that manages one harness, whose views can end of what they missed.
type testMissedHarness struct {
	sidecarBackend
	lock  sync.Mutex
	rows  []sidecar.HarnessManageAgent
	views map[string]bool
	// of the next calls, how many are refused
	refusedManageCount int
	refusedWatchCount  int
	watches            []sidecar.HarnessWatchOptions
	manageCount        int
	permitCount        int
}

func (self *testMissedHarness) network() string { return "example" }

func (self *testMissedHarness) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	self.lock.Lock()
	defer self.lock.Unlock()
	p, reply := params.(*sidecar.HarnessRemoteParams), result.(*sidecar.HarnessRemoteReply)
	missed, isHeld := self.views[p.View]
	switch {
	case p.Operation == "unmanage":
		delete(self.views, p.View)
		return nil
	case p.View != "" && !isHeld:
		return &sidecarControlError{Message: sidecar.ErrHarnessRpcRefused.Error()}
	case missed:
		return &sidecarControlError{Message: sidecar.ErrHarnessRemoteMissed.Error()}
	}
	switch p.Operation {
	case sidecar.HarnessRemotePermit:
		self.permitCount += 1
	case "manage":
		self.manageCount += 1
		if 0 < self.refusedManageCount {
			self.refusedManageCount -= 1
			return &sidecarControlError{Message: sidecar.ErrHarnessRpcRefused.Error()}
		}
		reply.View, reply.Agents = p.View, slices.Clone(self.rows)
		if p.View == "" {
			reply.View = sidecar.NewId().String()
			self.views[reply.View] = false
		}
	case "watch":
		options := sidecar.HarnessWatchOptions{}
		if err := json.Unmarshal(p.Body, &options); err != nil {
			return err
		}
		self.watches = append(self.watches, options)
		if 0 < self.refusedWatchCount {
			self.refusedWatchCount -= 1
			return &sidecarControlError{Message: sidecar.ErrHarnessRpcRefused.Error()}
		}
	}
	return nil
}

func (self *testMissedHarness) set(change func()) {
	self.lock.Lock()
	defer self.lock.Unlock()
	change()
}

func (self *testMissedHarness) miss() {
	self.set(func() {
		for handle := range self.views {
			self.views[handle] = true
		}
	})
}

func TestSidecarHarnessManagesAgainAfterMissedEvents(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		row := func() sidecar.HarnessManageAgent {
			return sidecar.HarnessManageAgent{Id: sidecar.NewId(), Run: sidecar.NewId()}
		}
		stays, closes := row(), row()
		backend := &testMissedHarness{rows: []sidecar.HarnessManageAgent{stays, closes}, views: map[string]bool{}}
		harness := newSidecarHarnessOver(&sidecarComputeArgs{ctx: ownerCtx, remote: backend}, nil, &sidecarHarnessHost{}, nil)
		listener := newSidecarHarnessTestListener()
		defer harness.AddListener(listener).Close()
		// the states an app is told of since the last look
		states := func() []string {
			sidecarTestPass(time.Minute)
			told := []string{}
			for {
				select {
				case eventJson := <-listener.events:
					var event struct{ Type, State string }
					if json.Unmarshal([]byte(eventJson), &event) == nil && event.Type == "attach_status" {
						told = append(told, event.State)
					}
				default:
					return told
				}
			}
		}
		const target = "enclave:studio"
		if err := harness.Manage(target); err != nil {
			t.Fatal(err)
		}
		options, _ := json.Marshal(map[string]any{"level": "status", "agents": []string{stays.Id.String(), closes.Id.String()},
			"from": map[string]uint64{stays.Id.String(): 7}})
		if err := harness.Watch(target, string(options)); err != nil {
			t.Fatal(err)
		}
		if told := states(); !slices.Equal(told, []string{"attached"}) {
			t.Fatalf("managed: %q", told)
		}

		// the device doesn't answer at first, and one agent closed meanwhile
		backend.set(func() {
			backend.rows = backend.rows[:1]
			backend.refusedManageCount = 3
		})
		backend.miss()
		if told := states(); !slices.Equal(told, []string{"reconnecting", "attached"}) {
			t.Fatalf("after missed events: %q", told)
		}
		backend.set(func() {
			want := sidecar.HarnessWatchOptions{Agents: []string{stays.Id.String()}, Level: "status"}
			if last := backend.watches[len(backend.watches)-1]; len(backend.watches) != 2 || !slices.Equal(last.Agents, want.Agents) || last.Level != want.Level || len(last.From) != 0 {
				t.Errorf("watched %+v", backend.watches)
			}
			if len(backend.views) != 1 || backend.manageCount != 5 {
				t.Errorf("%d views, managed %d times", len(backend.views), backend.manageCount)
			}
		})
		if err := harness.Prompt(stays.Id.String(), "go on"); err != nil {
			t.Fatal(err)
		}
		if harness.Prompt(closes.Id.String(), "go on") == nil {
			t.Fatal("an agent that closed took a prompt")
		}

		// the connection is lost once more as it watches
		backend.set(func() { backend.refusedWatchCount = 1 })
		backend.miss()
		if told := states(); len(told) == 0 || told[len(told)-1] != "attached" || slices.Contains(told, "detached") {
			t.Fatalf("after a second loss: %q", told)
		}
		backend.set(func() {
			if len(backend.watches) != 4 || len(backend.views) != 1 {
				t.Errorf("%d watches, %d views", len(backend.watches), len(backend.views))
			}
		})

		// an app that lets go of the harness meanwhile has let go of it
		backend.set(func() { backend.refusedManageCount = 1 << 20 })
		backend.miss()
		states()
		harness.Unmanage(target)
		backend.set(func() { backend.refusedManageCount = 0 })
		if told := states(); !slices.Equal(told, []string{"detached"}) {
			t.Fatalf("let go of: %q", told)
		}
		backend.set(func() {
			if len(backend.views) != 0 {
				t.Errorf("%d views are left", len(backend.views))
			}
		})
	})
}

// Over ur daemon a device is opened again by the person alone, since that can ask them for this computer's unlock.
func TestSidecarHarnessLeavesADeviceAfterMissedEvents(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		row := sidecar.HarnessManageAgent{Id: sidecar.NewId(), Run: sidecar.NewId()}
		backend := &testMissedHarness{rows: []sidecar.HarnessManageAgent{row}, views: map[string]bool{}}
		harness := newSidecarHarnessOver(&sidecarComputeArgs{ctx: ownerCtx, remote: backend}, nil, &sidecarHarnessHost{}, nil)
		device, memberId := sidecarSessionHolderDevice+sidecar.NewId().String(), sidecar.NewId().String()
		for round := 1; round <= 2; round += 1 {
			if err := harness.ManageForMember(memberId, device); err != nil {
				t.Fatal(err)
			}
			if err := harness.Watch(device, "{}"); err != nil {
				t.Fatal(err)
			}
			if err := harness.Prompt(row.Id.String(), "go on"); err != nil {
				t.Fatal(err)
			}
			backend.miss()
			sidecarTestPass(time.Minute)
			backend.set(func() {
				if backend.permitCount != round || backend.manageCount != round {
					t.Errorf("round %d: asked %d times, managed %d times", round, backend.permitCount, backend.manageCount)
				}
			})
			if harness.Prompt(row.Id.String(), "late") == nil {
				t.Error("a prompt after the view ended")
			}
		}
	})
}
