//go:build !ios_extension && !sidecar_http && !js

// The native remote harness list: an enrolled SDK Sidecar reading its member's signed roster from entry to answer, and
// the refusals before any read.

package sdk

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// The list a member with no other device answers, in a team: it starts with an
// access policy, which keeps a member's devices apart.
const testRemoteHarnessesEmptyList = `{"harnesses":[],"not_built":["enclaves","probe","reach","agents"],"devices_denied_by":"access_policy"}`

// The answer a member other than the enrolled one gets.
const testRemoteHarnessesRefused = `{"refusal":{"code":"refused"}}`

// Reads until the answer is not a refusal, as readTestTeamEnrolled does: a capture takes no lock another call holds at
// that instant and refuses instead, so a reader asks again.
func readTestRemoteHarnesses(t *testing.T, ctx context.Context, controller *SidecarRemoteHarnesses, expectedMemberId string) (string, error) {
	t.Helper()
	for attempt := 1; ; attempt++ {
		var answer string
		var err error
		if expectedMemberId == "" {
			answer, err = controller.List()
		} else {
			answer, err = controller.ListForMember(expectedMemberId)
		}
		if err != nil || answer != testRemoteHarnessesRefused || attempt == testTeamEnrolledReadAttempts {
			return answer, err
		}
		select {
		case <-ctx.Done():
			return answer, err
		case <-time.After(testTeamEnrolledReadPause):
		}
	}
}

// The first path: an enrolled Owner's SDK Sidecar answers its member's roster from the verified native config (this
// first Owner has no other device), refuses another member, and answers closed once the Sidecar closes.
func TestSidecarRemoteHarnessesListForMemberReadsTheEnrolledRoster(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	owner := newTestTeamEnrolledOwner(t, ctx, nil)
	controller := owner.local.RemoteHarnesses()

	answer, err := readTestRemoteHarnesses(t, ctx, controller, owner.memberId.String())
	if err != nil || answer != testRemoteHarnessesEmptyList {
		t.Fatalf("the enrolled member's list = %s, %v, want %s", answer, err, testRemoteHarnessesEmptyList)
	}
	if answer, err := controller.ListForMember(sidecar.NewId().String()); err != nil || answer != testRemoteHarnessesRefused {
		t.Fatalf("another member's list = %s, %v", answer, err)
	}
	for _, malformed := range []string{"", "not an id", (sidecar.Id{}).String()} {
		if answer, err := controller.ListForMember(malformed); answer != "" || !errors.Is(err, errSidecarRemoteHarnessesRequest) {
			t.Errorf("ListForMember(%q) = %q, %v", malformed, answer, err)
		}
	}
	if output, err := readTestRemoteHarnesses(t, ctx, controller, ""); err != nil || output != testRemoteHarnessesEmptyList {
		t.Errorf("current member's native List = %q, %v", output, err)
	}

	owner.local.Close()
	if answer, err := controller.ListForMember(owner.memberId.String()); answer != "" || !errors.Is(err, sidecar.ErrSidecarClosed) {
		t.Fatalf("the closed Sidecar's list = %q, %v", answer, err)
	}
}

// A daemon-backed Sidecar sends nothing for a list, and one with no backend answers an error rather than a list.
func TestSidecarRemoteHarnessesListForMemberRefusesWithoutACore(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	backend := &testRemoteHarnessesBackend{}
	remote := newSidecarRemoteHarnesses(&sidecarComputeArgs{ctx: ctx, remote: backend})
	memberId := sidecar.NewId().String()
	if answer, err := remote.ListForMember(memberId); answer != "" || !errors.Is(err, ErrSidecarComputeNotBuilt) {
		t.Errorf("remote list = %q, %v", answer, err)
	}
	if answer, err := remote.ListForMember("not an id"); answer != "" || !errors.Is(err, errSidecarRemoteHarnessesRequest) {
		t.Errorf("remote malformed list = %q, %v", answer, err)
	}
	if calls := backend.calls.Load(); calls != 0 {
		t.Errorf("the list reached the daemon %d times", calls)
	}
	if answer, err := (&Sidecar{}).RemoteHarnesses().ListForMember(memberId); answer != "" || !errors.Is(err, errSidecarRemoteHarnessesNoCore) {
		t.Errorf("coreless list = %q, %v", answer, err)
	}
}

