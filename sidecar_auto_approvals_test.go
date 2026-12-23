//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// TestAutoApprovalsNativeBackend verifies the wrapper reaches the local core and declines bare calls.
func TestAutoApprovalsNativeBackend(t *testing.T) {
	approvals := (&Sidecar{}).AutoApprovals()
	if data, err := approvals.Settings(); data != "" || !errors.Is(err, ErrSidecarComputeNotBuilt) {
		t.Fatalf("unavailable settings: %q, %v", data, err)
	}
	if err := approvals.SetSettings(`{"mode":"ask"}`); !errors.Is(err, ErrSidecarComputeNotBuilt) {
		t.Fatalf("unavailable mode write: %v", err)
	}
	if data, err := approvals.History(); data != "" || !errors.Is(err, ErrSidecarComputeNotBuilt) {
		t.Fatalf("unavailable history: %q, %v", data, err)
	}

	owner := newTestSidecarWorld(t).open(t)
	approvals = owner.AutoApprovals()
	if err := approvals.SetSettings(`{"mode":"ask","mode":"auto"}`); !errors.Is(err, sidecar.ErrHarnessConfigEdit) {
		t.Fatalf("a local write with two modes: %v", err)
	}
	if err := approvals.SetSettings(`{"mode":"ask"}`); !errors.Is(err, sidecar.ErrHarnessConfigUnavailable) {
		t.Fatalf("a local write before enrollment: %v", err)
	}
	if data, err := approvals.History(); data != "" || err == nil {
		t.Fatalf("a local history before enrollment: %q, %v", data, err)
	}
	owner.Close()
	if data, err := approvals.History(); data != "" || !errors.Is(err, sidecar.ErrSidecarClosed) {
		t.Fatalf("a retained wrapper history after close: %q, %v", data, err)
	}
	if data, err := approvals.Settings(); data != "" || !errors.Is(err, sidecar.ErrSidecarClosed) {
		t.Fatalf("a retained wrapper read after close: %q, %v", data, err)
	}
	if err := approvals.SetSettings(`{"mode":"ask"}`); !errors.Is(err, sidecar.ErrSidecarClosed) {
		t.Fatalf("a retained wrapper write after close: %v", err)
	}
}

// TestAutoApprovalsRemoteBackend verifies remote mode reads through approvals.settings unconfirmed and writes through
// approvals.mode as the person's confirmed act, on the paired network, refusing a malformed switch before any call.
func TestAutoApprovalsRemoteBackend(t *testing.T) {
	settings := &sidecar.SafetyApprovalSettings{Preference: "ask", DisclosureVersion: 2, Acknowledged: true}
	history := &sidecar.SafetyHistory{Items: []*sidecar.SafetyHistoryItem{}, Complete: true}
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodApprovalsSettings: settings,
		sidecarControlMethodApprovalsHistory:  history,
		sidecarControlMethodApprovalsMode:     settings,
	})
	approvals := (&Sidecar{remote: daemon}).AutoApprovals()
	data, err := approvals.Settings()
	if err != nil || data != `{"mode":"ask","disclosure_version":2,"acknowledged":true}` {
		t.Fatalf("the remote settings: %q, %v", data, err)
	}
	for _, malformed := range []string{`{"mode":"ask","mode":"auto"}`, `{"mode":"sometimes"}`, `{}`, `{"mode":"ask","kinds":{}}`, `[]`} {
		if err := approvals.SetSettings(malformed); !errors.Is(err, sidecar.ErrHarnessConfigEdit) {
			t.Fatalf("a remote write of %s: %v", malformed, err)
		}
	}
	if err := approvals.SetSettings(`{"mode":"auto"}`); err != nil {
		t.Fatal(err)
	}
	if data, err := approvals.History(); err != nil || data != `{"items":[],"complete":true}` {
		t.Fatalf("the remote history: %q, %v", data, err)
	}
	calls := daemon.taken()
	if len(calls) != 3 {
		t.Fatalf("the remote backend sent %d calls", len(calls))
	}
	read, write := calls[0], calls[1]
	if listed := calls[2]; listed.method != sidecarControlMethodApprovalsHistory || listed.confirmed ||
		string(listed.params) != `{"network":"the paired network"}` {
		t.Fatalf("the history read sent %s %s confirmed %t", listed.method, listed.params, listed.confirmed)
	}
	if read.method != sidecarControlMethodApprovalsSettings || read.confirmed || string(read.params) != `{"network":"the paired network"}` {
		t.Fatalf("the read sent %s %s confirmed %t", read.method, read.params, read.confirmed)
	}
	params := &sidecarControlApprovalsModeParams{}
	if write.method != sidecarControlMethodApprovalsMode || !write.confirmed || json.Unmarshal(write.params, params) != nil ||
		params.Network != "the paired network" || params.Mode != "auto" {
		t.Fatalf("the write sent %s %s confirmed %t", write.method, write.params, write.confirmed)
	}

	refusing := newTestComputeDaemon(nil)
	approvals = (&Sidecar{remote: refusing}).AutoApprovals()
	var controlErr *sidecarControlError
	if data, err := approvals.Settings(); data != "" || !errors.As(err, &controlErr) {
		t.Fatalf("a daemon without the method answered %q, %v", data, err)
	}
	if err := approvals.SetSettings(`{"mode":"ask"}`); !errors.As(err, &controlErr) {
		t.Fatalf("a daemon without the mode method answered %v", err)
	}
}

