//go:build !ios_extension && !sidecar_http && !js && !ios && !android

package sdk

// The person's readable copy over ur daemon: each call as the daemon takes it, and its replies as the page has them.

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

type testTakeoutDaemon struct {
	source    *sidecarTakeoutCoreSource
	stateLock sync.Mutex
	// "<method> <confirmed> <params>" each, the params without the network
	calls   []string
	reply   *sidecar.DaemonTakeoutReply
	refused *sidecar.DaemonRpcError
}

func openTestTakeoutDaemon(t *testing.T) *testTakeoutDaemon {
	t.Helper()
	self := &testTakeoutDaemon{}
	socketPath := testRemoteSocketPath(t)
	fake := newTestRemoteDaemon(t, socketPath)
	fake.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		method, ok := strings.CutPrefix(request.Method, "takeout.")
		if !ok {
			return nil, nil, false
		}
		params := map[string]any{}
		if err := json.Unmarshal(request.Params, &params); err != nil {
			t.Error(err)
		}
		delete(params, "network")
		text, _ := json.Marshal(params)
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.calls = append(self.calls, fmt.Sprintf("%s %t %s", method, request.UrConfirmed, text))
		if self.refused != nil {
			return nil, self.refused, true
		}
		return self.reply, nil, true
	}
	fake.start()
	owner, _, _ := openTestRemoteSidecar(t, socketPath)
	self.source = &sidecarTakeoutCoreSource{owner: owner, settings: defaultSidecarTakeoutSourceSettings()}
	return self
}

// What the daemon answers from now on.
func (self *testTakeoutDaemon) answers(reply *sidecar.DaemonTakeoutReply, refused *sidecar.DaemonRpcError) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.reply, self.refused = reply, refused
}

func (self *testTakeoutDaemon) asked(t *testing.T, call string) {
	t.Helper()
	self.stateLock.Lock()
	calls := self.calls
	self.calls = nil
	self.stateLock.Unlock()
	connect.AssertEqual(t, calls, []string{call})
}

// What reads alone goes without the person's yes, and everything that acts with it. The unlock and the word are the
// daemon's to ask for.
func TestSidecarTakeoutOverTheDaemon(t *testing.T) {
	daemon := openTestTakeoutDaemon(t)
	source, ctx := daemon.source, t.Context()
	if host := source.host(); host.appUnlocks || host.partByteCount != 0 || host.noLogins {
		t.Errorf("the host is %+v", host)
	}
	daemon.answers(&sidecar.DaemonTakeoutReply{
		Takeout: &sidecar.TakeoutStanding{State: sidecar.TakeoutRunning, Copy: &sidecar.TakeoutCopy{PlaceId: "/disk", DoneByteCount: 3}},
		Room:    &sidecar.TakeoutRoom{NeedByteCount: 5, FreeByteCount: 4},
	}, nil)
	standing, err := source.standing(ctx)
	if err != nil || standing.State != sidecar.TakeoutRunning || standing.Copy == nil || standing.Copy.PlaceId != "/disk" || !source.busy.Load() {
		t.Fatalf("it stands %+v, %v", standing, err)
	}
	daemon.asked(t, "status false {}")
	room, err := source.room(ctx, &sidecarTakeoutAsk{place: "/disk", logins: true})
	if err != nil || room.Fits() || room.NeedByteCount != 5 {
		t.Fatalf("the room is %+v, %v", room, err)
	}
	daemon.asked(t, `room true {"dir":"/disk","logins":true}`)
	for call, act := range map[string]func() error{
		"measure false {}": func() error { return source.measure(ctx) },
		`start true {"dir":"/disk","logins":true}`: func() error {
			return source.begin(ctx, &sidecarTakeoutAsk{place: "/disk", placeName: "Disk", logins: true})
		},
		`start true {"dir":"/disk","word":"takeout"}`: func() error {
			return source.begin(ctx, &sidecarTakeoutAsk{place: "/disk", word: "takeout"})
		},
		"go_on true {}":               func() error { return source.goOn(ctx, &sidecarTakeoutAsk{}) },
		`go_on true {"dir":"/again"}`: func() error { return source.goOn(ctx, &sidecarTakeoutAsk{place: "/again"}) },
		"cancel true {}":              func() error { return source.cancel(ctx) },
		"clear_stopped true {}":       func() error { return source.clearStopped(ctx) },
		"clear_done true {}":          func() error { return source.clearDone(ctx) },
	} {
		if err := act(); err != nil {
			t.Errorf("%s: %v", call, err)
		}
		daemon.asked(t, call)
	}
}

// A refusal is told by its own reason: the computer's for an unlock that didn't come, and a word to type is no failure.
func TestSidecarTakeoutRefusedByTheDaemon(t *testing.T) {
	daemon := openTestTakeoutDaemon(t)
	source, ctx := daemon.source, t.Context()
	stands := &sidecar.TakeoutStanding{State: sidecar.TakeoutReady}
	for _, test := range []struct {
		refusal sidecar.TakeoutProblem
		reason  sidecar.PersonUnlockReason
		want    string
	}{
		{refusal: sidecar.TakeoutProblemBusy, want: SidecarTakeoutErrorBusy},
		{refusal: sidecar.TakeoutProblemUnlock, want: SidecarTakeoutErrorUnlock},
		{refusal: sidecar.TakeoutProblemUnlock, reason: sidecar.PersonUnlockDeclined, want: SidecarUnlockDeclined},
		{refusal: sidecar.TakeoutProblemUnlock, reason: "a later one", want: SidecarUnlockFailed},
		{refusal: "a later one", want: SidecarTakeoutErrorFailed},
	} {
		daemon.answers(&sidecar.DaemonTakeoutReply{Takeout: stands, Refusal: test.refusal, UnlockReason: test.reason}, nil)
		if err := source.begin(ctx, &sidecarTakeoutAsk{place: "/disk"}); err == nil || sidecarTakeoutErrorOf(err) != test.want {
			t.Errorf("%s %s is %v, want %q", test.refusal, test.reason, err, test.want)
		}
	}
	daemon.answers(&sidecar.DaemonTakeoutReply{Takeout: stands, Refusal: sidecar.TakeoutProblemWord}, nil)
	if err := source.begin(ctx, &sidecarTakeoutAsk{place: "/disk"}); !errors.Is(err, errSidecarTakeoutAsksWord) {
		t.Errorf("a word is asked for with %v", err)
	}

	// a daemon that is older has none
	daemon.answers(nil, &sidecar.DaemonRpcError{Code: sidecarControlCodeMethodNotFound, Message: "no such method"})
	var readError *sidecarReadError
	if _, err := source.standing(ctx); !errors.As(err, &readError) || readError.state != SidecarReadUnavailable {
		t.Errorf("an older daemon: %v", err)
	}
}