// A live subscription refreshes from this member's native list. Once
// closed, even an already queued notification no longer publishes data.
func TestRemoteHarnessesListenerOnChange(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	owner := newTestTeamEnrolledOwner(t, ctx, nil)
	controller := owner.local.RemoteHarnesses()
	if answer, err := readTestRemoteHarnesses(t, ctx, controller, ""); err != nil || answer != testRemoteHarnessesEmptyList {
		t.Fatal(answer, err)
	}
	var notify func()
	var removals atomic.Int32
	detach, err := controller.args.local.InstallRemoteHarnessHost(sidecar.RemoteHarnessHost{
		Watch: func(changed func()) func() {
			notify = changed
			return func() { removals.Add(1) }
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer detach()
	listener := &testRemoteHarnessesListener{}
	sub := controller.AddListener(listener)
	if notify == nil {
		t.Fatal("missing native listener")
	}
	notify()
	if listener.changes.Load() != 1 {
		t.Fatal("missing change")
	}
	sub.Close()
	sub.Close()
	notify()
	if listener.changes.Load() != 1 || removals.Load() != 1 {
		t.Fatal("subscription did not close once")
	}
	sub = controller.AddListener(listener)
	owner.local.Close()
	sub.Close()
	notify()
	if listener.changes.Load() != 1 || removals.Load() != 2 {
		t.Fatal("owner close left an active listener")
	}
}

// Keep an exact snapshot so a change of member cannot publish an
// ordinary roster or an earlier account's cards.
type testRemoteHarnessMemberSnapshot struct {
	last atomic.Pointer[string]
}

// The callback only observes a copy of the current verified response.
func (self *testRemoteHarnessMemberSnapshot) OnChange(changeJson string) {
	self.last.Store(&changeJson)
}

// The member-bound subscription uses the same admitted observations
// as an explicit refresh. A stale account never triggers an observation.
func TestSidecarRemoteHarnessesMemberSubscription(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	owner := newTestTeamEnrolledOwner(t, ctx, nil)
	controller := owner.local.RemoteHarnesses()
	if answer, err := readTestRemoteHarnesses(t, ctx, controller, owner.memberId.String()); err != nil || answer != testRemoteHarnessesEmptyList {
		t.Fatal(answer, err)
	}
	var notify func()
	var consulted atomic.Int32
	detach, err := controller.args.local.InstallRemoteHarnessHost(sidecar.RemoteHarnessHost{
		Enclaves: func(ctx context.Context, member sidecar.Id) ([]sidecar.RemoteHarnessEnclave, error) {
			if member != owner.memberId {
				return nil, sidecar.ErrMemberTeamScopeRefused
			}
			consulted.Add(1)
			return nil, nil
		},
		Watch: func(changed func()) func() { notify = changed; return func() {} },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer detach()
	listener := &testRemoteHarnessMemberSnapshot{}
	sub := controller.AddListenerForMember(sidecar.NewId().String(), listener)
	if notify == nil {
		t.Fatal("missing listener")
	}
	notify()
	sub.Close()
	if result := listener.last.Load(); result == nil || *result != testRemoteHarnessesRefused || consulted.Load() != 0 {
		t.Fatal("other account observed a list")
	}
	answer, err := readTestRemoteHarnesses(t, ctx, controller, owner.memberId.String())
	if err != nil || answer != `{"harnesses":[],"not_built":["probe","reach","agents"],"devices_denied_by":"access_policy"}` {
		t.Fatalf("expected account %q: %v", answer, err)
	}
	sub = controller.AddListenerForMember(owner.memberId.String(), listener)
	notify()
	sub.Close()
	if result := listener.last.Load(); result == nil || *result != answer {
		t.Fatal("missing account-bound change")
	}
	prior := listener.last.Load()
	notify()
	if listener.last.Load() != prior {
		t.Fatal("published after closing listener")
	}
}