// A control channel for the production remote backend: pairing to one network, and approvals.settings answered by
// the test.
type testAutoApprovalsChannel struct {
	networkId *Id
	settings  func(context.Context) (any, error)
	calls     atomic.Int64
	// The backend serializes calls, re-pairing to the same network included.
	generation int64
}

func (self *testAutoApprovalsChannel) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	self.calls.Add(1)
	encoded, err := json.Marshal(params)
	if err != nil {
		return err
	}
	var reply any
	switch method {
	case sidecarControlMethodPair:
		if confirmed || string(encoded) != `{"child_jwt":"synthetic approval settings pairing"}` {
			return errors.New("the pairing sent unexpected parameters")
		}
		self.generation += 1
		reply = &sidecarControlPairReply{NetworkId: self.networkId, Generation: self.generation}
	case sidecarControlMethodApprovalsSettings:
		if confirmed || string(encoded) != `{"network":"`+self.networkId.String()+`"}` {
			return errors.New("the approval settings read did not name the pairing without confirmation")
		}
		reply, err = self.settings(ctx)
		if err != nil {
			return err
		}
	default:
		return fmt.Errorf("unexpected control method %s", method)
	}
	encoded, err = json.Marshal(reply)
	if err != nil {
		return err
	}
	return json.Unmarshal(encoded, result)
}

func (self *testAutoApprovalsChannel) close() {}

// A remote Sidecar on the test's control channel, with no read of its own.
func openTestAutoApprovalsRemote(t *testing.T, channel *testAutoApprovalsChannel) (*Sidecar, *sidecarRemoteBackend) {
	t.Helper()
	owner, err := newSidecarRemote(t.Context(), nil, DefaultSidecarSettings(), &sidecarRemoteOptions{
		dial:         func(context.Context) (sidecarControlChannel, error) { return channel, nil },
		noStatusPoll: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testingCloseAndJoin(t, "remote approval settings", owner) })
	return owner, owner.remote.(*sidecarRemoteBackend)
}

