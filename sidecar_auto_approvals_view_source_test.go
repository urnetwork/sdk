//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"fmt"
	"strings"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// Automatic is offered only with the person's own disclosure, whole, and with
// its acknowledgment told the same way twice.
func TestSidecarAutoApprovalProposal(t *testing.T) {
	auto := func(id string, scope string, version int, acknowledged bool, covered bool, asks string) string {
		acknowledgedVersion := 0
		if covered {
			acknowledgedVersion = version
		}
		return fmt.Sprintf(`{"mode":"ask","target_mode":"auto","disclosure_version":7,"acknowledged":%t,"disclosure":{"id":%q,`+
			`"scope":%q,"version":%d,"revision":2,"acknowledged":%d,"asks":true,"covered":%t,"changed":false,"locale":"en",`+
			`"summary":"The check decides.","asks_text":%q,"exposed":["Nothing"],"private":["Everything"]}}`,
			acknowledged, id, scope, version, acknowledgedVersion, covered, asks)
	}
	proposal, err := sidecarAutoApprovalProposalOf(auto("approvals:auto", "person", 7, true, true, "May it?"), SidecarAutoApprovalAuto)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, proposal.canSave(), true)
	connect.AssertEqual(t, proposal.priorId, SidecarAutoApprovalAsk)
	connect.AssertEqual(t, proposal.disclosure.TextVersion, int64(7))
	connect.AssertEqual(t, proposal.disclosure.AsksText, "May it?")
	proposal, err = sidecarAutoApprovalProposalOf(auto("approvals:auto", "person", 7, false, false, "May it?"), SidecarAutoApprovalAuto)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, proposal.canSave(), false)

	// what a network begins with, which approves nothing until the person acknowledged the disclosure
	stored := func(settingsJson string) string {
		return strings.Replace(settingsJson, `"mode":"ask"`, `"mode":"auto"`, 1)
	}
	proposal, err = sidecarAutoApprovalProposalOf(stored(auto("approvals:auto", "person", 7, false, false, "May it?")), SidecarAutoApprovalAuto)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, proposal.priorId, SidecarAutoApprovalAsk)
	connect.AssertEqual(t, proposal.keptId, SidecarAutoApprovalAuto)
	connect.AssertEqual(t, proposal.canSave(), false)
	proposal, err = sidecarAutoApprovalProposalOf(stored(auto("approvals:auto", "person", 7, true, true, "May it?")), SidecarAutoApprovalAuto)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, proposal.priorId, SidecarAutoApprovalAuto)

	for name, settingsJson := range map[string]string{
		"an ended review":             "",
		"another disclosure":          auto("kimi", "person", 7, true, true, "May it?"),
		"the network's":               auto("approvals:auto", "network", 7, true, true, "May it?"),
		"another version":             auto("approvals:auto", "person", 8, true, true, "May it?"),
		"an unlike acknowledgment":    auto("approvals:auto", "person", 7, true, false, "May it?"),
		"no words":                    auto("approvals:auto", "person", 7, true, true, ""),
		"no disclosure":               `{"mode":"ask","target_mode":"auto","disclosure_version":7,"acknowledged":true}`,
		"another change":              `{"mode":"auto","target_mode":"ask","disclosure_version":0,"acknowledged":false}`,
		"a mode this app cannot show": `{"mode":"always","target_mode":"auto"}`,
	} {
		if _, err := sidecarAutoApprovalProposalOf(settingsJson, SidecarAutoApprovalAuto); err == nil {
			t.Errorf("%s was offered", name)
		}
	}
	proposal, err = sidecarAutoApprovalProposalOf(`{"mode":"auto","target_mode":"ask","disclosure_version":0,"acknowledged":false}`, SidecarAutoApprovalAsk)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, proposal.canSave(), true)
	connect.AssertEqual(t, proposal.priorId, SidecarAutoApprovalAuto)
	connect.AssertEqual(t, proposal.keptId, SidecarAutoApprovalAuto)
}

func TestSidecarAutoApprovalRows(t *testing.T) {
	approvalId, deviceId := sidecar.NewId(), sidecar.NewId()
	historyJson := fmt.Sprintf(`{"items":[{"approval_id":%q,"time_ms":5,"kind":"shell","note":{"text":"approved automatically","device_id":%q,`+
		`"model":"Gemma\u202e 4","reason":"safe","score_basis_points":120,"threshold_basis_points":5000},"verdict":"held",`+
		`"inputs":[{"sha256":"","held":"whole","opens":true},{"sha256":"","held":"stub","opens":false}],"review":"holds 1 of 2"},null],"complete":true}`,
		approvalId, deviceId)
	rows, complete, err := sidecarAutoApprovalRowsOf(historyJson, map[sidecar.Id]string{deviceId: "Laptop"})
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, complete, true)
	connect.AssertEqual(t, len(rows), 1)
	connect.AssertEqual(t, rows[0].Reasons.Len(), 0)
	rows[0].Reasons = nil
	connect.AssertEqual(t, *rows[0], SidecarAutoApprovalRow{
		Key: approvalId.String(), OutcomeId: SidecarAutoApprovalApproved, CanMark: true, ActionId: "shell", AtMillis: 5, DeviceId: deviceId.String(), DeviceName: "Laptop", ModelText: "Gemma 4",
		ScoreBasisPoints: 120, ThresholdBasisPoints: 5000, InputCount: 2, OpensCount: 1, ReviewText: "holds 1 of 2", VerdictHeld: true,
	})
}
