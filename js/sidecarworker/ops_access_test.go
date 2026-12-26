//go:build !sidecar_http && !js

package sidecarworker

import (
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The hours of an approved request for access go with approval_decide alone, as a number of hours of an approval.
func TestAccessHoursGoWithAnApproval(t *testing.T) {
	settings := DefaultWorkerSettings()
	decide := pageApprovalOperations[OperationApprovalDecide].shape
	request := func(decision string, hours int64) *Request {
		return &Request{Id: "decide", Operation: OperationApprovalDecide, ApprovalId: sidecar.NewId().String(), Decision: decision,
			Confirmation: strings.Repeat("a", 64), AccessHours: &hours}
	}
	if fields, err := decide.fields(request(sidecar.SidecarDecisionApprove, 24), settings); err != nil || fields.accessHours != 24 {
		t.Fatalf("a day: %+v, %v", fields, err)
	}
	for name, wrong := range map[string]*Request{
		"none":          request(sidecar.SidecarDecisionApprove, 0),
		"less":          request(sidecar.SidecarDecisionApprove, -1),
		"of a denial":   request(sidecar.SidecarDecisionDeny, 1),
		"of a revoking": request(sidecar.SidecarDecisionRevoke, 1),
	} {
		if _, err := decide.fields(wrong, settings); err == nil {
			t.Errorf("hours %s were taken", name)
		}
	}
	hours := int64(1)
	if _, err := pageApprovalOperations[OperationApprovalsPending].shape.fields(&Request{Id: "pending", Operation: OperationApprovalsPending, AccessHours: &hours}, settings); err == nil {
		t.Error("another operation took hours")
	}
}