// TestAutoApprovalsReadsPairedRemoteSettings verifies the remote read needs an explicit pairing even where a status
// names the network, keeps the daemon's overview and its refusal, refuses an answer that leaves out the switch, the
// disclosure version or the acknowledgment, and sends nothing once the owner closed.
func TestAutoApprovalsReadsPairedRemoteSettings(t *testing.T) {
	allows, today := true, 3
	var reply any = &sidecar.SafetyApprovalSettings{Preference: "ask", DisclosureVersion: 7, Acknowledged: true}
	var refusal error
	channel := &testAutoApprovalsChannel{
		networkId: newId([16]byte(sidecar.NewId())),
		settings:  func(context.Context) (any, error) { return reply, refusal },
	}
	owner, backend := openTestAutoApprovalsRemote(t, channel)
	approvals := owner.AutoApprovals()
	backend.applyStatusAt(&sidecarControlStatus{Networks: []sidecarControlNetworkStatus{{
		NetworkId: channel.networkId, State: sidecarRemoteStateOnline, Generation: 1,
	}}}, false, false, backend.revision())
	if data, err := approvals.Settings(); data != "" || !errors.Is(err, errSidecarAutoApprovalsUnpaired) || channel.calls.Load() != 0 {
		t.Fatalf("settings before pairing answered %q, %v after %d control calls", data, err, channel.calls.Load())
	}
	if _, err := backend.pair(t.Context(), "synthetic approval settings pairing", ""); err != nil {
		t.Fatal(err)
	}
	if data, err := approvals.Settings(); err != nil || data != `{"mode":"ask","disclosure_version":7,"acknowledged":true}` {
		t.Fatalf("the paired settings answered %q, %v", data, err)
	}
	reply = &sidecar.SafetyApprovalOverview{
		SafetyApprovalSettings: sidecar.SafetyApprovalSettings{Preference: "auto", DisclosureVersion: 7, Acknowledged: true},
		NetworkAllows:          &allows, TodayCount: &today, Summary: "The check decides tainted approvals.",
	}
	if data, err := approvals.Settings(); err != nil || data != `{"mode":"auto","disclosure_version":7,"acknowledged":true,`+
		`"network_allows":true,"today_count":3,"summary":"The check decides tainted approvals."}` {
		t.Fatalf("the paired overview answered %q, %v", data, err)
	}
	refusal = &sidecarControlError{Code: sidecarControlCodeMethodNotFound, Message: "the daemon has no approval settings method"}
	if data, err := approvals.Settings(); data != "" || !errors.Is(err, refusal) {
		t.Fatalf("the daemon's refusal answered %q, %v", data, err)
	}
	refusal = nil
	for _, incomplete := range []json.RawMessage{
		json.RawMessage(`null`),
		json.RawMessage(`{}`),
		json.RawMessage(`{"mode":"auto","disclosure_version":7}`),
		json.RawMessage(`{"mode":"auto","disclosure_version":7,"acknowledged":null}`),
		json.RawMessage(`{"mode":"unknown","disclosure_version":7,"acknowledged":true}`),
		json.RawMessage(`{"disclosure_version":7,"acknowledged":true}`),
		json.RawMessage(`{"mode":"auto","disclosure_version":0,"acknowledged":true}`),
		json.RawMessage(`{"mode":"auto","acknowledged":true,"network_allows":true}`),
	} {
		reply = incomplete
		if data, err := approvals.Settings(); data != "" || !errors.Is(err, errSidecarAutoApprovalsIncomplete) {
			t.Fatalf("an incomplete daemon answer %s became settings %q, %v", incomplete, data, err)
		}
	}
	reply = &sidecar.SafetyApprovalSettings{Preference: "auto", DisclosureVersion: 7, Acknowledged: false}
	if data, err := approvals.Settings(); err != nil || data != `{"mode":"auto","disclosure_version":7,"acknowledged":false}` {
		t.Fatalf("the explicit lack of acknowledgment answered %q, %v", data, err)
	}
	calls := channel.calls.Load()
	owner.Close()
	if data, err := approvals.Settings(); data != "" || !errors.Is(err, sidecar.ErrSidecarClosed) || channel.calls.Load() != calls {
		t.Fatalf("a closed read answered %q, %v after %d control calls", data, err, channel.calls.Load())
	}
}

// TestAutoApprovalsRequiresPairingAfterLogout verifies a network the backend still follows after a logout reads again
// only once a pairing binds it anew.
func TestAutoApprovalsRequiresPairingAfterLogout(t *testing.T) {
	channel := &testAutoApprovalsChannel{
		networkId: newId([16]byte(sidecar.NewId())),
		settings: func(context.Context) (any, error) {
			return &sidecar.SafetyApprovalSettings{Preference: "ask", DisclosureVersion: 7, Acknowledged: true}, nil
		},
	}
	owner, backend := openTestAutoApprovalsRemote(t, channel)
	approvals := owner.AutoApprovals()
	if _, err := backend.pair(t.Context(), "synthetic approval settings pairing", ""); err != nil {
		t.Fatal(err)
	}
	taken, _ := backend.takeEvent(&sidecarControlEvent{
		Kind: sidecarControlEventKindState, State: sidecarRemoteStateUnenrolled, LoggedOut: true,
		NetworkId: channel.networkId, Generation: 1,
	})
	if !taken || backend.network() != channel.networkId.String() {
		t.Fatal("the backend did not observe a logout in the same paired network")
	}
	if data, err := approvals.Settings(); data != "" || !errors.Is(err, errSidecarAutoApprovalsUnpaired) || channel.calls.Load() != 1 {
		t.Fatalf("settings after logout answered %q, %v after %d control calls", data, err, channel.calls.Load())
	}
	if _, err := backend.pair(t.Context(), "synthetic approval settings pairing", ""); err != nil {
		t.Fatal(err)
	}
	if data, err := approvals.Settings(); err != nil || data != `{"mode":"ask","disclosure_version":7,"acknowledged":true}` || channel.calls.Load() != 3 {
		t.Fatalf("settings after re-pairing answered %q, %v after %d control calls", data, err, channel.calls.Load())
	}
}

