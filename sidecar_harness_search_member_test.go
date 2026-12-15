//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"context"
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
)

type testHarnessMemberSearchDaemon struct {
	sidecarBackend
	calls int
}

func (self *testHarnessMemberSearchDaemon) call(context.Context, string, any, bool, any) error {
	self.calls++
	return nil
}

func TestSidecarHarnessSearchRunsForMemberHasNoDaemonRoute(t *testing.T) {
	daemon := &testHarnessMemberSearchDaemon{}
	harness := &SidecarHarness{args: &sidecarComputeArgs{ctx: t.Context(), remote: daemon}}
	networkId, memberId := sidecar.NewId().String(), sidecar.NewId().String()
	answer, err := harness.SearchRunsForMember(networkId, memberId, `{"query":"held fixture"}`)
	if answer != "" || !errors.Is(err, errSidecarHarnessRemoteUnbuilt) || daemon.calls != 0 {
		t.Fatalf("member search invoked its daemon %d times and returned %q, %v", daemon.calls, answer, err)
	}
}

func TestSidecarHarnessSearchRunsForMemberRequiresAQueryAndIds(t *testing.T) {
	harness := &SidecarHarness{}
	networkId, memberId := sidecar.NewId().String(), sidecar.NewId().String()
	for _, request := range []struct{ networkId, memberId, query string }{
		{"wrong-network", memberId, `{"query":"fixture"}`},
		{networkId, sidecar.Id{}.String(), `{"query":"fixture"}`},
		{networkId, memberId, ``},
		{networkId, memberId, `{}`},
		{networkId, memberId, `{"query":"  "}`},
		{networkId, memberId, `{"query":null}`},
		{networkId, memberId, `{"query":"fixture","tree":true}`},
		{networkId, memberId, `{"query":"fixture"}{}`},
	} {
		if answer, err := harness.SearchRunsForMember(request.networkId, request.memberId, request.query); answer != "" ||
			!errors.Is(err, errSidecarHarnessRequest) {
			t.Fatalf("an invalid search returned %q, %v", answer, err)
		}
	}
	if answer, err := harness.SearchRunsForMember(networkId, memberId, `{"query":"fixture"}`); answer != "" ||
		!errors.Is(err, errSidecarHarnessNoHistory) {
		t.Fatalf("a search without a borrowed Harness returned %q, %v", answer, err)
	}
}

// A local core that never lent this Harness refuses the scope before any scan, and the SDK returns no answer.
func TestSidecarHarnessSearchRunsForMemberRefusesAHarnessTheCoreDidNotLend(t *testing.T) {
	harness := &SidecarHarness{args: &sidecarComputeArgs{ctx: t.Context(), local: &sidecar.Sidecar{}}, harness: &sidecar.Harness{}}
	networkId, memberId := sidecar.NewId().String(), sidecar.NewId().String()
	answer, err := harness.SearchRunsForMember(networkId, memberId, `{"query":"held fixture"}`)
	if answer != "" || err == nil || errors.Is(err, errSidecarHarnessRequest) || errors.Is(err, errSidecarHarnessNoHistory) {
		t.Fatalf("an unlent Harness's search returned %q, %v", answer, err)
	}
}
