//go:build !ios_extension && !sidecar_http && !js && !ios && !android

// The remote settings read end to end over a daemon's control socket: the SDK's entry, the production remote backend
// and socket dial, the hello and the JSON-RPC lines, against the fake daemon of sidecar_remote_test.go.

package sdk

import (
	"encoding/json"
	"errors"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/urnetwork/sidecar"
)

// TestAutoApprovalsSettingsOverControlSocket verifies a remote-mode app reads its approval settings from the daemon
// only once a pairing binds the network: before it nothing reaches the socket, after it one unconfirmed
// approvals.settings names the paired network, and the daemon's overview comes back whole, its refusal and an answer
// without the acknowledgment refused.
func TestAutoApprovalsSettingsOverControlSocket(t *testing.T) {
	const (
		answerOverview = iota
		answerRefusal
		answerIncomplete
	)
	var answer atomic.Int32
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.state, daemon.generation = "online", 1
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method != sidecarControlMethodApprovalsSettings {
			return nil, nil, false
		}
		if request.UrConfirmed || string(request.Params) != `{"network":"`+daemon.networkId.String()+`"}` {
			return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "the read did not name the paired network unconfirmed"}, true
		}
		switch answer.Load() {
		case answerRefusal:
			return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "the member's vault does not read"}, true
		case answerIncomplete:
			return map[string]any{"mode": "auto", "disclosure_version": 4, "today_count": 2}, nil, true
		}
		return map[string]any{"mode": "auto", "disclosure_version": 4, "acknowledged": false, "network_allows": true,
			"today_count": 2, "summary": "The check decides tainted approvals."}, nil, true
	}
	daemon.start()
	owner, backend, _ := openTestRemoteSidecar(t, socketPath)
	approvals := owner.AutoApprovals()

	// a status naming the network and its generation follows it, which is not a pairing
	if err := backend.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if data, err := approvals.Settings(); data != "" || !errors.Is(err, errSidecarAutoApprovalsUnpaired) {
		t.Fatalf("settings before pairing answered %q, %v", data, err)
	}
	if slices.Contains(daemon.seenMethods(), sidecarControlMethodApprovalsSettings) {
		t.Fatalf("an unpaired read reached the daemon: %v", daemon.seenMethods())
	}

	if _, err := backend.pair(t.Context(), "a-synthetic-child-token", ""); err != nil {
		t.Fatal(err)
	}
	data, err := approvals.Settings()
	if err != nil || data != `{"mode":"auto","disclosure_version":4,"acknowledged":false,"network_allows":true,`+
		`"today_count":2,"summary":"The check decides tainted approvals."}` {
		t.Fatalf("the paired settings answered %q, %v", data, err)
	}
	overview := &sidecar.SafetyApprovalOverview{}
	if err := json.Unmarshal([]byte(data), overview); err != nil || overview.Preference != "auto" || overview.Acknowledged ||
		overview.NetworkAllows == nil || !*overview.NetworkAllows || overview.TodayCount == nil || *overview.TodayCount != 2 {
		t.Fatalf("the paired settings do not read as an overview: %+v, %v", overview, err)
	}

	answer.Store(answerRefusal)
	var controlErr *sidecarControlError
	if data, err := approvals.Settings(); data != "" || !errors.As(err, &controlErr) || controlErr.Code != sidecar.DaemonRpcFailed {
		t.Fatalf("the daemon's refusal answered %q, %v", data, err)
	}
	answer.Store(answerIncomplete)
	if data, err := approvals.Settings(); data != "" || !errors.Is(err, errSidecarAutoApprovalsIncomplete) {
		t.Fatalf("an answer without the acknowledgment answered %q, %v", data, err)
	}
	reads := 0
	for _, request := range daemon.seen() {
		if request.Method == sidecarControlMethodApprovalsSettings {
			reads += 1
		}
	}
	if reads != 3 {
		t.Fatalf("the daemon saw %d settings reads, want 3", reads)
	}
}
