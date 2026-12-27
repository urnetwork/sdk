//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_team_audit_source_test.go -- the audit log's rows as the api's events make them.

import (
	"testing"
)

// A row has the sentence beside the server's own words, and the names that are
// known.
func TestTeamAuditRow(t *testing.T) {
	actorId, targetId, networkId := NewId(), NewId(), NewId()
	event := &sidecarTeamAdminEvent{
		Seq: 7, EventMillis: 1000, ActorKind: "user", ActorId: actorId, Action: "member.remove",
		TargetKind: "member", TargetId: targetId, Result: "ok",
	}
	names := map[[16]byte]string{actorId.id: "alex@example.com"}
	row := sidecarTeamAuditRowOf(event, names, networkId)
	want := SidecarTeamAuditRow{
		Key: sidecarTeamAuditKey(7), Seq: 7, EventMillis: 1000, ActorKindId: "user", ActorId: actorId.String(), ActorName: "alex@example.com",
		WordId: SidecarTeamAuditPersonRemoved, ActionId: "member.remove", TargetKindId: "member", TargetId: targetId.String(), TargetShown: true,
		ResultId: "ok", ResultTold: true,
	}
	if *row != want {
		t.Fatalf("%+v", *row)
	}
	// what the row leaves unsaid, and keeps for the event's details
	for name, id := range map[string]*Id{"the network": networkId, "who did it": actorId, "nothing": nil} {
		event.TargetId = id
		if row := sidecarTeamAuditRowOf(event, names, networkId); row.TargetShown || id != nil && row.TargetId != id.String() {
			t.Errorf("%s is a target: %+v", name, *row)
		}
	}
}
