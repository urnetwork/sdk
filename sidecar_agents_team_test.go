//go:build !ios_extension && !js

package sdk

import "testing"

func TestSidecarAgentsTeamBroadcastWire(t *testing.T) {
	daemon := newTestComputeDaemon(map[string]any{sidecarControlMethodAgentsSend: &sidecarAgentsSendReply{Person: true}})
	agents := newSidecarAgents(&sidecarComputeArgs{remote: daemon})
	if _, err := agents.Broadcast(`{"body":"Team fixture","scope":"team"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := agents.Broadcast(`{"body":"Mine fixture"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := agents.Broadcast(`{"body":"reply","thread":"aa","scope":"team"}`); err == nil {
		t.Fatal("a scope can only select a new broadcast's audience")
	}
	params := testAgentsParams[sidecarControlAgentsSendParams](t, daemon, sidecarControlMethodAgentsSend)
	if len(params) != 2 || !params[0].Broadcast || params[0].Scope != "team" || params[0].Thread != "" || params[1].Scope != "" {
		t.Fatalf("broadcast wire params: %+v", params)
	}
	for _, call := range daemon.taken() {
		if !call.confirmed {
			t.Fatal("an SDK person broadcast went unconfirmed")
		}
	}
}
