//go:build !ios_extension && !js && !sidecar_http

package sdk

import (
	"context"
	"encoding/json"
	"github.com/urnetwork/sidecar"
	"testing"
	"time"
)

// A confirmed control that can retire the account during the call.
type testPairedRosterChannel struct {
	t       *testing.T
	network string
	member  string
	calls   int
	change  func()
}

// Expect no dial, management, command or live-list capability.
func (self *testPairedRosterChannel) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	p := params.(*sidecar.HarnessRemoteParams)
	if !confirmed || method != sidecar.HarnessDaemonMethodRemote || p.Network != self.network || p.Operation != "list" || p.Harness != "" || p.View != "" {
		self.t.Fatal("wrong control scope")
	}
	if self.member != "" {
		var body map[string]string
		if json.Unmarshal(p.Body, &body) != nil || len(body) != 1 || body["expected_member_id"] != self.member {
			self.t.Fatal("missing account check")
		}
	} else if len(p.Body) != 0 {
		self.t.Fatal("unexpected arguments")
	}
	self.calls++
	if self.change != nil {
		self.change()
	}
	result.(*sidecar.HarnessRemoteReply).List = &sidecar.RemoteHarnessList{Harnesses: []*sidecar.RemoteHarnessListEntry{}, NotBuilt: []string{}}
	return nil
}

// This fake channel owns no resources.
func (self *testPairedRosterChannel) close() {}

// One synthetic enrolled pairing. Reconnecting through dial is forbidden.
func testPairedRemoteHarnesses(t *testing.T) (*SidecarRemoteHarnesses, *sidecarRemoteBackend, *testPairedRosterChannel) {
	t.Helper()
	b := newSidecarRemoteBackend(t.Context(), func(context.Context) (sidecarControlChannel, error) {
		t.Fatal("reconnected after losing the confirmed control")
		return nil, sidecar.ErrHarnessRpcRefused
	}, defaultSidecarRemoteSettings(), nil, nil)
	t.Cleanup(b.close)
	b.networkId = NewId()
	b.status = sidecarRemoteStatus{state: sidecarRemoteStateOnline, sidecarId: NewId(), generation: 4}
	b.generationFloor = 4
	channel := &testPairedRosterChannel{t: t, network: b.networkId.String()}
	b.channel = channel
	b.channelEpoch = 1
	return newSidecarRemoteHarnesses(&sidecarComputeArgs{ctx: t.Context(), remote: b}), b, channel
}

// Matching current account only. Losing membership in flight discards
// the entire response, even though the channel returns complete rows.
func TestRemoteHarnessesPairedList(t *testing.T) {
	owner, b, channel := testPairedRemoteHarnesses(t)
	if got, err := owner.List(); err != nil || got != `{"harnesses":[],"not_built":[]}` {
		t.Fatalf("current roster %q: %v", got, err)
	}
	channel.member = sidecar.NewId().String()
	if got, err := owner.ListForMember(channel.member); err != nil || got == "" {
		t.Fatal("missing account")
	}
	channel.change = func() {
		b.stateLock.Lock()
		defer b.stateLock.Unlock()
		b.status.sidecarId = nil
		b.identityRevision++
	}
	if got, err := owner.ListForMember(channel.member); err == nil || got != "" {
		t.Fatal("returned after account change")
	}
	if got, err := owner.ListForMember(channel.member); err == nil || got != "" || channel.calls != 3 {
		t.Fatal("dispatched after logout")
	}
}

// A subscriber neither polls a new connection nor sends held rows
// after an account change. The supplied clock advances one interval.
func TestRemoteHarnessesPairedListener(t *testing.T) {
	owner, b, channel := testPairedRemoteHarnesses(t)
	channel.member = sidecar.NewId().String()
	view, err := owner.pairedRoster(channel.member)
	if err != nil {
		t.Fatal(err)
	}
	listener := &testRemoteHarnessMemberSnapshot{}
	ticks := 0
	view.watch(t.Context(), listener, func(delay time.Duration) <-chan time.Time {
		ticks++
		if delay != sidecar.DefaultSshSettings().RemoteHarnessProbeInterval || ticks > 2 {
			t.Fatal("unbounded observation")
		}
		if ticks == 2 {
			if listener.last.Load() == nil || channel.calls != 1 {
				t.Fatal("missing first observation")
			}
			b.callLock.Lock()
			b.channelEpoch++
			b.callLock.Unlock()
		}
		c := make(chan time.Time)
		close(c)
		return c
	})
	if ticks != 2 || channel.calls != 1 || listener.last.Load() == nil || *listener.last.Load() != testRemoteHarnessesRefused {
		t.Fatal("leaked stale observation")
	}
}
