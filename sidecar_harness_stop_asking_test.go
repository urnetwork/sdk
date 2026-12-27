//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The run's device is told over a link of its own, which is let go of again, and what kept the word from it has the thread's reasons.
func TestSidecarHarnessStopAsking(t *testing.T) {
	const deviceId, approvalId = "20000000-0000-4000-8000-000000000002", "30000000-0000-4000-8000-000000000003"
	card := testAgentApprovalCard(approvalId, "one", 1000, "text")
	card.detail.DeviceId, card.runId = deviceId, "run"
	device, enclave := SidecarHarnessDevice+":"+deviceId, SidecarHarnessEnclave+":work"
	for _, c := range []struct {
		name    string
		row     *sidecar.RemoteHarnessListEntry
		openErr error
		callErr error
		want    []string
		errorId string
		isTold  bool
	}{
		{name: "a device", row: &sidecar.RemoteHarnessListEntry{Id: device, Reach: "allowed", State: "reachable"},
			want: []string{"manage " + device, "stop_asking " + device + " a-view " + approvalId, "unmanage " + device + " a-view"}, isTold: true},
		{name: "an enclave", row: &sidecar.RemoteHarnessListEntry{Id: enclave, SidecarId: deviceId, Reach: "allowed", State: "running"},
			want: []string{"manage " + enclave, "stop_asking " + enclave + " a-view " + approvalId, "unmanage " + enclave + " a-view"}, isTold: true},
		{name: "a device that is off", openErr: errors.New("no route"), want: []string{"manage " + device}, errorId: SidecarThreadLinkNotAnswering},
		{name: "a device that this one may not manage", row: &sidecar.RemoteHarnessListEntry{Id: device, Reach: "denied"}, openErr: sidecar.ErrHarnessRpcRefused,
			want: []string{"manage " + device}, errorId: SidecarThreadLinkDenied},
		{name: "an older device", callErr: sidecar.ErrHarnessStopAskingOutdated,
			want: []string{"manage " + device, "stop_asking " + device + " a-view " + approvalId, "unmanage " + device + " a-view"}, errorId: SidecarThreadLinkOlder},
		{name: "a device that refuses", callErr: sidecar.ErrHarnessRpcRefused,
			want: []string{"manage " + device, "stop_asking " + device + " a-view " + approvalId, "unmanage " + device + " a-view"}},
	} {
		made := []string{}
		call := func(ctx context.Context, view *sidecarManagedHarness, operation string, body any) (*sidecar.HarnessRemoteReply, error) {
			if operation == "list" {
				list := &sidecar.RemoteHarnessList{}
				if c.row != nil {
					list.Harnesses = append(list.Harnesses, c.row)
				}
				return &sidecar.HarnessRemoteReply{List: list}, nil
			}
			text := operation + " " + view.name
			if view.handle != "" {
				text += " " + view.handle
			}
			if asked, ok := body.(*sidecar.HarnessStopAskingCall); ok {
				text += " " + asked.Approval
			}
			made = append(made, text)
			switch operation {
			case "manage":
				return &sidecar.HarnessRemoteReply{View: "a-view"}, c.openErr
			case sidecar.HarnessRemoteStopAsking:
				return &sidecar.HarnessRemoteReply{}, c.callErr
			}
			return &sidecar.HarnessRemoteReply{}, nil
		}
		caller := &sidecarHarnessCaller{ctx: t.Context(), clock: sidecar.RealClock{}, call: call, open: call}
		err := caller.stopAskingAway(t.Context(), card)
		if !slices.Equal(made, c.want) {
			t.Errorf("%s: made %q, want %q", c.name, made, c.want)
		}
		readError := &sidecarReadError{}
		if c.isTold != (err == nil) || err != nil && (!errors.As(err, &readError) || readError.id != c.errorId) {
			t.Errorf("%s: %v, id %q, want %q", c.name, err, readError.id, c.errorId)
		}
	}
}
