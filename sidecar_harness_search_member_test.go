//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A paired daemon that answers the member's search, and what it was asked.
type testHarnessMemberSearchDaemon struct {
	sidecarBackend
	paired string
	// the network the app is paired with once the answer is back, the same one where empty
	movesTo string
	result  *sidecar.SessionSearchResult
	calls   []string
}

func (self *testHarnessMemberSearchDaemon) network() string {
	return self.paired
}

func (self *testHarnessMemberSearchDaemon) call(_ context.Context, method string, params any, confirmed bool, reply any) error {
	encoded, err := json.Marshal(params)
	if err != nil {
		return err
	}
	self.calls = append(self.calls, fmt.Sprintf("%s %t %s", method, confirmed, encoded))
	*reply.(*sidecar.SessionSearchResult) = *self.result
	if self.movesTo != "" {
		self.paired = self.movesTo
	}
	return nil
}

// An app whose Harness runs in ur daemon searches there, confirmed, for the network and member it names, and answers
// what a search in its own process answers.
func TestSidecarHarnessSearchRunsForMemberAsksTheDaemon(t *testing.T) {
	networkId, memberId, runId := sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	daemon := &testHarnessMemberSearchDaemon{paired: networkId.String(), result: &sidecar.SessionSearchResult{
		Runs:       []*sidecar.SessionRunSize{{RunId: runId, AgentLabel: "planner"}},
		Incomplete: &sidecar.SessionSearchIncomplete{StoppedEarly: true},
	}}
	harness := &SidecarHarness{args: &sidecarComputeArgs{ctx: t.Context(), remote: daemon}}
	answer, err := harness.SearchRunsForMember(networkId.String(), memberId.String(), `{"query":"held fixture"}`)
	if err != nil {
		t.Fatal(err)
	}
	found := &sidecar.SessionSearchResult{}
	if json.Unmarshal([]byte(answer), found) != nil || len(found.Runs) != 1 || found.Runs[0].RunId != runId ||
		found.Incomplete == nil || !found.Incomplete.StoppedEarly {
		t.Fatalf("the daemon's answer reads %s", answer)
	}
	want := `harness.runs_search_member true {"network":"` + networkId.String() + `","member":"` + memberId.String() + `","query":"held fixture"}`
	if len(daemon.calls) != 1 || daemon.calls[0] != want {
		t.Fatalf("the daemon was asked %v, want %s", daemon.calls, want)
	}
}

// The text never leaves for a daemon paired with another network, and an answer that came back after the pairing moved
// is dropped. A daemon that answers no list says that it does not serve the search.
func TestSidecarHarnessSearchRunsForMemberKeepsToItsPairing(t *testing.T) {
	networkId, memberId := sidecar.NewId().String(), sidecar.NewId().String()
	answered := &sidecar.SessionSearchResult{Runs: []*sidecar.SessionRunSize{{RunId: sidecar.NewId()}}}
	for label, row := range map[string]struct {
		daemon *testHarnessMemberSearchDaemon
		calls  int
		want   error
	}{
		"another network":      {daemon: &testHarnessMemberSearchDaemon{paired: sidecar.NewId().String(), result: answered}, want: errSidecarHarnessSearchNetworkChanged},
		"no pairing":           {daemon: &testHarnessMemberSearchDaemon{result: answered}, want: errSidecarHarnessSearchNetworkChanged},
		"a pairing that moved": {daemon: &testHarnessMemberSearchDaemon{paired: networkId, movesTo: sidecar.NewId().String(), result: answered}, calls: 1, want: errSidecarHarnessSearchNetworkChanged},
		"an empty answer":      {daemon: &testHarnessMemberSearchDaemon{paired: networkId, result: &sidecar.SessionSearchResult{}}, calls: 1, want: errSidecarHarnessRemoteUnbuilt},
	} {
		harness := &SidecarHarness{args: &sidecarComputeArgs{ctx: t.Context(), remote: row.daemon}}
		answer, err := harness.SearchRunsForMember(networkId, memberId, `{"query":"held fixture"}`)
		if answer != "" || !errors.Is(err, row.want) || len(row.daemon.calls) != row.calls {
			t.Errorf("%s: answered %q, %v after %d calls", label, answer, err, len(row.daemon.calls))
		}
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
