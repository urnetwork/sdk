//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

// Reconcile compares the SDK request with the desktop daemon's own wire types.
package sdk

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Reconcile sends the Confirm method confirmed, with the approval, the index and the answer, under the root's method
// name and params; a refusal answers an error naming its code; a request that does not read sends nothing.
func TestSidecarCalendarReconcileConfirmed(t *testing.T) {
	if sidecarControlMethodCalendarReconcile != sidecar.DaemonMethodCalendarReconcile {
		t.Fatalf("the method %q is not the root's %q", sidecarControlMethodCalendarReconcile, sidecar.DaemonMethodCalendarReconcile)
	}
	own, _ := json.Marshal(&sidecarCalendarReconcileParams{Network: "n", ApprovalId: "a", Index: 3, Applied: true})
	root, _ := json.Marshal(&sidecar.DaemonCalendarReconcileParams{Network: "n", ApprovalId: "a", Index: 3, Applied: true})
	if string(own) != string(root) {
		t.Fatalf("the params %s are not the root's %s", own, root)
	}
	approvalId := sidecar.NewId().String()
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodCalendarReconcile: &sidecar.CalendarWriteAnswer{Index: 2, State: "done"},
	})
	calendar := newSidecarCalendar(&sidecarComputeArgs{remote: daemon}, nil)
	if err := calendar.Reconcile(approvalId, 2, true); err != nil {
		t.Fatal(err)
	}
	if err := calendar.Reconcile("not an id", 2, true); !errors.Is(err, errSidecarCalendarRequest) {
		t.Errorf("a bad id: %v", err)
	}
	if err := calendar.Reconcile(approvalId, 1<<32, true); !errors.Is(err, errSidecarCalendarRequest) {
		t.Errorf("an index past any event's: %v", err)
	}
	if err := calendar.Reconcile(approvalId, -1, false); !errors.Is(err, errSidecarCalendarRequest) {
		t.Errorf("a negative index: %v", err)
	}
	calls := daemon.taken()
	if len(calls) != 1 || calls[0].method != sidecarControlMethodCalendarReconcile || !calls[0].confirmed {
		t.Fatalf("the calls: %+v", calls)
	}
	params := &sidecar.DaemonCalendarReconcileParams{}
	if err := json.Unmarshal(calls[0].params, params); err != nil || params.ApprovalId != approvalId || params.Index != 2 || !params.Applied {
		t.Errorf("the params: %s", calls[0].params)
	}
	refused := newTestComputeDaemon(map[string]any{
		sidecarControlMethodCalendarReconcile: &sidecar.DaemonCalendarRefusalReply{Refusal: &sidecar.DaemonCalendarRefusal{Code: "reconcile_required"}},
	})
	if err := newSidecarCalendar(&sidecarComputeArgs{remote: refused}, nil).Reconcile(approvalId, 0, false); err == nil ||
		!strings.Contains(err.Error(), "reconcile_required") {
		t.Errorf("a refusal: %v", err)
	}
}