// TestAutoApprovalsDiscardsHeldRemoteReply verifies a valid reply held across an observed change of the paired
// identity (a logout, a newer generation, another sidecar_id) or the owner's close never reaches the app.
func TestAutoApprovalsDiscardsHeldRemoteReply(t *testing.T) {
	const pending = string(sidecar.SidecarEventApprovalPending)
	for _, current := range []struct {
		name            string
		event           *sidecarControlEvent
		revisionChanges bool
		want            error
	}{
		{
			name:            "paired logout",
			event:           &sidecarControlEvent{Kind: sidecarControlEventKindState, State: sidecarRemoteStateUnenrolled, LoggedOut: true, Generation: 1},
			revisionChanges: true,
			want:            errSidecarAutoApprovalsScopeChanged,
		},
		{
			name:  "generation advanced in an approval event",
			event: &sidecarControlEvent{Kind: pending, Generation: 2},
			want:  errSidecarAutoApprovalsScopeChanged,
		},
		{
			name:  "origin changed in an approval event",
			event: &sidecarControlEvent{Kind: pending, Generation: 1, OriginSidecarId: newId([16]byte(sidecar.NewId()))},
			want:  errSidecarAutoApprovalsScopeChanged,
		},
		{name: "owner close", want: sidecar.ErrSidecarClosed},
	} {
		entered := make(chan context.Context, 1)
		release := make(chan struct{})
		releaseReply := sync.OnceFunc(func() { close(release) })
		channel := &testAutoApprovalsChannel{
			networkId: newId([16]byte(sidecar.NewId())),
			settings: func(ctx context.Context) (any, error) {
				entered <- ctx
				<-release
				return &sidecar.SafetyApprovalSettings{Preference: "auto", DisclosureVersion: 1}, nil
			},
		}
		owner, backend := openTestAutoApprovalsRemote(t, channel)
		t.Cleanup(releaseReply)
		if _, err := backend.pair(t.Context(), "synthetic approval settings pairing", ""); err != nil {
			t.Fatal(err)
		}
		if taken, _ := backend.takeEvent(&sidecarControlEvent{
			Kind: pending, NetworkId: channel.networkId, Generation: 1, OriginSidecarId: newId([16]byte(sidecar.NewId())),
		}); !taken {
			t.Fatal("the backend did not observe the paired Sidecar's first event")
		}
		approvals := owner.AutoApprovals()
		type answer struct {
			data string
			err  error
		}
		result := make(chan answer, 1)
		go func() {
			data, err := approvals.Settings()
			result <- answer{data: data, err: err}
		}()
		var callCtx context.Context
		select {
		case callCtx = <-entered:
		case <-time.After(testSidecarTimeout):
			t.Fatalf("%s: the settings call did not reach the daemon", current.name)
		}
		var closed chan struct{}
		if current.event == nil {
			closed = make(chan struct{})
			go func() {
				owner.Close()
				close(closed)
			}()
			select {
			case <-callCtx.Done():
			case <-time.After(testSidecarTimeout):
				t.Fatal("closing the owner did not cancel the settings call")
			}
		} else {
			revision := backend.revision()
			current.event.NetworkId = channel.networkId
			taken, _ := backend.takeEvent(current.event)
			if !taken || backend.network() != channel.networkId.String() || (backend.revision() != revision) != current.revisionChanges {
				t.Fatalf("%s did not produce the expected observation on the same network", current.name)
			}
		}
		releaseReply()
		select {
		case got := <-result:
			if got.data != "" || !errors.Is(got.err, current.want) {
				t.Errorf("%s exposed %q, %v", current.name, got.data, got.err)
			}
		case <-time.After(testSidecarTimeout):
			t.Fatalf("%s: the held reply did not return", current.name)
		}
		if closed != nil {
			select {
			case <-closed:
			case <-time.After(testSidecarTimeout):
				t.Fatal("owner close did not finish after releasing the reply")
			}
		}
	}
}
