//go:build !ios_extension && !sidecar_http && !js && !ios && !android

package sdk

import (
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// An app over a daemon asks it where the check stands, has it brought or stopped there, and sends the person's mark: each by its
// own method, for the paired network, and only the mark confirmed.
func TestAutoApprovalsCheckAndMarkOverControlSocket(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.state, daemon.generation = "online", 1
	approvalId := sidecar.NewId().String()
	states := map[string]string{
		sidecarControlMethodApprovalsCheck: "needed", sidecarControlMethodApprovalsCheckGet: "getting", sidecarControlMethodApprovalsCheckCancel: "needed",
	}
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		network := `{"network":"` + daemon.networkId.String() + `"`
		if state := states[request.Method]; state != "" {
			if request.UrConfirmed || string(request.Params) != network+`}` {
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "a check for another network, or confirmed"}, true
			}
			return map[string]any{"state": state, "byte_count": 7, "done_byte_count": 3, "model": "guard", "publisher": "Its makers", "license": "Apache-2.0"}, nil, true
		}
		if request.Method != sidecarControlMethodApprovalsMark {
			return nil, nil, false
		}
		if !request.UrConfirmed || string(request.Params) != network+`,"approval_id":"`+approvalId+`"}` {
			return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "another mark, or one that nobody confirmed"}, true
		}
		return map[string]any{"approval_id": approvalId}, nil, true
	}
	daemon.start()
	owner, backend, _ := openTestRemoteSidecar(t, socketPath)
	approvals := owner.AutoApprovals()
	if err := backend.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := approvals.check(t.Context(), sidecarControlMethodApprovalsCheck); err == nil {
		t.Fatal("an app that isn't paired reads the check")
	}
	if err := approvals.mark(t.Context(), approvalId); err == nil {
		t.Fatal("an app that isn't paired marks an approval")
	}
	if _, err := approvals.History(); err == nil {
		t.Fatal("an app that isn't paired reads the history")
	}
	if err := approvals.SetSettings(`{"mode":"ask"}`); err == nil {
		t.Fatal("an app that isn't paired sets the mode")
	}
	for _, method := range daemon.seenMethods() {
		if strings.HasPrefix(method, "approvals.") {
			t.Fatalf("%s reached the daemon before the pairing", method)
		}
	}
	if _, err := backend.pair(t.Context(), "a-synthetic-child-token"); err != nil {
		t.Fatal(err)
	}
	for method, state := range states {
		check, err := approvals.check(t.Context(), method)
		if err != nil {
			t.Fatal(err)
		}
		want := SidecarSafetyCheckState{StateId: state, ByteCount: 7, DoneByteCount: 3, ModelName: "guard", PublisherName: "Its makers", LicenseName: "Apache-2.0"}
		if check.state != want {
			t.Errorf("%s answers %+v", method, check.state)
		}
	}
	if err := approvals.mark(t.Context(), approvalId); err != nil {
		t.Fatal(err)
	}
	if err := approvals.mark(t.Context(), sidecar.NewId().String()); err == nil {
		t.Fatal("the daemon's refusal of a mark is lost")
	}
}
